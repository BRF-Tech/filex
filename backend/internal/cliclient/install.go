package cliclient

import (
	"crypto/rand"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
)

// InstallID is a random id that stays the same on this computer, kept beside
// the CLI's configuration: two computers may have one name. Where it cannot be
// kept it is new every time.
func InstallID() string {
	raw := make([]byte, 16)
	_, _ = rand.Read(raw)
	id := hex.EncodeToString(raw)
	cfg, err := DefaultConfigPath()
	if err != nil {
		return id
	}
	file := filepath.Join(filepath.Dir(cfg), "computer-id")
	if had := readInstallID(file); had != "" {
		return had
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return id
	}
	// Whole or not at all, and the first one stays: two may start at once.
	tmp := file + "." + id
	if err := os.WriteFile(tmp, []byte(id+"\n"), 0o600); err != nil {
		return id
	}
	defer os.Remove(tmp)
	if os.Link(tmp, file) != nil && readInstallID(file) == "" {
		_ = os.Rename(tmp, file) // a disk without hard links, or a damaged file
	}
	if had := readInstallID(file); had != "" {
		return had
	}
	return id
}

func readInstallID(file string) string {
	b, err := os.ReadFile(file)
	id := strings.TrimSpace(string(b))
	if _, derr := hex.DecodeString(id); err != nil || derr != nil || len(id) != 32 {
		return ""
	}
	return id
}
