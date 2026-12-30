//go:build !windows

package osmount

// FreeDriveLetter: there are none here.
func FreeDriveLetter() string { return "" }
