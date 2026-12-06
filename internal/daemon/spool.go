package daemon

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/sourcegarden-labs/atom/internal/core"
)

// The spool is the worker API without a socket. A sandboxed builder can write only into its own
// workdir and reach no socket (on Linux the sandbox blocks Unix sockets as a whole, and allowing
// all of them would open every other socket of this user: terminal multiplexers, Docker). So the worker
// client drops a request file into <workdir>/.atom/spool/ and waits; the gate picks it up, answers
// as the worker role, and only for the task that owns this workdir.
//
//	.atom/spool/req-<n>.json   written by the worker (tmp + rename, so never read half-written)
//	.atom/spool/req-<n>.taken  the gate took it (the worker now knows the gate is alive)
//	.atom/spool/res-<n>.json   the answer (tmp + rename)

const spoolDir = ".atom/spool"

// SpoolPickup: how long a worker waits for the gate to take a request before it gives up.
const SpoolPickup = 15 * time.Second

// spoolOnce answers every waiting request in the workdirs of unfinished tasks.
func (d *Daemon) spoolOnce() {
	d.mu.Lock()
	tasks := d.L.List()
	d.mu.Unlock()
	for _, t := range tasks {
		if t.State == core.Approved || t.Workdir == "" {
			continue
		}
		reqs, _ := filepath.Glob(filepath.Join(t.Workdir, spoolDir, "req-*.json"))
		for _, path := range reqs {
			d.answer(t.ID, path)
		}
	}
}

func (d *Daemon) answer(owner, path string) {
	taken := strings.TrimSuffix(path, ".json") + ".taken"
	if os.Rename(path, taken) != nil {
		return
	}
	b, err := os.ReadFile(taken)
	os.Remove(taken)
	var req Request
	var res Response
	switch {
	case err != nil || json.Unmarshal(b, &req) != nil:
		res = Response{Error: "unreadable request"}
	case !workerCmds[req.Cmd]:
		res = Response{Error: fmt.Sprintf("permission denied: %q needs the admin socket", req.Cmd)}
	case req.Cmd == "list":
		// a builder sees its own task only
		res = d.Handle(core.Worker, Request{Cmd: "show", Args: map[string]string{"id": owner}})
		if res.OK {
			res.Data = json.RawMessage("[" + string(res.Data) + "]")
		}
	case req.Args["id"] != owner:
		res = Response{Error: fmt.Sprintf("this directory belongs to %s, not %s", owner, req.Args["id"])}
	default:
		res = d.Handle(core.Worker, req)
	}
	out, _ := json.Marshal(res)
	resPath := filepath.Join(filepath.Dir(path), "res-"+strings.TrimPrefix(filepath.Base(path), "req-"))
	tmp := resPath + ".tmp"
	if os.WriteFile(tmp, out, 0o644) == nil {
		os.Rename(tmp, resPath)
	}
}

// ServeSpool answers spool requests until stop is closed.
func (d *Daemon) ServeSpool(stop <-chan struct{}) {
	t := time.NewTicker(200 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-stop:
			return
		case <-t.C:
			d.spoolOnce()
		}
	}
}

// SpoolCall is the worker side: write the request into workdir, wait for the answer.
func SpoolCall(workdir string, req Request, wait time.Duration) (Response, error) {
	dir := filepath.Join(workdir, spoolDir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return Response{}, err
	}
	n := strconv.FormatInt(time.Now().UnixNano(), 10) + "-" + strconv.Itoa(os.Getpid())
	path := filepath.Join(dir, "req-"+n+".json")
	b, _ := json.Marshal(req)
	if err := os.WriteFile(path+".tmp", b, 0o644); err != nil {
		return Response{}, err
	}
	if err := os.Rename(path+".tmp", path); err != nil {
		return Response{}, err
	}
	resPath := filepath.Join(dir, "res-"+n+".json")
	start := time.Now()
	for {
		if b, err := os.ReadFile(resPath); err == nil {
			os.Remove(resPath)
			var res Response
			return res, json.Unmarshal(b, &res)
		}
		if _, err := os.Stat(path); err == nil && time.Since(start) > SpoolPickup {
			os.Remove(path)
			return Response{}, fmt.Errorf("the gate did not pick up the request in %s (is `atom daemon` running?)", SpoolPickup)
		}
		if time.Since(start) > wait {
			return Response{}, fmt.Errorf("no answer from the gate in %s", wait)
		}
		time.Sleep(100 * time.Millisecond)
	}
}
