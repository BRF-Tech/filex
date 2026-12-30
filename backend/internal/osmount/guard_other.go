//go:build !linux && !darwin && !windows

package osmount

func (a Attachment) detach() error { return nil }
