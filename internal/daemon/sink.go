package daemon

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// The sink forwards the ledger, event by event, to whatever runs atom: an operations layer, a
// central collector, a chat bot. It reads events.jsonl, never the live state, so it cannot slow
// down or change a decision. Delivery is at least once and in order: sink.seq remembers the last
// event the sink accepted, so a crash of either side resends rather than loses (receivers dedupe
// on "seq"). A sink that fails is retried with backoff; the gate keeps working meanwhile.

const sinkBatch = 500

// sinkOnce sends the events after the cursor. It returns how many were accepted.
func (d *Daemon) sinkOnce() (int, error) {
	cursor := d.sinkCursor()
	f, err := os.Open(filepath.Join(d.Home, "events.jsonl"))
	if err != nil {
		return 0, err
	}
	defer f.Close()
	var batch bytes.Buffer
	n, last := 0, cursor
	r := bufio.NewReader(f)
	for n < sinkBatch {
		line, err := r.ReadBytes('\n')
		if err != nil {
			break // EOF, or a line still being written: it goes with the next round
		}
		var e struct {
			Seq int `json:"seq"`
		}
		if json.Unmarshal(line, &e) != nil || e.Seq <= cursor {
			continue
		}
		batch.Write(line)
		n, last = n+1, e.Seq
	}
	if n == 0 {
		return 0, nil
	}
	if err := sendSink(d.Sink, batch.Bytes()); err != nil {
		return 0, err
	}
	tmp := filepath.Join(d.Home, "sink.seq.tmp")
	if err := os.WriteFile(tmp, []byte(strconv.Itoa(last)+"\n"), 0o600); err != nil {
		return n, err
	}
	return n, os.Rename(tmp, filepath.Join(d.Home, "sink.seq"))
}

func (d *Daemon) sinkCursor() int {
	b, _ := os.ReadFile(filepath.Join(d.Home, "sink.seq"))
	n, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	return n
}

func sendSink(sink string, lines []byte) error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if strings.HasPrefix(sink, "http://") || strings.HasPrefix(sink, "https://") {
		req, _ := http.NewRequestWithContext(ctx, "POST", sink, bytes.NewReader(lines))
		req.Header.Set("Content-Type", "application/x-ndjson")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			return err
		}
		res.Body.Close()
		if res.StatusCode/100 != 2 {
			return fmt.Errorf("sink answered HTTP %d", res.StatusCode)
		}
		return nil
	}
	cmd := exec.CommandContext(ctx, "sh", "-c", sink)
	cmd.Stdin = bytes.NewReader(lines)
	if out, err := cmd.CombinedOutput(); err != nil {
		msg := strings.TrimSpace(string(out))
		if len(msg) > 300 {
			msg = "…" + msg[len(msg)-300:]
		}
		return fmt.Errorf("sink command failed: %v %s", err, msg)
	}
	return nil
}

// ServeSink forwards events until stop is closed. Failures back off from 1 s to 5 min and are
// logged once per streak, not once per try.
func (d *Daemon) ServeSink(stop <-chan struct{}) {
	wait, failing := time.Second, false
	for {
		select {
		case <-stop:
			return
		case <-time.After(wait):
		}
		n, err := d.sinkOnce()
		switch {
		case err != nil:
			if !failing {
				fmt.Fprintln(os.Stderr, "atom sink:", err, "(retrying with backoff)")
			}
			failing, wait = true, min(wait*2, 5*time.Minute)
		case failing:
			fmt.Fprintln(os.Stderr, "atom sink: delivering again")
			failing, wait = false, time.Second
		case n == sinkBatch:
			wait = 0 // more waiting
		default:
			wait = time.Second
		}
	}
}
