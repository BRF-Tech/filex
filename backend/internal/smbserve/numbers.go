package smbserve

import (
	"encoding/binary"
	"hash/fnv"
	"sync"
)

// numbers gives every file a 64 bit id. filex has none a drive could use.
//
// ⚠⚠ The number stays with the file and not with its name. macOS knows a file
// by it: with a number made of the path, a document an office program had just
// replaced was the replaced one to every program (filex-windows-lab run
// 52388721073: the old text was read, and the old file was "busy").
type numbers struct {
	mu sync.Mutex
	// of are the numbers that do not follow from the path: of what was made or
	// renamed here, and of names something left.
	of   map[string]uint64
	next uint64
}

// maxNumbers bounds the table. A file whose entry goes gets another number,
// and is another file to a system that kept something of it.
const maxNumbers = 1 << 16

func (n *numbers) at(p string) uint64 {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.look(p)
}

// look has n.mu. A file's number comes from its folder's, so what lies in a
// folder keeps its own when the folder is renamed.
func (n *numbers) look(p string) uint64 {
	if of, ok := n.of[p]; ok {
		return of
	}
	if p == "" {
		return 1
	}
	return number(n.look(dirName(p)), baseName(p))
}

func number(folder uint64, name string) uint64 {
	h := fnv.New64a()
	_, _ = h.Write(binary.LittleEndian.AppendUint64(nil, folder))
	_, _ = h.Write([]byte(name))
	return max(h.Sum64(), 2)
}

// made is called when there is a new file at p.
func (n *numbers) made(p string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.fresh(p)
}

func (n *numbers) renamed(from, to string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	was := n.look(from)
	n.fresh(from)
	n.of[to] = was
}

func (n *numbers) fresh(p string) {
	if n.of == nil {
		n.of = map[string]uint64{}
	}
	for name := range n.of {
		if len(n.of) < maxNumbers {
			break
		}
		delete(n.of, name)
	}
	n.next++
	n.of[p] = number(n.next, "\x00"+p) // no name has a NUL
}
