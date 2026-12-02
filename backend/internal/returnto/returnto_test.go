package returnto

import (
	"strings"
	"testing"
)

func TestParseOrigin(t *testing.T) {
	good := map[string]string{
		"https://portal.example.com":        "https://portal.example.com",
		"https://Portal.Example.COM/":       "https://portal.example.com",
		"https://portal.example.com:443":    "https://portal.example.com",
		"https://portal.example.com:8443":   "https://portal.example.com:8443",
		"http://127.0.0.1:8080":             "http://127.0.0.1:8080",
		"http://localhost":                  "http://localhost",
		"http://localhost:80":               "http://localhost",
		"http://[::1]:9000":                 "http://[::1]:9000",
		"https://[2001:db8::1]":             "https://[2001:db8::1]",
		"  https://files.example.com  ":     "https://files.example.com",
		"https://192.0.2.10:7443":           "https://192.0.2.10:7443",
		"https://xn--bcher-kva.example.com": "https://xn--bcher-kva.example.com",
	}
	for in, want := range good {
		got, err := ParseOrigin(in)
		if err != nil || got != want {
			t.Errorf("ParseOrigin(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	bad := []string{
		"", "*", "https://*.example.com", "portal.example.com", "//portal.example.com",
		"http://portal.example.com",       // plain http off this machine
		"https://portal.example.com/path", // an origin has no path
		"https://portal.example.com?x=1",  // nor a query
		"https://portal.example.com#x",    // nor a fragment
		"https://user@portal.example.com", // nor user info
		"https://portal.example.com:0",    // nor a port out of range
		"https://portal.example.com:65536",
		"https://portal.example.com:08443",
		"ftp://portal.example.com",
		"HTTPS://portal.example.com",
		"https://portal..example.com",
		"https://-portal.example.com",
		"https://portal_example.com",
		"https://bücher.example.com",
		"https://portal.example.com%2f.evil.net",
		"https://portal.example.com\\evil.net",
		"https://[::ffff:1.2.3.4]",
	}
	for _, in := range bad {
		if got, err := ParseOrigin(in); err == nil {
			t.Errorf("ParseOrigin(%q) = %q; want a refusal", in, got)
		}
	}
}

func TestParseListDedupesAndNamesTheBadEntry(t *testing.T) {
	got, err := ParseList(Split("https://a.example.com, https://A.example.com/\nhttp://127.0.0.1:5173 ; https://b.example.com"))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"https://a.example.com", "http://127.0.0.1:5173", "https://b.example.com"}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("ParseList = %v, want %v", got, want)
	}
	_, err = ParseList([]string{"https://a.example.com", "https://a.example.com/x"})
	var ee *EntryError
	if err == nil || !asEntry(err, &ee) || ee.Entry != "https://a.example.com/x" {
		t.Fatalf("a bad entry is named: %v", err)
	}
}

func asEntry(err error, out **EntryError) bool {
	e, ok := err.(*EntryError)
	if ok {
		*out = e
	}
	return ok
}

func TestTargetMatchesTheParsedOriginOnly(t *testing.T) {
	o := NewOrigins([]string{"https://portal.example.com", "http://127.0.0.1:8080"})
	ok := []string{
		"https://portal.example.com/go/bulwark/continue?c=abc%2Fdef",
		"https://portal.example.com",
		"https://portal.example.com:443/x",
		"https://PORTAL.example.com/x",
		"http://127.0.0.1:8080/landing?a=1&b=2",
	}
	for _, raw := range ok {
		a, err := o.Target(raw)
		if err != nil {
			t.Errorf("Target(%q): %v", raw, err)
			continue
		}
		if a.Raw != raw {
			t.Errorf("Target(%q) changed the address to %q", raw, a.Raw)
		}
	}
	refused := map[string]string{
		"https://portal.example.com.evil.net/":            ReasonNotListed,
		"https://evil.net/https://portal.example.com":     ReasonNotListed,
		"https://portal.example.com:8443/":                ReasonNotListed,
		"http://portal.example.com/":                      ReasonScheme,
		"http://127.0.0.1:8081/":                          ReasonNotListed,
		"https://evil.net@portal.example.com/":            ReasonAuthority,
		"https://portal.example.com@evil.net/":            ReasonAuthority,
		"https://portal.example.com%2f@evil.net/":         ReasonAuthority,
		"https://portal.example.com%2e.evil.net/":         ReasonAuthority,
		"https://portal.example.com/#frag":                ReasonFragment,
		"https://portal.example.com\\@evil.net/":          ReasonBackslash,
		"https:\\\\portal.example.com/":                   ReasonBackslash,
		"//portal.example.com/":                           ReasonScheme,
		"/admin/":                                         ReasonScheme,
		"https:/portal.example.com/":                      ReasonScheme,
		"https:portal.example.com":                        ReasonScheme,
		"javascript:alert(1)//https://portal.example.com": ReasonScheme,
		"HTTPS://portal.example.com/":                     ReasonScheme,
		"https://portal.example.com/a b":                  ReasonCharacter,
		"https://portal.example.com/\t":                   ReasonCharacter,
		"https://portal.example.com/\x00":                 ReasonCharacter,
		"https://portal.example.com/ü":                    ReasonCharacter,
		"https://portal.example.com。evil.net/":            ReasonCharacter,
		"":                                                ReasonEmpty,
		"https://" + strings.Repeat("a", MaxTarget):       ReasonTooLong,
		"https:///portal.example.com":                     ReasonAuthority,
		"https://:443/":                                   ReasonHost,
		"https://portal.example.com:abc/":                 ReasonMalformed,
	}
	for raw, want := range refused {
		_, err := o.Target(raw)
		if got := ReasonOf(err); got != want {
			t.Errorf("Target(%q) reason = %q, want %q (err %v)", raw, got, want, err)
		}
	}
}

