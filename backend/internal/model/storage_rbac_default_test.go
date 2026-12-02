package model

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// Task #381: a new storage nobody chose for is born with per-item access
// control on; a choice said in so many words is kept, false included.
//
// Break: return false for nil - every create path makes the storage open to
// every signed-in account again.
func TestRBACEnabledFor_OnUnlessSaidOtherwise(t *testing.T) {
	on, off := true, false
	assert.True(t, DefaultRBACEnabled)
	assert.True(t, RBACEnabledFor(nil), "not said: on")
	assert.True(t, RBACEnabledFor(&on))
	assert.False(t, RBACEnabledFor(&off), "an explicit false stays off")
}
