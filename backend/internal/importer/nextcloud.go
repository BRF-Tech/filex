package importer

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"

	"github.com/brf-tech/filex/backend/internal/apierr"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/netguard"
	"github.com/brf-tech/filex/backend/internal/storage/drivers/webdav"
)

// maxAnswer is the longest answer read from the sign-in's endpoints.
const maxAnswer = 256 << 10

// NormalizeAddress reads what a person typed as their Nextcloud's address:
// the scheme may be missing (https), and an address copied from the browser
// may go on into a page of it. The answer has no query and no trailing slash.
func NormalizeAddress(raw string, rules Rules) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > 1024 {
		return "", &Refusal{Code: CodeBadAddress}
	}
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Opaque != "" || u.User != nil || u.Hostname() == "" || strings.ContainsAny(u.Host, "\\%@ ") {
		return "", &Refusal{Code: CodeBadAddress}
	}
	switch u.Scheme = strings.ToLower(u.Scheme); u.Scheme {
	case "https":
	case "http":
		// The credential would travel readable. On a network the
		// administrator opened, that is their call; anywhere else it is not
		// made for them.
		if !rules.AllowPrivate && !rules.Loopback {
			return "", &Refusal{Code: CodePlainHTTP}
		}
	default:
		return "", &Refusal{Code: CodeBadAddress}
	}
	if ip := net.ParseIP(u.Hostname()); ip != nil && rules.policy().Refused(ip) {
		return "", &Refusal{Code: CodePrivate}
	}
	p := strings.TrimRight(u.Path, "/")
	for _, page := range []string{"/index.php", "/remote.php", "/apps/files", "/apps/dashboard", "/login"} {
		if i := strings.Index(p+"/", page+"/"); i >= 0 {
			p = p[:i]
		}
	}
	p = strings.TrimRight(p, "/")
	if strings.Contains(p, "..") {
		return "", &Refusal{Code: CodeBadAddress}
	}
	return (&url.URL{Scheme: u.Scheme, Host: strings.ToLower(u.Host), Path: p}).String(), nil
}

// nextcloud talks to one server outside WebDAV: the sign-in flow and the
// account's own name.
type nextcloud struct {
	base   string
	client *http.Client
}

func newNextcloud(base string, rules Rules) *nextcloud {
	return &nextcloud{base: base, client: rules.policy().APIClient(requestTimeout)}
}

// do sends one request and reads its answer. A redirect is an answer, never
// followed (netguard.APIClient).
func (n *nextcloud) do(ctx context.Context, method, rel string, form url.Values, login, password string) (int, []byte, error) {
	defer n.client.CloseIdleConnections()
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req, err := http.NewRequestWithContext(ctx, method, n.base+rel, body)
	if err != nil {
		return 0, nil, &Refusal{Code: CodeBadAddress}
	}
	// Nextcloud names the app password it makes after the user agent: this
	// is what the person reads in their security settings.
	req.Header.Set("User-Agent", "filex import")
	req.Header.Set("OCS-APIRequest", "true")
	req.Header.Set("Accept", "application/json")
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if login != "" {
		req.SetBasicAuth(login, password)
	}
	resp, err := n.client.Do(req)
	if err != nil {
		if errors.Is(err, netguard.ErrPrivateTarget) {
			return 0, nil, &Refusal{Code: CodePrivate, Err: err}
		}
		if ctx.Err() != nil {
			return 0, nil, ctx.Err()
		}
		return 0, nil, &Refusal{Code: CodeUnreachable, Err: err}
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		return resp.StatusCode, nil, &Refusal{Code: CodeRedirected, Err: fmt.Errorf("answered %d", resp.StatusCode)}
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxAnswer))
	if err != nil {
		return 0, nil, &Refusal{Code: CodeUnreachable, Err: err}
	}
	return resp.StatusCode, data, nil
}

// SignIn is a Login Flow v2 under way: the person signs in at LoginURL in
// their own browser, with whatever their server asks (a second factor, single
// sign-on), and allows filex; filex then collects an app password made for
// it. They never type a password into filex.
type SignIn struct {
	URL      string
	LoginURL string
	// token collects the app password: a secret, kept on the server.
	token string
}

// StartSignIn begins the flow at a normalized address.
func StartSignIn(ctx context.Context, base string, rules Rules) (*SignIn, error) {
	n := newNextcloud(base, rules)
	code, data, err := n.do(ctx, http.MethodPost, "/index.php/login/v2", url.Values{}, "", "")
	if err != nil {
		return nil, err
	}
	var ans struct {
		Poll struct {
			Token string `json:"token"`
		} `json:"poll"`
		Login string `json:"login"`
	}
	if code != http.StatusOK || json.Unmarshal(data, &ans) != nil || ans.Poll.Token == "" {
		return nil, &Refusal{Code: CodeNotNextcloud, Err: fmt.Errorf("sign-in answered %d", code)}
	}
	login, err := onServer(base, ans.Login)
	if err != nil {
		return nil, err
	}
	return &SignIn{URL: base, LoginURL: login, token: ans.Poll.Token}, nil
}

