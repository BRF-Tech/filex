package config

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestUpdateKeepBackups(t *testing.T) {
	for value, want := range map[string]int{
		"": 3, "5": 5, " 1 ": 1, "0": 0,
		// Not a number of copies: all are kept, whatever the file says.
		"-1": 0, "two": 0, "1.5": 0,
	} {
		t.Setenv("FILEX_UPDATE_KEEP_BACKUPS", value)
		c := &Config{Update: UpdateConfig{KeepBackups: 3}}
		applyEnv(c)
		assert.Equal(t, want, c.Update.KeepBackups, "%q", value)
	}
}
