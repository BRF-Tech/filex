package config

import (
	"os"
	"path/filepath"
	"testing"
)

// Admin → Settings → General → Public address is read-only, and says why,
// when the environment or the config file names the address (task #408): Load
// records which of the two did. Neither: "" - the panel's value, or the guess.
func TestLoad_SaysWhatPinsThePublicURL(t *testing.T) {
	t.Setenv("FILEX_PUBLIC_URL", "")
	t.Setenv("FILEX_BASE_PATH", "")

	cfg, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.PublicURLSet || cfg.PublicURLFrom != "" {
		t.Errorf("nothing set: set=%v from=%q, want unset and unpinned", cfg.PublicURLSet, cfg.PublicURLFrom)
	}

	t.Setenv("FILEX_PUBLIC_URL", "https://files.example.com")
	cfg, err = Load("")
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.PublicURLSet || cfg.PublicURLFrom != PublicURLFromEnv {
		t.Errorf("FILEX_PUBLIC_URL: set=%v from=%q, want pinned by %q", cfg.PublicURLSet, cfg.PublicURLFrom, PublicURLFromEnv)
	}

	t.Setenv("FILEX_PUBLIC_URL", "")
	file := filepath.Join(t.TempDir(), "filex.yaml")
	if err := os.WriteFile(file, []byte("public_url: https://docs.example.com\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err = Load(file)
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.PublicURLSet || cfg.PublicURLFrom != PublicURLFromConfig {
		t.Errorf("public_url in the file: set=%v from=%q, want pinned by %q", cfg.PublicURLSet, cfg.PublicURLFrom, PublicURLFromConfig)
	}

	// The variable wins over the file, and says so.
	t.Setenv("FILEX_PUBLIC_URL", "https://files.example.com")
	cfg, err = Load(file)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.PublicURL != "https://files.example.com" || cfg.PublicURLFrom != PublicURLFromEnv {
		t.Errorf("both: url=%q from=%q, want the variable's", cfg.PublicURL, cfg.PublicURLFrom)
	}

	// The default written out by hand is still "nobody said".
	t.Setenv("FILEX_PUBLIC_URL", DefaultPublicURL)
	cfg, err = Load("")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.PublicURLSet || cfg.PublicURLFrom != "" {
		t.Errorf("the default spelled out: set=%v from=%q, want unset", cfg.PublicURLSet, cfg.PublicURLFrom)
	}
}
