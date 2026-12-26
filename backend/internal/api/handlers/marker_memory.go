package handlers

import (
	"sync"
	"time"
)

const (
	// noKeyFor is how long a listing believes "no key file there".
	noKeyFor = 10 * time.Second
	// noKeyMost bounds what is remembered; past it all of it is forgotten.
	noKeyMost = 10_000
)

// keyMemory remembers, for the listings, the folders whose storage said they
// hold no key file. On a remote storage with the lazy catalogue every listing
// asks about each folder above it, one request after another; somebody who
// opens a folder and the next one in it asks the same questions again.
//
// ⚠ For listings only, and only the "no". The doors that write ask for
// themselves. A folder encrypted through filex has its key file in the
// catalogue at once, and the catalogue is asked before this; one encrypted
// from outside is seen when the answer has aged.
type keyMemory struct {
	mu   sync.Mutex
	none map[folderKey]time.Time
	now  func() time.Time // nil: time.Now
}

type folderKey struct {
	storage int64
	dir     string
}

func (m *keyMemory) clock() time.Time {
	if m.now != nil {
		return m.now()
	}
	return time.Now()
}

// remembering is ask through the memory. An error is no answer and is not kept.
func (m *keyMemory) remembering(storageID int64, ask askMarker) askMarker {
	return func(dir string) (bool, error) {
		k := folderKey{storageID, dir}
		asked := m.clock()
		m.mu.Lock()
		at, known := m.none[k]
		m.mu.Unlock()
		if known && asked.Sub(at) < noKeyFor {
			return false, nil
		}
		there, err := ask(dir)
		m.mu.Lock()
		defer m.mu.Unlock()
		if err != nil || there {
			delete(m.none, k)
			return there, err
		}
		if m.none == nil || len(m.none) >= noKeyMost {
			m.none = map[folderKey]time.Time{}
		}
		m.none[k] = asked
		return false, nil
	}
}
