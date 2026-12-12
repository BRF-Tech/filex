package main

import (
	"context"
	"sync"
	"time"

	"github.com/brf-tech/filex/backend/internal/cliclient"
	"github.com/brf-tech/filex/backend/internal/homename"
)

// homeNamesEvery is how long one answer about the accounts' own folders
// serves the passes of a `filex sync run`: a folder made for a new account
// meanwhile is named from the next answer on.
const homeNamesEvery = 5 * time.Minute

// homeNamesWait bounds one question, so a slow server holds no pass for long.
const homeNamesWait = 20 * time.Second

// homeNamer keeps what the server tells about the accounts' own folders
// (cliclient.OwnFolders) for the engine (Engine.HomeNames) and for Files
// On-Demand (Provider.HomeNames): one answer for both, so a folder is called
// the same in a mirror and in File Explorer (internal/homename, GitHub #163).
// A question that fails keeps the last answer; with none, folders keep their
// uid for that pass.
type homeNamer struct {
	ask func(ctx context.Context) (homename.Names, error)
	now func() time.Time

	mu    sync.Mutex
	names homename.Names
	at    time.Time
	asked bool
}

func newHomeNamer(api *cliclient.Client) *homeNamer {
	return &homeNamer{
		ask: func(ctx context.Context) (homename.Names, error) {
			own, label, others, err := api.OwnFolders(ctx)
			if err != nil {
				return nil, err
			}
			return homename.New(own, label, others), nil
		},
		now: time.Now,
	}
}

// get is the names for a pass, asking the server again when the last answer
// is older than homeNamesEvery. One question at a time: a pass that comes
// while another asks uses the last answer.
func (h *homeNamer) get(ctx context.Context) homename.Names {
	if h == nil {
		return nil
	}
	h.mu.Lock()
	if h.asked && h.now().Sub(h.at) < homeNamesEvery {
		n := h.names
		h.mu.Unlock()
		return n
	}
	h.asked, h.at = true, h.now()
	h.mu.Unlock()

	c, cancel := context.WithTimeout(ctx, homeNamesWait)
	n, err := h.ask(c)
	cancel()

	h.mu.Lock()
	defer h.mu.Unlock()
	if err == nil {
		h.names = n
	}
	return h.names
}

// cached is the last answer, without asking: Files On-Demand names
// placeholders inside a Windows callback, which must not wait on the network.
func (h *homeNamer) cached() homename.Names {
	if h == nil {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.names
}