// onServer is the page the server named, at the address the person gave.
//
// ⚠⚠ Only its path is taken. The answer comes from a server anybody may have
// typed, and the browser opens the result: an address of its choosing would
// make filex the one that sent the person to a copy of a sign-in page. (It is
// also often wrong: a Nextcloud behind a proxy that was not told its address
// names an internal one, or http.) The poll endpoint is not read at all.
func onServer(base, page string) (string, error) {
	b, err := url.Parse(base)
	if err != nil {
		return "", &Refusal{Code: CodeBadAddress}
	}
	u, err := url.Parse(page)
	if err != nil || u.Path == "" || strings.Contains(u.Path, "..") || !strings.HasPrefix(u.Path, b.Path+"/") || strings.HasPrefix(u.Path, "//") {
		return "", &Refusal{Code: CodeNotNextcloud, Err: errors.New("the sign-in page is not on the server")}
	}
	return (&url.URL{Scheme: b.Scheme, Host: b.Host, Path: u.Path, RawPath: u.RawPath, RawQuery: u.RawQuery}).String(), nil
}

// Poll asks whether the person has allowed filex: nil, nil while they have
// not. The server hands the password out once.
func (s *SignIn) Poll(ctx context.Context, rules Rules) (*Account, error) {
	n := newNextcloud(s.URL, rules)
	code, data, err := n.do(ctx, http.MethodPost, "/index.php/login/v2/poll", url.Values{"token": {s.token}}, "", "")
	if err != nil {
		return nil, err
	}
	switch code {
	case http.StatusOK:
	case http.StatusNotFound:
		return nil, nil
	default:
		return nil, &Refusal{Code: CodeUnreachable, Err: fmt.Errorf("poll answered %d", code)}
	}
	var ans struct {
		LoginName   string `json:"loginName"`
		AppPassword string `json:"appPassword"`
	}
	if json.Unmarshal(data, &ans) != nil || ans.LoginName == "" || ans.AppPassword == "" {
		return nil, &Refusal{Code: CodeNotNextcloud, Err: errors.New("poll answered no password")}
	}
	acct, err := SignInWithPassword(ctx, s.URL, ans.LoginName, ans.AppPassword, rules)
	if err != nil {
		return nil, err
	}
	acct.Minted = true
	return acct, nil
}

// SignInWithPassword checks a login and app password at a normalized address
// and finds the account they belong to.
func SignInWithPassword(ctx context.Context, base, login, password string, rules Rules) (*Account, error) {
	n := newNextcloud(base, rules)
	code, data, err := n.do(ctx, http.MethodGet, "/ocs/v2.php/cloud/user?format=json", nil, login, password)
	if err != nil {
		return nil, err
	}
	switch code {
	case http.StatusOK:
	case http.StatusUnauthorized, http.StatusForbidden:
		return nil, &Refusal{Code: CodeLoginRefused}
	default:
		return nil, &Refusal{Code: CodeNotNextcloud, Err: fmt.Errorf("account answered %d", code)}
	}
	// ⚠ The account's files are under its user id, which is not what a
	// person signs in with where that is an e-mail address.
	var ans struct {
		OCS struct {
			Data struct {
				ID string `json:"id"`
			} `json:"data"`
		} `json:"ocs"`
	}
	id := ""
	if json.Unmarshal(bytes.TrimSpace(data), &ans) == nil {
		id = ans.OCS.Data.ID
	}
	if id == "" || strings.ContainsAny(id, "/\\") || id == "." || id == ".." {
		return nil, &Refusal{Code: CodeNotNextcloud, Err: errors.New("the server did not say whose account it is")}
	}
	return &Account{URL: base, Login: login, Account: id, Secret: password}, nil
}

// Revoke takes back an app password the sign-in flow made for filex, with
// the password itself (Nextcloud lets it delete only itself). Best effort: a
// server that is gone keeps an entry the person can remove there.
func Revoke(ctx context.Context, src *model.ImportSource, secret string, rules Rules) error {
	if src.Provider != model.ProviderNextcloud || !src.Minted || secret == "" {
		return nil
	}
	code, _, err := newNextcloud(src.URL, rules).do(ctx, http.MethodDelete, "/ocs/v2.php/core/apppassword", nil, src.Login, secret)
	if err == nil && code/100 != 2 {
		err = fmt.Errorf("answered %d", code)
	}
	return err
}

func openNextcloud(ctx context.Context, src *model.ImportSource, secret string, rules Rules) (Source, error) {
	// The address was checked when it was typed; the setting may have
	// changed since.
	base, err := NormalizeAddress(src.URL, rules)
	if err != nil {
		return nil, err
	}
	d, err := webdav.NewGuarded(ctx, map[string]any{
		"url":      base,
		"root":     "/remote.php/dav/files/" + src.Account,
		"user":     src.Login,
		"password": secret,
	}, rules.policy())
	if err != nil {
		return nil, &Refusal{Code: CodeBadAddress, Err: err}
	}
	return d, nil
}

// Host is the server's name, for a sentence.
func Host(address string) apierr.Params {
	u, err := url.Parse(address)
	if err != nil {
		return nil
	}
	return apierr.Params{"host": u.Host}
}
