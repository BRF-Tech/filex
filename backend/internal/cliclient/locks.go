package cliclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"time"
)

// Who is editing a file (/api/files/locks): `filex mount` takes a lock on the
// document a program opens for writing, so that the next person is told.

// ErrNoFileLocks is a server that has no such locks: an older one, or one
// where they are switched off.
var ErrNoFileLocks = errors.New("this server keeps no locks on files")

// fileLockTokens is how many locks one request may name (the server's bound).
const fileLockTokens = 500

// FileLock is a lock this client holds.
type FileLock struct {
	Token string `json:"token"`
	// RenewSeconds is how often to renew it, LeaseSeconds how long it lasts
	// without that.
	RenewSeconds int `json:"renew_seconds"`
	LeaseSeconds int `json:"lease_seconds"`
	// ReleaseSeconds is how long to keep it after the last program closed the
	// file. 0: the server does not say (an older one).
	ReleaseSeconds int `json:"release_seconds"`
}

// FileLockHolder is who has a file.
type FileLockHolder struct {
	Name  string    `json:"name"`
	Since time.Time `json:"since"`
	// Mine: it is the caller's own account. Only then are Client, Label (the
	// computer's name) and Device (InstallID) said.
	Mine   bool   `json:"mine"`
	Client string `json:"client"`
	Label  string `json:"label"`
	Device string `json:"device"`
}

// FileLockedError is a lock somebody else has.
type FileLockedError struct {
	Holder FileLockHolder
	// Message is the server's sentence, in the account's language.
	Message string
}

func (e *FileLockedError) Error() string { return e.Message }

// FileLockRenewal is what became of one lock.
type FileLockRenewal struct {
	Token string `json:"token"`
	// Lost is why it is gone: expired, broken, taken or denied; "" while it
	// is held. By is who broke or has it, when that may be said.
	Lost string `json:"lost"`
	By   string `json:"by"`
}

// noFileLocks tells an answer about the locks from one about the file: a
// server without them has no such address, and one that has says not_found in
// words.
func noFileLocks(err error) error {
	var ae *APIError
	if errors.As(err, &ae) {
		switch {
		case ae.Status == http.StatusNotImplemented, ae.Status == http.StatusMethodNotAllowed,
			ae.Status == http.StatusNotFound && ae.Code != "not_found":
			return fmt.Errorf("%w (%w)", ErrNoFileLocks, err)
		}
	}
	return err
}

// TakeFileLock takes the lock on remote; label names this computer and device
// is its InstallID, and only the account itself is shown them. A lock somebody has is a *FileLockedError.
func (c *Client) TakeFileLock(ctx context.Context, remote, label, device string) (*FileLock, error) {
	raw, err := c.postJSON(ctx, "/api/files/locks", map[string]string{"path": remote, "client": "mount", "label": label, "device": device})
	var ae *APIError
	if errors.As(err, &ae) && ae.Status == http.StatusLocked && ae.Code == "file_locked" {
		var body struct {
			Holder FileLockHolder `json:"holder"`
		}
		if jerr := json.Unmarshal(ae.Body, &body); jerr != nil {
			return nil, err
		}
		return nil, &FileLockedError{Holder: body.Holder, Message: ae.Message}
	}
	if err != nil {
		return nil, noFileLocks(err)
	}
	var l FileLock
	if err := json.Unmarshal(raw, &l); err != nil || l.Token == "" {
		// The web app's page, which some servers answer to any address.
		return nil, ErrNoFileLocks
	}
	return &l, nil
}

// FileLockOn answers who has remote, nil for nobody.
func (c *Client) FileLockOn(ctx context.Context, remote string) (*FileLockHolder, error) {
	req, err := c.newRequest(ctx, http.MethodGet, "/api/files/locks", url.Values{"path": {remote}}, nil)
	if err != nil {
		return nil, err
	}
	raw, err := c.doJSON(req)
	if err != nil {
		return nil, noFileLocks(err)
	}
	var body struct {
		Lock *FileLockHolder `json:"lock"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		return nil, ErrNoFileLocks
	}
	return body.Lock, nil
}

// ConflictKept has the server tell the person who saved remote before that
// both versions were kept: this client met their save, and one of the two is
// now called name, in the same folder. theirsIsCopy: that one is theirs, and
// not the one under the document's name - then this is called BEFORE the
// document gets this client's version, which would be its last save.
//
// Every surface that keeps two versions calls this (mount, sync, Files
// On-Demand). Nothing depends on it, so it answers nothing: an older server
// says 404, and one that does not answer is given up on soon.
func (c *Client) ConflictKept(ctx context.Context, remote, name string, theirsIsCopy bool) {
	theirs := "name"
	if theirsIsCopy {
		theirs = "copy"
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if _, err := c.postJSON(ctx, "/api/files/conflict-copy", map[string]string{"path": remote, "copy": name, "theirs": theirs}); err != nil {
		slog.Debug("conflict copy: the other person was not told", slog.String("err", err.Error()))
	}
}

// RenewFileLocks renews the locks and answers what became of each.
func (c *Client) RenewFileLocks(ctx context.Context, tokens []string) ([]FileLockRenewal, error) {
	var out []FileLockRenewal
	for len(tokens) > 0 {
		n := min(len(tokens), fileLockTokens)
		raw, err := c.postJSON(ctx, "/api/files/locks/renew", map[string][]string{"tokens": tokens[:n]})
		if err != nil {
			return out, noFileLocks(err)
		}
		var body struct {
			Locks []FileLockRenewal `json:"locks"`
		}
		if err := json.Unmarshal(raw, &body); err != nil {
			// The web app's page: the server was replaced by an older one.
			return out, ErrNoFileLocks
		}
		out = append(out, body.Locks...)
		tokens = tokens[n:]
	}
	return out, nil
}

// ReleaseFileLocks gives the locks back. One that is gone already is no error.
func (c *Client) ReleaseFileLocks(ctx context.Context, tokens []string) error {
	for len(tokens) > 0 {
		n := min(len(tokens), fileLockTokens)
		if _, err := c.postJSON(ctx, "/api/files/locks/release", map[string][]string{"tokens": tokens[:n]}); err != nil {
			return noFileLocks(err)
		}
		tokens = tokens[n:]
	}
	return nil
}
