package pam

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/auth"
)

var _ auth.FirstLoginReporter = (*Driver)(nil)

// Task #381: the rule the "open to every new account" warning reads is the one
// the driver runs - an operating-system provider's auto_create is off unless
// the operator says otherwise, so it does not open a storage to anybody.
//
// Break: report auth.FirstLoginPolicyFrom(cfg) from FirstLoginRule - an
// unconfigured PAM provider is reported open although it admits nobody new.
func TestFirstLoginRule_ClosedUnlessTheOperatorOpensIt(t *testing.T) {
	d := New(nil)
	require.NoError(t, d.load(map[string]any{}))
	assert.False(t, d.FirstLoginRule().AutoCreate)
	assert.False(t, d.FirstLoginRule().OpensToAnyone())

	require.NoError(t, d.load(map[string]any{"auto_create": true}))
	assert.True(t, d.FirstLoginRule().OpensToAnyone())

	require.NoError(t, d.load(map[string]any{"auto_create": true, "allowed_groups": "staff"}))
	assert.False(t, d.FirstLoginRule().OpensToAnyone())
}