func TestTargetWithAnEmptyListAcceptsNothing(t *testing.T) {
	o := NewOrigins(nil)
	if _, err := o.Target("https://portal.example.com/"); ReasonOf(err) != ReasonNoList {
		t.Fatalf("empty list: %v", err)
	}
	var nilOrigins *Origins
	if _, err := nilOrigins.Target("https://portal.example.com/"); ReasonOf(err) != ReasonNoList {
		t.Fatalf("nil holder: %v", err)
	}
}

// An app connection's redirect_uri goes through the same check as return_to
// (0.63, task #370: secure by default). Without a list nothing is accepted -
// the shape is still judged first, so a bad address says why - and with one,
// only its origins, http only for this machine.
func TestAnAppsReturnAddressNeedsTheList(t *testing.T) {
	none := NewOrigins(nil)
	if _, err := none.Target("https://mail.example.com/tr/plugins/oauth/callback"); ReasonOf(err) != ReasonNoList {
		t.Fatalf("no list: %v", err)
	}
	if _, err := none.Target("http://mail.example.com/cb"); ReasonOf(err) != ReasonScheme {
		t.Fatalf("plain http, no list: %v", err)
	}
	if _, err := none.Target("https://mail.example.com/cb#x"); ReasonOf(err) != ReasonFragment {
		t.Fatalf("fragment, no list: %v", err)
	}
	listed := NewOrigins([]string{"https://mail.example.com", "http://127.0.0.1:43123"})
	if a, err := listed.Target("https://mail.example.com/tr/plugins/oauth/callback"); err != nil || a.Host != "mail.example.com" {
		t.Fatalf("listed: %+v %v", a, err)
	}
	if _, err := listed.Target("http://127.0.0.1:43123/cb"); err != nil {
		t.Fatalf("listed loopback http: %v", err)
	}
	if _, err := listed.Target("http://127.0.0.1:43124/cb"); ReasonOf(err) != ReasonNotListed {
		t.Fatalf("another port: %v", err)
	}
	if _, err := listed.Target("https://mail.example.com.evil.net/cb"); ReasonOf(err) != ReasonNotListed {
		t.Fatalf("not listed: %v", err)
	}
}

func TestSetReplacesTheListAndDropsBadEntries(t *testing.T) {
	o := NewOrigins([]string{"https://a.example.com"})
	o.Set([]string{"https://b.example.com/", "not an origin", "https://b.example.com"})
	if got := o.List(); len(got) != 1 || got[0] != "https://b.example.com" {
		t.Fatalf("List = %v", got)
	}
	if o.Has("https://a.example.com") {
		t.Fatal("the old list is gone")
	}
}

func TestFailedKeepsTheAddressBytes(t *testing.T) {
	cases := map[string]string{
		"https://p.example.com/go":         "https://p.example.com/go?filex_sso=failed",
		"https://p.example.com/go?c=a%2Fb": "https://p.example.com/go?c=a%2Fb&filex_sso=failed",
		"https://p.example.com/go?":        "https://p.example.com/go?filex_sso=failed",
		"https://p.example.com/go?c=1&":    "https://p.example.com/go?c=1&filex_sso=failed",
	}
	for in, want := range cases {
		if got := Failed(in); got != want {
			t.Errorf("Failed(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestLoopback(t *testing.T) {
	for _, h := range []string{"localhost", "LOCALHOST", "127.0.0.1", "127.1.2.3", "::1", "[::1]"} {
		if !Loopback(h) {
			t.Errorf("Loopback(%q) = false", h)
		}
	}
	for _, h := range []string{"localhost.example.com", "10.0.0.1", "example.com", ""} {
		if Loopback(h) {
			t.Errorf("Loopback(%q) = true", h)
		}
	}
}
