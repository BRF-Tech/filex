package cliclient

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// EnvInsecureSkipTLSVerify says for one run what --insecure-skip-tls-verify
// says: the desktop app starts its sync engine with it for an account that has
// the switch on, next to FILEX_URL and FILEX_TOKEN, because the switch is that
// connection's and an environment is per process.
const EnvInsecureSkipTLSVerify = "FILEX_INSECURE_SKIP_TLS_VERIFY"

// InsecureNotice is what the CLI says wherever the check is turned off: the
// same fixed sentence as under every such setting on the admin panel
// (`securityOff.note`), then what this one exposes.
const InsecureNotice = "This is not safe and not recommended. Apply it only if you know what you are doing. " +
	"The server's certificate is not checked, so anybody who can get between you and the server can pose as it: " +
	"read and change what crosses, and take your session."

// FileConfig is the on-disk shape of ~/.filex/cli.yaml. It carries a
// bearer token, so SaveFileConfig always writes it owner-only (0600).
type FileConfig struct {
	URL   string `yaml:"url"`
	Token string `yaml:"token"`
	// Realm is the tenant realm the session was signed in to, on a
	// multi-tenant server; it belongs to URL and is used again only by a
	// login at that address (Resolve). Omitted when empty, so a file without
	// one reads the same to an older CLI.
	Realm string `yaml:"realm,omitempty"`
	// InsecureSkipTLSVerify reaches URL without checking its certificate: a
	// filex server with a self-signed or private one. Like the token it belongs
	// to URL and goes nowhere else (Resolve). Omitted when off, so a file
	// without it reads the same to an older CLI.
	InsecureSkipTLSVerify bool `yaml:"insecure_skip_tls_verify,omitempty"`
}

// DefaultConfigPath returns the CLI config location: $FILEX_CLI_CONFIG
// when set (tests / unusual homes), otherwise ~/.filex/cli.yaml.
func DefaultConfigPath() (string, error) {
	if p := os.Getenv("FILEX_CLI_CONFIG"); p != "" {
		return p, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve home dir: %w", err)
	}
	return filepath.Join(home, ".filex", "cli.yaml"), nil
}

// LoadFileConfig reads the CLI config. A missing file is not an error —
// it just yields the zero config so flags/env can still win.
func LoadFileConfig(path string) (FileConfig, error) {
	var cfg FileConfig
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return cfg, nil
	}
	if err != nil {
		return cfg, err
	}
	if err := yaml.Unmarshal(b, &cfg); err != nil {
		return cfg, fmt.Errorf("parse %s: %w", path, err)
	}
	return cfg, nil
}

// SaveFileConfig writes the CLI config with owner-only permissions. The
// explicit Chmod after the write covers a pre-existing file whose looser
// mode WriteFile would otherwise keep.
func SaveFileConfig(path string, cfg FileConfig) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	b, err := yaml.Marshal(cfg)
	if err != nil {
		return err
	}
	if err := os.WriteFile(path, b, 0o600); err != nil {
		return err
	}
	return os.Chmod(path, 0o600)
}

// ForgetSession removes the session token from the CLI config at path. What
// belongs to the address and not to the session stays, for the next login.
// A file that holds another token by now (a login since) is left as it is.
func ForgetSession(path, token string) error {
	cfg, err := LoadFileConfig(path)
	if err != nil {
		return err
	}
	if strings.TrimSpace(cfg.Token) != token {
		return nil
	}
	cfg.Token = ""
	return SaveFileConfig(path, cfg)
}

// Conn is the resolved server coordinate a client command runs against.
type Conn struct {
	URL   string
	Token string
	// Realm is the realm saved with URL in the config file ("" when the
	// resolved URL is another server's, or none was saved).
	Realm string
	// SavedURL is set when the config file holds a session that was NOT used
	// because it belongs to another address (this one): the caller says so
	// instead of a bare "no token".
	SavedURL string
	// InsecureSkipTLSVerify: this connection does not check the server's
	// certificate (FileConfig.InsecureSkipTLSVerify).
	InsecureSkipTLSVerify bool
}

// Resolve merges connection settings by precedence:
//
//	--url/--token flags  >  FILEX_URL/FILEX_TOKEN env  >  config file.
//
// ⚠ What the config file holds belongs to the address it was saved with - the
// session token above all: a --url or FILEX_URL that names another address
// gets neither the saved token nor the saved realm (SameServer). Sending it
// there would hand one server's session to another. A token given on purpose
// (--token, FILEX_TOKEN) goes to whichever address it is given with.
//
// ⚠ The same holds for the certificate switch: what one address was allowed
// says nothing about another, so a --url to a second server checks its
// certificate unless this run says otherwise (EnvInsecureSkipTLSVerify, or the
// flag, which the caller applies over this).
//
// getenv is injected so tests don't have to mutate the process env.
func Resolve(flagURL, flagToken, cfgPath string, getenv func(string) string) (Conn, error) {
	cfg, err := LoadFileConfig(cfgPath)
	if err != nil {
		return Conn{}, err
	}
	conn := Conn{
		URL:   firstNonEmpty(flagURL, getenv("FILEX_URL"), cfg.URL),
		Token: firstNonEmpty(flagToken, getenv("FILEX_TOKEN")),
	}
	conn.URL = strings.TrimRight(strings.TrimSpace(conn.URL), "/")
	conn.Token = strings.TrimSpace(conn.Token)
	home := SameServer(conn.URL, cfg.URL)
	if saved := strings.TrimSpace(cfg.Token); conn.Token == "" && saved != "" {
		if home {
			conn.Token = saved
		} else {
			conn.SavedURL = strings.TrimRight(strings.TrimSpace(cfg.URL), "/")
		}
	}
	if realm := strings.TrimSpace(cfg.Realm); realm != "" && home {
		conn.Realm = realm
	}
	conn.InsecureSkipTLSVerify = home && cfg.InsecureSkipTLSVerify
	if v := strings.TrimSpace(getenv(EnvInsecureSkipTLSVerify)); v != "" {
		// A value that reads as nothing keeps the check on.
		skip, _ := strconv.ParseBool(v)
		conn.InsecureSkipTLSVerify = skip
	}
	return conn, nil
}

// SameServer reports whether two server URLs name the same address: the same
// scheme, the same host (case and a final dot aside), the same port (the
// scheme's default one written or not) and the same base path (a trailing
// slash aside). Another name for the same machine - its IP, a short name - is
// another address: nothing here can prove it is the same server.
func SameServer(a, b string) bool {
	ka, okA := serverKey(a)
	kb, okB := serverKey(b)
	return okA && okB && ka == kb
}

func serverKey(raw string) (string, bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" || u.Opaque != "" {
		return "", false
	}
	scheme := strings.ToLower(u.Scheme)
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	port := u.Port()
	if (scheme == "https" && port == "443") || (scheme == "http" && port == "80") {
		port = ""
	}
	if host == "" {
		return "", false
	}
	return scheme + "://" + host + " " + port + " " + strings.TrimRight(u.EscapedPath(), "/"), true
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
