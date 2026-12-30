package smbserve

import (
	"strings"
	"sync"

	"github.com/brf-tech/filex/backend/internal/localname"
	"github.com/brf-tech/filex/backend/internal/smbserve/internal/wire"
)

// CHANGE_NOTIFY. A client watches a folder by keeping a CHANGE_NOTIFY request
// pending on it; when something in the folder changes the request completes
// with what changed, and the client sends the next one. Changes that happen
// while no request is pending wait on the watch, so none is lost between two
// requests.
//
// What this server does itself is reported with its name. What Served.Changed
// says happened elsewhere has none: the client is told to list the folder again.

// FILE_ACTION_* values of FILE_NOTIFY_INFORMATION.
const (
	actionAdded      uint32 = 1
	actionRemoved    uint32 = 2
	actionModified   uint32 = 3
	actionRenamedOld uint32 = 4
	actionRenamedNew uint32 = 5
)

// FILE_NOTIFY_CHANGE_* completion filter bits.
const (
	notifyFileName   uint32 = 0x001
	notifyDirName    uint32 = 0x002
	notifyAttributes uint32 = 0x004
	notifySize       uint32 = 0x008
	notifyLastWrite  uint32 = 0x010
	notifyCreation   uint32 = 0x040
)

const (
	notifyWatchTree = 0x0001 // SMB2_WATCH_TREE
	notifyMaxQueue  = 256    // Beyond this the client is told to list again
)

type notifyEvent struct {
	action uint32
	name   string // Relative to the watched folder, with backslashes
}

type pendingNotify struct {
	op        *asyncOp
	maxOutput uint32
}

// watch is one folder handle that a client watches.
type watch struct {
	c      *conn
	dir    string
	key    string // Of the folder, in the registry
	filter uint32
	tree   bool

	mu       sync.Mutex
	queue    []notifyEvent
	overflow bool
	pending  []pendingNotify
	closed   bool
}

// watchers holds every watch of a server, by folder.
type watchers struct {
	mu    sync.Mutex
	byDir map[string]map[*watch]struct{}
}

// relativeName is p as seen from the watched folder, or false when p is not
// inside it.
func relativeName(dir, p string, tree bool) (string, bool) {
	var rel string
	if dir == "" {
		rel = p
	} else {
		lowerP, lowerDir := localname.Lower(p), localname.Lower(dir)
		if !strings.HasPrefix(lowerP, lowerDir+"/") {
			return "", false
		}
		rel = p[len(dir)+1:]
	}
	if rel == "" || !tree && strings.Contains(rel, "/") {
		return "", false
	}
	return strings.ReplaceAll(rel, "/", "\\"), true
}

func (ws *watchers) add(w *watch) {
	ws.mu.Lock()
	defer ws.mu.Unlock()
	if ws.byDir == nil {
		ws.byDir = map[string]map[*watch]struct{}{}
	}
	if ws.byDir[w.key] == nil {
		ws.byDir[w.key] = map[*watch]struct{}{}
	}
	ws.byDir[w.key][w] = struct{}{}
}

func (ws *watchers) remove(w *watch) {
	ws.mu.Lock()
	defer ws.mu.Unlock()
	set := ws.byDir[w.key]
	delete(set, w)
	if len(set) == 0 {
		delete(ws.byDir, w.key)
	}
}

// changedElsewhere has everybody who watches p, or a folder it is in, list
// again.
func (ws *watchers) changedElsewhere(p string) {
	key := fileKey(p)
	ws.mu.Lock()
	targets := []*watch{}
	for dir, set := range ws.byDir {
		for w := range set {
			switch {
			case key == "" || dir == key || dir == fileKey(dirName(p)),
				strings.HasPrefix(dir, key+"/"),
				w.tree && (dir == "" || strings.HasPrefix(key, dir+"/")):
				targets = append(targets, w)
			}
		}
	}
	ws.mu.Unlock()
	for _, w := range targets {
		w.mu.Lock()
		if !w.closed {
			w.overflow, w.queue = true, nil
		}
		w.mu.Unlock()
		w.deliver()
	}
}

// changed reports a change this server made, to every watch it concerns.
// kind is the filter bit the change matches.
func (ws *watchers) changed(p string, action, kind uint32) {
	// A stream changing is no change to the folder listing
	if p == "" || isStreamPath(p) {
		return
	}
	ws.mu.Lock()
	targets := []*watch{}
	names := []string{}
	// The folder itself, then every folder above it for tree watches
	for dir, first := dirName(p), true; ; first = false {
		for w := range ws.byDir[fileKey(dir)] {
			if w.filter&kind == 0 || !first && !w.tree {
				continue
			}
			if rel, ok := relativeName(w.dir, p, w.tree); ok {
				targets = append(targets, w)
				names = append(names, rel)
			}
		}
		if dir == "" {
			break
		}
		dir = dirName(dir)
	}
	ws.mu.Unlock()

	for i, w := range targets {
		w.post(notifyEvent{action: action, name: names[i]})
	}
}

// renamed reports a rename: a pair in one folder, else a removal and an add.
func (ws *watchers) renamed(from, to string, isDir bool) {
	kind := nameKind(isDir)
	if localname.Lower(dirName(from)) == localname.Lower(dirName(to)) {
		ws.changedPair(from, to, kind)
		return
	}
	ws.changed(from, actionRemoved, kind)
	ws.changed(to, actionAdded, kind)
}

