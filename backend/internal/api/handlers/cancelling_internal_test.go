package handlers

import (
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/brf-tech/filex/backend/internal/ops"
)

// A run that another server is asked to cancel goes on until that server has
// read it: the status endpoints say so, and the page keeps asking.
func TestStatus_ARunBeingCancelledIsRunning(t *testing.T) {
	empty := emptyStatusOf(&ops.Op{Kind: ops.OpTrashEmpty, Status: ops.StatusCancelling}, "en")
	assert.True(t, empty.Running)
	assert.False(t, empty.Cancelled)
	repair := (&ThumbRepair{}).statusOf(httptest.NewRequest("GET", "/", nil), &ops.Op{Kind: ops.OpThumbRepair, Status: ops.StatusCancelling})
	assert.True(t, repair.Running)
	assert.False(t, repair.Cancelled)
}
