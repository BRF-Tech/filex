package tenantdomain_test

// How an allowed email domain is spelled and matched (GitHub #193,
// docs/TENANT-ADMIN.md "Allowed email domains").

import (
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/tenantdomain"
)

func TestNormalizeEmailDomain(t *testing.T) {
	for in, want := range map[string]string{
		"acme.com":              "acme.com",
		"  @ACME.com\n":         "acme.com",
		"acme.com.":             "acme.com",
		"@acme.co.kr.":          "acme.co.kr",
		"mail.acme.com":         "mail.acme.com",
		"bücher.example":        "xn--bcher-kva.example",
		"BÜCHER.Example":        "xn--bcher-kva.example",
		"XN--BCHER-KVA.example": "xn--bcher-kva.example",
		// Typed on a Turkish keyboard with caps lock on.
		"İSTANBUL.COM": "istanbul.com",
		"ISTANBUL.COM": "istanbul.com",
	} {
		got, err := tenantdomain.NormalizeEmailDomain(in)
		require.NoError(t, err, in)
		assert.Equal(t, want, got, in)
	}
	korean, err := tenantdomain.NormalizeEmailDomain("회사.한국")
	require.NoError(t, err)
	assert.Regexp(t, `^xn--[a-z0-9]+\.xn--[a-z0-9]+$`, korean)
	assert.Equal(t, []string{"회사.한국"}, tenantdomain.ReadableDomains([]string{korean}))

	for _, bad := range []string{
		"", " ", "@", ".", "acme", "@acme", "*.acme.com", ".acme.com", "@.acme.com", "acme.com..", "acme..com",
		"bob@acme.com", "@@acme.com", "acme com", "acme.com, globex.com", "acme.com;globex.com", "http://acme.com", "acme.com/",
		"acme.com:25", "10.0.0.1", "[10.0.0.1]", "-acme.com", "acme-.com", "ac_me.com",
	} {
		_, err := tenantdomain.NormalizeEmailDomain(bad)
		require.Error(t, err, "%q", bad)
		assert.True(t, errors.Is(err, tenantdomain.ErrInvalid), "%q", bad)
		var ee *tenantdomain.EmailDomainError
		require.True(t, errors.As(err, &ee), "%q", bad)
	}
}

func TestEmailDomains(t *testing.T) {
	got, err := tenantdomain.EmailDomains([]string{"Acme.com", "acme.co.uk", "@acme.com", "acme.com."})
	require.NoError(t, err)
	assert.Equal(t, []string{"acme.com", "acme.co.uk"}, got, "one entry each, in the order given")

	got, err = tenantdomain.EmailDomains(nil)
	require.NoError(t, err)
	assert.Equal(t, []string{}, got)

	_, err = tenantdomain.EmailDomains([]string{"acme.com", " nope "})
	var ee *tenantdomain.EmailDomainError
	require.True(t, errors.As(err, &ee))
	assert.Equal(t, "nope", ee.Value, "the one that is wrong, as it was written")

	var many []string
	for i := 0; i < tenantdomain.MaxEmailDomains; i++ {
		many = append(many, fmt.Sprintf("d%d.example", i))
	}
	_, err = tenantdomain.EmailDomains(append(many, "d0.example"))
	require.NoError(t, err, "a repeat does not count")
	_, err = tenantdomain.EmailDomains(append(many, "one-more.example"))
	assert.ErrorIs(t, err, tenantdomain.ErrTooManyEmailDomains)
}

func TestEmailAllowed(t *testing.T) {
	list, err := tenantdomain.EmailDomains([]string{"acme.com", "bücher.example"})
	require.NoError(t, err)
	for email, want := range map[string]bool{
		"bob@acme.com":                true,
		"BOB@ACME.COM":                true,
		"bob@bücher.example":          true,
		"bob@xn--bcher-kva.example":   true,
		"bob@mail.acme.com":           false,
		"bob@notacme.com":             false,
		"bob@acme.com.evil.example":   false,
		"bob@acme.co":                 false,
		"admin@local":                 false,
		"bob":                         false,
		"":                            false,
		"bob@":                        false,
		"\"a@acme.com\"@evil.example": false,
		"acme.com@evil.example":       false,
	} {
		assert.Equal(t, want, tenantdomain.EmailAllowed(list, email), email)
		assert.True(t, tenantdomain.EmailAllowed(nil, email), "no list accepts every address")
	}
}

func TestReadableDomains(t *testing.T) {
	assert.Equal(t, []string{"acme.com", "bücher.example"}, tenantdomain.ReadableDomains([]string{"acme.com", "xn--bcher-kva.example"}))
	assert.Equal(t, []string{}, tenantdomain.ReadableDomains(nil))
}
