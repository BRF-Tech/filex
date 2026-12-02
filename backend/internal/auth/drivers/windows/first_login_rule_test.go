package windows

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/auth"
)

var _ auth.FirstLoginReporter = (*Driver)(nil)

// Task #381: see the PAM twin. The Windows provider's auto_create is off unless
// the operator says otherwise, and the warning reads exactly that.
//
// Break: report auth.FirstLoginPolicyFrom(cfg) from FirstLoginRule.
func TestFirstLoginRule_ClosedUnlessTheOperatorOpensIt(t *testing.T) {
	d := New(nil)
	require.NoError(t, d.load(map[string]any{}))
	assert.False(t, d.FirstLoginRule().OpensToAnyone())

	require.NoError(t, d.load(map[string]any{"auto_create": true}))
	assert.True(t, d.FirstLoginRule().OpensToAnyone())

	require.NoError(t, d.load(map[string]any{"auto_create": true, "allowed_groups": "Editors"}))
	assert.False(t, d.FirstLoginRule().OpensToAnyone())
}
