package ondemand

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Op is one server operation that follows something already done here
// (a rename, a move, a delete). They wait in a Queue that is on disk
// before the callback that caused them returns, so a crash, a lost network
// or a closed laptop between "Windows did it" and "the server did it" is
// finished on the next start instead of being forgotten.
type Op struct {
	Seq  int64  `json:"seq"`
	Kind string `json:"kind"` // "move" or "remove"
	From string `json:"from,omitempty"`
	To   string `json:"to,omitempty"`
	// Local is the local path the operation came from (for reports, and
	// for IfGone).
	Local string `json:"local,omitempty"`
	// IfGone: do it only if Local no longer exists (an item moved out of
	// the root: a rename approval is not a transaction, so the item may
	// still be here).
	IfGone  bool      `json:"if_gone,omitempty"`
	Tries   int       `json:"tries,omitempty"`
	LastErr string    `json:"last_err,omitempty"`
	Added   time.Time `json:"added"`
}

// Queue is the durable, ordered list of Ops for one pair.
type Queue struct {
	path string
	mu   sync.Mutex
	ops  []Op
	next int64
}

// OpenQueue loads the queue at path (a missing file is an empty queue).
func OpenQueue(path string) (*Queue, error) {
	q := &Queue{path: path}
	raw, err := os.ReadFile(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return nil, err
	default:
		if err := json.Unmarshal(raw, &q.ops); err != nil {
			return nil, fmt.Errorf("ondemand: queue %s: %w", path, err)
		}
	}
	for _, op := range q.ops {
		if op.Seq >= q.next {
			q.next = op.Seq + 1
		}
	}
	return q, nil
}

// Len is how many operations wait.
func (q *Queue) Len() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return len(q.ops)
}

// Ops is a copy of what waits, in order.
func (q *Queue) Ops() []Op {
	q.mu.Lock()
	defer q.mu.Unlock()
	return append([]Op(nil), q.ops...)
}

// Add appends op and writes the queue before returning.
func (q *Queue) Add(op Op) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	op.Seq = q.next
	q.next++
	if op.Added.IsZero() {
		op.Added = now().UTC()
	}
	q.ops = append(q.ops, op)
	if err := q.saveLocked(); err != nil {
		q.ops = q.ops[:len(q.ops)-1]
		return err
	}
	return nil
}

func (q *Queue) saveLocked() error {
	if err := os.MkdirAll(filepath.Dir(q.path), 0o700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(q.ops, "", "  ")
	if err != nil {
		return err
	}
	tmp := q.path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, q.path)
}

// Drain runs the waiting operations in order. It stops at the first one
// that fails for a reason that may pass (network, server error) so that
// later operations, which may depend on it (a move into a folder that is
// itself being moved), keep their order; that one is tried again next time.
// An operation whose source is already gone on the server is dropped and
// reported.
func (q *Queue) Drain(ctx context.Context, r Remote, report func(Event)) (done, dropped int, err error) {
	for {
		q.mu.Lock()
		if len(q.ops) == 0 {
			q.mu.Unlock()
			return done, dropped, nil
		}
		op := q.ops[0]
		q.mu.Unlock()

		runErr := q.run(ctx, r, op)
		if errors.Is(runErr, errNotYet) {
			return done, dropped, nil
		}
		q.mu.Lock()
		switch {
		case runErr == nil || errors.Is(runErr, ErrNotFound) || errors.Is(runErr, errSkip) || errors.Is(runErr, ErrRefused):
			q.ops = q.ops[1:]
			if err := q.saveLocked(); err != nil {
				q.mu.Unlock()
				return done, dropped, err
			}
			q.mu.Unlock()
			done++
			code := "ondemand.op_done"
			if runErr != nil && !errors.Is(runErr, errSkip) {
				code = "ondemand.op_dropped"
				dropped++
			}
			report(Event{Code: code, Path: op.Local, Params: map[string]any{"kind": op.Kind, "from": op.From, "to": op.To, "reason": errText(runErr)}, Err: runErr})
		default:
			q.ops[0].Tries++
			q.ops[0].LastErr = runErr.Error()
			_ = q.saveLocked()
			q.mu.Unlock()
			report(Event{Code: "ondemand.op_failed", Path: op.Local, Params: map[string]any{"kind": op.Kind, "from": op.From, "to": op.To, "tries": op.Tries + 1, "error": runErr.Error()}})
			return done, dropped, runErr
		}
	}
}

var errSkip = errors.New("ondemand: not needed any more")

// errNotYet: the operation waits for something still happening here (a
// move out of the root that has not finished).
var errNotYet = errors.New("ondemand: not yet")

// moveOutWait is how long a delete that follows a move out of the root
// waits for the item to leave before it is given up (the move failed).
const moveOutWait = 2 * time.Minute

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func (q *Queue) run(ctx context.Context, r Remote, op Op) error {
	switch op.Kind {
	case "move":
		if op.From == op.To {
			return errSkip
		}
		return r.Move(ctx, op.From, op.To)
	case "remove":
		if op.IfGone && op.Local != "" {
			if _, err := os.Lstat(op.Local); err == nil {
				if now().Sub(op.Added) < moveOutWait {
					return errNotYet
				}
				return errSkip
			}
		}
		return r.Remove(ctx, op.From)
	}
	return fmt.Errorf("ondemand: unknown operation %q", op.Kind)
}
