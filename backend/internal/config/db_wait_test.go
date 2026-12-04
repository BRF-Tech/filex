package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// FILEX_DB_WAIT / db.wait: how long `filex serve` waits for a database server
// that is still starting (GitHub #147). 0 is "do not wait", not the default.
func TestDBWait(t *testing.T) {
	t.Setenv("FILEX_DB_WAIT", "")
	cfg, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.DB.Wait != 2*time.Minute || DefaultDBWait != 2*time.Minute {
		t.Fatalf("default: %s (DefaultDBWait %s), want 2m", cfg.DB.Wait, DefaultDBWait)
	}
	for env, want := range map[string]time.Duration{
		"45s":   45 * time.Second,
		" 5m ":  5 * time.Minute,
		"0":     0,
		"0s":    0,
		"junk":  DefaultDBWait,
		"-5s":   DefaultDBWait,
		"120":   DefaultDBWait, // a Go duration needs its unit
		"1h30m": 90 * time.Minute,
	} {
		t.Setenv("FILEX_DB_WAIT", env)
		cfg, err := Load("")
		if err != nil {
			t.Fatal(err)
		}
		if cfg.DB.Wait != want {
			t.Errorf("FILEX_DB_WAIT=%q: %s, want %s", env, cfg.DB.Wait, want)
		}
	}
}

func TestDBWaitYAML(t *testing.T) {
	t.Setenv("FILEX_DB_WAIT", "")
	for body, want := range map[string]time.Duration{
		"db: { driver: postgres, dsn: \"postgres://x\" }\n": DefaultDBWait,
		"db: { driver: postgres, wait: 10s }\n":             10 * time.Second,
		"db: { wait: 0s }\n":                                0,
		"db: { wait: -1s }\n":                               DefaultDBWait,
	} {
		p := filepath.Join(t.TempDir(), "config.yaml")
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		cfg, err := Load(p)
		if err != nil {
			t.Fatalf("%q: %v", body, err)
		}
		if cfg.DB.Wait != want {
			t.Errorf("%q: %s, want %s", body, cfg.DB.Wait, want)
		}
	}
	// The environment wins over the file, as everywhere.
	p := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(p, []byte("db: { wait: 10s }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FILEX_DB_WAIT", "3m")
	cfg, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.DB.Wait != 3*time.Minute {
		t.Fatalf("env over file: %s, want 3m", cfg.DB.Wait)
	}
}
