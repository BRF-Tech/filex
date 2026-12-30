package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/brf-tech/filex/backend/internal/cliclient"
	"github.com/brf-tech/filex/backend/internal/mountctl"
)

// logoutWithin is how long the server gets to end the session before it is
// forgotten here all the same.
var logoutWithin = 20 * time.Second

// drivesOfThisComputer is mountctl.Drives, for the tests.
var drivesOfThisComputer = mountctl.Drives

// logoutResult is `filex client logout --json`.
type logoutResult struct {
	// OK: nothing of the session is left, here or on the server.
	OK  bool   `json:"ok"`
	URL string `json:"url,omitempty"`
	// Session: there was one saved.
	Session bool `json:"session"`
	// Revoked: the server does not accept it any more.
	Revoked bool `json:"revoked"`
	// Removed: it is no longer in Config.
	Removed bool   `json:"removed"`
	Config  string `json:"config"`
	// APIKey is where a key was given that this command left alone
	// ("--token", "FILEX_TOKEN"), never the key.
	APIKey string `json:"api_key,omitempty"`
	Error  string `json:"error,omitempty"`
}

func clientLogoutCmd(opts *clientOpts) *cobra.Command {
	var force bool
	c := &cobra.Command{
		Use:   "logout",
		Short: "End the saved session on the server and remove it from ~/.filex/cli.yaml",
		Long: "End the session that `filex client login` saved: on the server, so that the token is\n" +
			"worth nothing to whoever has a copy, and in ~/.filex/cli.yaml. The address and the\n" +
			"realm stay there for the next login.\n\n" +
			"When the server cannot be reached, the session is removed from this computer all the\n" +
			"same. The command says that it is still open on the server, until it runs out, and\n" +
			"ends with an error.\n\n" +
			"An API key is not a session: one given with --token or FILEX_TOKEN is neither used nor\n" +
			"ended. It is deleted in the browser, under Connections, API keys.\n\n" +
			"While a drive of `filex mount` on this computer uses the session, nothing is signed\n" +
			"out: detach the drive first, so that what was written on it is saved. --force signs out\n" +
			"anyway. A running `filex sync` that uses the session stops and asks for a login.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			cfgPath, err := cliclient.DefaultConfigPath()
			if err != nil {
				return err
			}
			// ⚠ Without FILEX_TOKEN: it would win over the saved session, and
			// this command would end, or try to, what it was not asked to.
			conn, err := cliclient.Resolve(opts.url, "", cfgPath, func(k string) string {
				if k == "FILEX_TOKEN" {
					return ""
				}
				return os.Getenv(k)
			})
			if err != nil {
				return err
			}
			opts.tls.apply(&conn)
			res := logoutResult{URL: conn.URL, Config: cfgPath}
			switch {
			case strings.TrimSpace(opts.token) != "":
				res.APIKey = "--token"
			case strings.TrimSpace(os.Getenv("FILEX_TOKEN")) != "":
				res.APIKey = "FILEX_TOKEN"
			}
			if conn.SavedURL != "" {
				return fmt.Errorf("nothing was signed out: the saved session is for %s, not for %s; run `filex client logout --url %s`",
					conn.SavedURL, conn.URL, conn.SavedURL)
			}
			if conn.Token == "" {
				res.OK = true
				return res.say(cmd, opts.json)
			}
			res.Session = true
			if !force {
				if err := drivesUsing(cmd, conn); err != nil {
					return err
				}
			}

			ctx, cancel := context.WithTimeout(cmd.Context(), logoutWithin)
			defer cancel()
			revokeErr := cliclient.New(conn).Logout(ctx)
			res.Revoked = revokeErr == nil

			// ⚠ Whatever the server said: who signs out of this computer must
			// not find the token still on it because the network was down.
			saveErr := cliclient.ForgetSession(cfgPath, conn.Token)
			res.Removed = saveErr == nil
			res.OK = res.Revoked && res.Removed

			var failed []error
			if revokeErr != nil {
				where := "It was removed from this computer"
				if saveErr != nil {
					where = "It could not be removed from this computer either"
				}
				failed = append(failed, fmt.Errorf("the session is still open on %s: %w. %s; on the server it runs out by itself, 12 hours after the login. "+
					"To end it now, change your password there, or ask an administrator to end your access", conn.URL, revokeErr, where))
			}
			if saveErr != nil {
				failed = append(failed, fmt.Errorf("the session could not be removed from %s: %w", cfgPath, saveErr))
			}
			err = errors.Join(failed...)
			if err != nil {
				res.Error = err.Error()
			}
			if serr := res.say(cmd, opts.json); serr != nil {
				return serr
			}
			return err
		},
	}
	c.Flags().BoolVar(&force, "force", false, "sign out although a filex drive on this computer uses the session: it answers with errors from then on, and what it has not uploaded yet stays on this computer (filex mount recover)")
	return quiet(c)
}

func (r logoutResult) say(cmd *cobra.Command, asJSON bool) error {
	out := cmd.OutOrStdout()
	if asJSON {
		b, err := json.Marshal(r)
		if err != nil {
			return err
		}
		fmt.Fprintln(out, string(b))
		return nil
	}
	switch {
	case !r.Session:
		fmt.Fprintf(out, "No session is saved in %s\n", r.Config)
	case r.OK:
		fmt.Fprintf(out, "Signed out of %s\nThe session was ended on the server and removed from %s\n", r.URL, r.Config)
	}
	switch r.APIKey {
	case "":
	case "FILEX_TOKEN":
		fmt.Fprintln(cmd.ErrOrStderr(), "FILEX_TOKEN is set here and was not touched: an API key keeps working, and the filex commands in this shell keep using it. Unset it here; delete the key in the browser, under Connections, API keys.")
	default:
		fmt.Fprintf(cmd.ErrOrStderr(), "The API key given with %s was not touched: it keeps working until it is deleted in the browser, under Connections, API keys.\n", r.APIKey)
	}
	return nil
}

// drivesUsing refuses while a drive of this computer runs on conn's session.
// A mount too old to say which session it has counts when it is of the same
// server.
func drivesUsing(cmd *cobra.Command, conn cliclient.Conn) error {
	drives, err := drivesOfThisComputer(cmd.Context())
	if err != nil {
		fmt.Fprintf(cmd.ErrOrStderr(), "warning: could not look for filex drives that use this session: %v\n", err)
		return nil
	}
	defer hangUp(drives)
	mark := mountctl.SessionMark(conn.Token)
	var at []string
	for _, d := range drives {
		if d.Status.Session == mark || (d.Status.Session == "" && cliclient.SameServer(d.Status.Server, conn.URL)) {
			at = append(at, fmt.Sprintf("  %s (%s)", d.Status.Where, unmountHint(d.Status.Via, d.Status.Path)))
		}
	}
	if len(at) == 0 {
		return nil
	}
	return fmt.Errorf("nothing was signed out: a filex drive on this computer uses this session\n%s\n"+
		"Detach it first, so that what was written on it is saved. `filex client logout --force` signs out anyway: "+
		"the drive answers with errors from then on, and what it has not uploaded yet stays on this computer: `filex mount recover` lists it, and uploads it after the next login", strings.Join(at, "\n"))
}
