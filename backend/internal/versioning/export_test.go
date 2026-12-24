package versioning

import "time"

// SetEmptyClock moves the clock the notes of empty writes run on, and starts
// with none: they are the process's, and every test's first file is row 1 of
// storage 1. The answer puts both back.
func SetEmptyClock(f func() time.Time) (restore func()) {
	prev := emptyNow
	forget := func() {
		emptyNotes.Lock()
		emptyNotes.m = map[emptyKey]emptyNote{}
		emptyNotes.Unlock()
	}
	forget()
	emptyNow = f
	return func() { emptyNow = prev; forget() }
}

// EmptyNotes is how many files are noted as written empty.
func EmptyNotes() int {
	emptyNotes.Lock()
	defer emptyNotes.Unlock()
	return len(emptyNotes.m)
}

// EmptyNotesMax is the bound of the notes.
const EmptyNotesMax = emptyNotesMax

// Restoring is how many versions of a file are held by a restore.
func (s *Service) Restoring(nodeID int64) int { return len(s.holds.of(nodeID)) }
