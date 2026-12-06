// Package ledger stores atom's state as an append-only event log (JSON lines).
// State is never written directly: it is always the replay of all events through core.Apply.
package ledger

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"sync"
	"time"

	"github.com/sourcegarden-labs/atom/internal/core"
)

type Ledger struct {
	mu    sync.Mutex
	f     *os.File
	seq   int
	tasks map[string]*core.Task
}

func Open(path string) (*Ledger, error) {
	l := &Ledger{tasks: map[string]*core.Task{}}
	if rf, err := os.Open(path); err == nil {
		sc := bufio.NewScanner(rf)
		sc.Buffer(make([]byte, 1<<20), 16<<20)
		for n := 1; sc.Scan(); n++ {
			var e core.Event
			if err := json.Unmarshal(sc.Bytes(), &e); err != nil {
				rf.Close()
				return nil, fmt.Errorf("ledger line %d: %w", n, err)
			}
			if err := core.Apply(l.tasks, e); err != nil {
				rf.Close()
				return nil, fmt.Errorf("ledger line %d does not replay: %w", n, err)
			}
			l.seq = e.Seq
		}
		rf.Close()
		if err := sc.Err(); err != nil {
			return nil, err
		}
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	l.f = f
	return l, nil
}

// Append validates e on a copy of the task, persists it, and only then updates live state.
func (l *Ledger) Append(e core.Event) (core.Event, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	e.Seq, e.Time = l.seq+1, time.Now().UTC()
	work := map[string]*core.Task{}
	if t, ok := l.tasks[e.Task]; ok {
		work[e.Task] = t.Clone()
	}
	if err := core.Apply(work, e); err != nil {
		return e, err
	}
	b, err := json.Marshal(e)
	if err != nil {
		return e, err
	}
	if _, err := l.f.Write(append(b, '\n')); err != nil {
		return e, err
	}
	if err := l.f.Sync(); err != nil {
		return e, err
	}
	l.tasks[e.Task], l.seq = work[e.Task], e.Seq
	return e, nil
}

func (l *Ledger) Get(id string) (*core.Task, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	t, ok := l.tasks[id]
	if !ok {
		return nil, false
	}
	return t.Clone(), true
}

func (l *Ledger) List() []*core.Task {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]*core.Task, 0, len(l.tasks))
	for _, t := range l.tasks {
		out = append(out, t.Clone())
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func (l *Ledger) Close() error { return l.f.Close() }
