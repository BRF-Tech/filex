package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/brf-tech/filex/backend/internal/cloudfiles"
)

// mirror is the spike's provider: src plays the server, root is the sync
// root. Paths map one to one (rel(root, local) == rel(src, remote)).
type mirror struct {
	cloudfiles.NopProvider
	root, src string
	delay     time.Duration
	log       func(string, ...any)
	// What it answers NOTIFY_DEHYDRATE (serve -dehydrate-notify): veto
	// refuses; self lets it and then frees the file from this process too.
	dehydrateVeto, dehydrateSelf bool
}

// Dehydrate answers Windows' question before another process frees a file.
func (m *mirror) Dehydrate(ctx context.Context, req *cloudfiles.Request) error {
	if m.dehydrateVeto {
		return errors.New("refused (serve -dehydrate-veto)")
	}
	if m.dehydrateSelf {
		path := req.Path
		go func() {
			time.Sleep(200 * time.Millisecond) // after the answer has gone out
			t0 := time.Now()
			err := cloudfiles.Dehydrate(path)
			m.log("notify_self_dehydrate", "path", path, "ms", time.Since(t0).Milliseconds(), "err", fmt.Sprint(err))
		}()
	}
	return nil
}

func (m *mirror) rel(local string) (string, error) {
	r, err := filepath.Rel(m.root, local)
	if err != nil {
		return "", err
	}
	if r == ".." || strings.HasPrefix(r, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("%s is outside %s", local, m.root)
	}
	return r, nil
}

func (m *mirror) remote(local string) (string, error) {
	r, err := m.rel(local)
	if err != nil {
		return "", err
	}
	return filepath.Join(m.src, r), nil
}

func (m *mirror) FetchPlaceholders(ctx context.Context, req *cloudfiles.Request) ([]cloudfiles.Placeholder, error) {
	dir, err := m.remote(req.Path)
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	rel, _ := m.rel(req.Path)
	var out []cloudfiles.Placeholder
	for _, e := range entries {
		fi, err := e.Info()
		if err != nil {
			return nil, err
		}
		p := cloudfiles.Placeholder{
			Name:     e.Name(),
			Dir:      e.IsDir(),
			Modified: fi.ModTime(),
			Identity: []byte("v1:" + filepath.ToSlash(filepath.Join(rel, e.Name()))),
		}
		if !e.IsDir() {
			p.Size = fi.Size()
		} else if sub, err := os.ReadDir(filepath.Join(dir, e.Name())); err == nil && len(sub) == 0 {
			p.Populated = true
		}
		out = append(out, p)
	}
	return out, nil
}

func (m *mirror) FetchData(ctx context.Context, req *cloudfiles.Request, offset, length int64, w *cloudfiles.DataWriter) error {
	path, err := m.remote(req.Path)
	if err != nil {
		return err
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return err
	}
	buf := make([]byte, 1<<20)
	for left := length; left > 0; {
		if m.delay > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(m.delay):
			}
		}
		n := int64(len(buf))
		if n > left {
			n = left
		}
		k, err := io.ReadFull(f, buf[:n])
		if k > 0 {
			if _, werr := w.Write(buf[:k]); werr != nil {
				return werr
			}
			left -= int64(k)
		}
		if err != nil {
			if errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF) {
				return fmt.Errorf("server file shorter than the placeholder: %w", err)
			}
			return err
		}
	}
	return nil
}

func (m *mirror) Deleted(req *cloudfiles.Request, info cloudfiles.DeleteInfo) {
	path, err := m.remote(req.Path)
	if err != nil {
		m.log("server_delete_failed", "path", req.Path, "err", err.Error())
		return
	}
	err = os.RemoveAll(path)
	m.log("server_delete", "path", path, "err", fmt.Sprint(err))
}

func (m *mirror) Renamed(req *cloudfiles.Request, source string, dir bool) {
	from, err1 := m.remote(source)
	to, err2 := m.remote(req.Path)
	switch {
	case err1 != nil:
		// Moved in from outside: a new item, which the spike does not
		// upload.
		m.log("server_rename_skipped", "source", source, "path", req.Path)
		return
	case err2 != nil:
		// Moved out of the root: a delete on the server.
		err := os.RemoveAll(from)
		m.log("server_delete", "path", from, "reason", "moved out", "err", fmt.Sprint(err))
		return
	}
	err := os.Rename(from, to)
	m.log("server_rename", "from", from, "to", to, "err", fmt.Sprint(err))
}

// logger writes JSON lines.
type logger struct {
	mu sync.Mutex
	f  *os.File
}

func newLogger(path string) (*logger, error) {
	l := &logger{}
	if path != "" {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
		if err != nil {
			return nil, err
		}
		l.f = f
	}
	return l, nil
}

func (l *logger) event(name string, kv ...any) {
	m := map[string]any{"t": time.Now().UTC().Format(time.RFC3339Nano), "event": name}
	for i := 0; i+1 < len(kv); i += 2 {
		m[fmt.Sprint(kv[i])] = kv[i+1]
	}
	b, _ := json.Marshal(m)
	l.mu.Lock()
	defer l.mu.Unlock()
	os.Stderr.Write(append(b, '\n'))
	if l.f != nil {
		l.f.Write(append(b, '\n'))
	}
}

func (l *logger) close() {
	if l.f != nil {
		l.f.Close()
	}
}
