package capability

// SetSingleClickOpen records whether one click opens a file for people who
// chose nothing (model.Capabilities.DefaultOpenTrigger).
func (s *Service) SetSingleClickOpen(on bool) {
	s.mu.Lock()
	s.singleClickOpen = on
	s.cached = nil
	s.mu.Unlock()
}
