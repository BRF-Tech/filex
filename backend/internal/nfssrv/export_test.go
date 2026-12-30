package nfssrv

import "time"

// SetPlaceholderStay shortens how long a refused file's empty one stays.
func SetPlaceholderStay(d time.Duration) (back func()) {
	old := placeholderStay
	placeholderStay = d
	return func() { placeholderStay = old }
}

// SetEarlyStay shortens how long parts of a file wait for its start.
func SetArrivalStay(d time.Duration) func() {
	old := arrivalStay
	arrivalStay = d
	return func() { arrivalStay = old }
}

func SetEarlyStay(d time.Duration) (back func()) {
	old := earlyStay
	earlyStay = d
	return func() { earlyStay = old }
}

// ForgetSaves makes the next write of every file the first of a save, as after
// a minute of quiet.
func ForgetSaves(s *Server) {
	s.saves.mu.Lock()
	defer s.saves.mu.Unlock()
	clear(s.saves.last)
}
