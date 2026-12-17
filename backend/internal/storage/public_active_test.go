package storage

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Only the JSON value true turns a public storage's pages on (task #506):
// anything doubtful stays inert.
func TestPublicActiveContentIn_OnlyTrueIsOn(t *testing.T) {
	for raw, want := range map[string]bool{
		``:                                 false,
		`null`:                             false,
		`not json`:                         false,
		`{}`:                               false,
		`{"public_active_content":false}`:  false,
		`{"public_active_content":"true"}`: false,
		`{"public_active_content":1}`:      false,
		`{"public_active_content":null}`:   false,
		`{"public_active_content":true}`:   true,
		`{"path":"/x","public_active_content": true}`: true,
	} {
		assert.Equal(t, want, PublicActiveContentIn([]byte(raw)), "%s", raw)
	}
}

// A value that is not true or false is refused before it is stored: "yes"
// would read as off while the person who typed it believes it is on.
func TestValidatePublicActiveContent(t *testing.T) {
	assert.NoError(t, ValidatePublicActiveContent(map[string]any{}))
	assert.NoError(t, ValidatePublicActiveContent(map[string]any{PublicActiveContentKey: true}))
	assert.NoError(t, ValidatePublicActiveContent(map[string]any{PublicActiveContentKey: false}))
	assert.NoError(t, ValidatePublicActiveContent(map[string]any{PublicActiveContentKey: nil}))
	for _, bad := range []any{"yes", "true", 1.0, []any{true}} {
		assert.Error(t, ValidatePublicActiveContent(map[string]any{PublicActiveContentKey: bad}), "%v", bad)
	}
}

// A config without the switch comes back byte for byte: a storage nobody
// turned it on for is saved exactly as before.
func TestWithoutPublicActiveContent(t *testing.T) {
	plain := json.RawMessage(`{"path": "/srv/x", "scan_exclude": ["*.tmp"]}`)
	got, had := WithoutPublicActiveContent(plain)
	assert.False(t, had)
	assert.Equal(t, string(plain), string(got), "untouched, byte for byte")

	got, had = WithoutPublicActiveContent(json.RawMessage(`{"path":"/srv/x","public_active_content":true,"scan_exclude":["*.tmp"]}`))
	require.True(t, had)
	var cfg map[string]any
	require.NoError(t, json.Unmarshal(got, &cfg))
	assert.Equal(t, map[string]any{"path": "/srv/x", "scan_exclude": []any{"*.tmp"}}, cfg)

	broken := json.RawMessage(`{"path":`)
	got, had = WithoutPublicActiveContent(broken)
	assert.False(t, had)
	assert.Equal(t, string(broken), string(got))
}