// changedPair posts the old and new name together, so that a client never
// sees one without the other.
func (ws *watchers) changedPair(from, to string, kind uint32) {
	ws.mu.Lock()
	type hit struct {
		w        *watch
		old, new string
	}
	hits := []hit{}
	for dir, first := dirName(from), true; ; first = false {
		for w := range ws.byDir[fileKey(dir)] {
			if w.filter&kind == 0 || !first && !w.tree {
				continue
			}
			oldRel, ok1 := relativeName(w.dir, from, w.tree)
			newRel, ok2 := relativeName(w.dir, to, w.tree)
			if ok1 && ok2 {
				hits = append(hits, hit{w, oldRel, newRel})
			}
		}
		if dir == "" {
			break
		}
		dir = dirName(dir)
	}
	ws.mu.Unlock()
	for _, h := range hits {
		h.w.post(notifyEvent{actionRenamedOld, h.old}, notifyEvent{actionRenamedNew, h.new})
	}
}

// post queues events and completes a pending request with them.
func (w *watch) post(events ...notifyEvent) {
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return
	}
	if !w.overflow {
		if len(w.queue)+len(events) > notifyMaxQueue {
			w.overflow = true
			w.queue = nil
		} else {
			w.queue = append(w.queue, events...)
		}
	}
	w.mu.Unlock()
	w.deliver()
}

// deliver hands the queue to the oldest pending request still waiting.
func (w *watch) deliver() {
	for {
		w.mu.Lock()
		if len(w.pending) == 0 || len(w.queue) == 0 && !w.overflow {
			w.mu.Unlock()
			return
		}
		p := w.pending[0]
		w.pending = w.pending[1:]
		res, events, overflow := w.takeLocked(p.maxOutput)
		w.mu.Unlock()
		if w.c.finishAsyncResponse(p.op, res) {
			return
		}
		// That request was cancelled in the meantime: keep the events for
		//the next one
		w.mu.Lock()
		if overflow {
			w.overflow = true
		} else {
			w.queue = append(events, w.queue...)
		}
		w.mu.Unlock()
	}
}

// takeLocked empties the queue into a response that fits maxOutput, or into
// STATUS_NOTIFY_ENUM_DIR, which makes the client list the folder again.
func (w *watch) takeLocked(maxOutput uint32) (*response, []notifyEvent, bool) {
	events := w.queue
	w.queue = nil
	if w.overflow {
		w.overflow = false
		return &response{status: wire.StatusNotifyEnumDir, body: notifyResult(nil)}, nil, true
	}
	data := encodeNotify(events)
	if uint32(len(data)) > maxOutput {
		return &response{status: wire.StatusNotifyEnumDir, body: notifyResult(nil)}, nil, true
	}
	return &response{body: notifyResult(data)}, events, false
}

// ready answers at once when changes are already waiting.
func (w *watch) ready(maxOutput uint32) *response {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.queue) == 0 && !w.overflow {
		return nil
	}
	res, _, _ := w.takeLocked(maxOutput)
	return res
}

// wait parks a request until something changes.
func (w *watch) wait(op *asyncOp, maxOutput uint32) {
	w.mu.Lock()
	closed := w.closed
	if !closed {
		w.pending = append(w.pending, pendingNotify{op: op, maxOutput: maxOutput})
	}
	w.mu.Unlock()
	if closed {
		w.c.wg.Add(1)
		go func() {
			defer w.c.wg.Done()
			w.c.finishAsync(op, wire.StatusNotifyCleanup, nil)
		}()
		return
	}
	// A change may have landed between ready and now
	w.deliver()
}

// encodeNotify writes FILE_NOTIFY_INFORMATION entries, each on 4 bytes.
func encodeNotify(events []notifyEvent) []byte {
	if len(events) == 0 {
		return nil
	}
	w := wire.NewWriter(64 * len(events))
	for i, e := range events {
		start := w.Len()
		name := wire.EncodeUTF16(e.name)
		w.U32(0)
		w.U32(e.action)
		w.U32(uint32(len(name)))
		w.Bytes(name)
		if i < len(events)-1 {
			w.Align(4)
			w.PutU32(start, uint32(w.Len()-start))
		}
	}
	return w.B
}

// notifyResult is the CHANGE_NOTIFY response around the entries.
func notifyResult(data []byte) []byte {
	w := wire.NewWriter(8 + len(data))
	w.U16(9)
	if len(data) == 0 {
		w.U16(0)
	} else {
		w.U16(wire.HeaderSize + 8)
	}
	w.U32(uint32(len(data)))
	w.Bytes(data)
	if len(data) == 0 {
		w.U8(0)
	}
	return w.B
}

// startWatch makes the watch of a folder handle on its first CHANGE_NOTIFY.
func (c *conn) startWatch(o *open, q *wire.ChangeNotifyRequest) *watch {
	o.metaMu.Lock()
	defer o.metaMu.Unlock()
	if o.watch != nil {
		return o.watch
	}
	dir := o.getPath()
	w := &watch{
		c:      c,
		dir:    dir,
		key:    fileKey(dir),
		filter: q.Filter,
		tree:   q.Flags&notifyWatchTree != 0,
	}
	o.watch = w
	o.tree.share.watches.add(w)
	return w
}

// endWatch stops a watch when its folder closes, and answers what is still
// pending with STATUS_NOTIFY_CLEANUP.
func (s *Server) endWatch(o *open) {
	o.metaMu.Lock()
	w := o.watch
	o.watch = nil
	o.metaMu.Unlock()
	if w == nil {
		return
	}
	o.tree.share.watches.remove(w)
	w.mu.Lock()
	w.closed = true
	pending := w.pending
	w.pending = nil
	w.mu.Unlock()
	for _, p := range pending {
		w.c.finishAsync(p.op, wire.StatusNotifyCleanup, nil)
	}
}
