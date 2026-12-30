package main

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/mountfs"
)

// A notice's sentence names no command: the desktop app shows it as it is and
// has buttons. The terminal is told them beside it.
func TestHowTo_TheTerminalIsToldTheCommands(t *testing.T) {
	recovers := []mountfs.NoticeAction{mountfs.ActionRecover}
	for name, c := range map[string]struct {
		n    mountfs.Notice
		at   string
		says []string
	}{
		"left":        {n: mountfs.Notice{Kind: mountfs.NoticeLeft, Actions: recovers}, says: []string{"filex mount recover"}},
		"kept":        {n: mountfs.Notice{Kind: mountfs.NoticeKept, Actions: recovers, Copy: "/u/plan.txt"}, says: []string{"/u/plan.txt", "filex mount recover"}},
		"encrypted":   {n: mountfs.Notice{Kind: mountfs.NoticeKept, Actions: recovers, Copy: "/u/plan", Sealed: true}, says: []string{"filex decrypt", "filex mount recover"}},
		"not kept":    {n: mountfs.Notice{Kind: mountfs.NoticeKept}},
		"locked":      {n: mountfs.Notice{Kind: mountfs.NoticeLocked, Folder: "docs://A"}, at: "/m", says: []string{"filex mount unlock"}},
		"not up yet":  {n: mountfs.Notice{Kind: mountfs.NoticeLocked, Folder: "docs://A"}},
		"newer there": {n: mountfs.Notice{Kind: mountfs.NoticeNewer}, at: "/m"},
	} {
		t.Run(name, func(t *testing.T) {
			got := howTo("tr", c.at, c.n)
			require.Len(t, got, len(c.says))
			for i, want := range c.says {
				require.Contains(t, got[i], want)
			}
		})
	}
}
