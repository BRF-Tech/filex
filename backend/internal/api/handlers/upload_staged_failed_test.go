package handlers_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/api"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/storage"
)

func newRefusingFixture(t *testing.T, drv storage.Driver) *stagedFixture {
	t.Helper()
	return newStagedFixtureWith(t, func(d *api.Deps) {
		d.StorageResolver = func(int64) (storage.Driver, error) { return drv, nil }
	})
}

func (d *writerDriver) refuse(on bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.failWrite = on
}

// A small upload over a file whose transfer failed is the file from then on.
//
// Break: make db.RecordWrite return after UpdateNodeMeta: the row still says
// "failed" and the download answers the bytes of the upload that failed.
func TestStagedUpload_ADirectSaveReplacesAFailedOne(t *testing.T) {
	drv := &writerDriver{failWrite: true}
	f := newRefusingFixture(t, drv)

	_, nodeID, opID := f.stageAndCommitOnce(t, "plan.bin", randomBytes(10_000))
	require.Equal(t, "failed", f.waitForOp(t, opID))
	require.Equal(t, model.TransferStateFailed, f.nodeState(t, nodeID))

	drv.refuse(false)
	status, raw := uploadMultipart(t, f.client, f.srv.URL+"/api/files/manager?action=upload", "main://", "plan.bin", "the good one")
	require.Equal(t, http.StatusOK, status, "%s", raw)

	assert.Equal(t, model.TransferStateStored, f.nodeState(t, nodeID))
	code, got := f.download(t, "plan.bin")
	require.Equal(t, http.StatusOK, code, "%s", got)
	assert.Equal(t, "the good one", string(got))
}

// A file saved directly while an upload of it waited is on the storage, so the
// failure of that upload does not mark it.
//
// Break: drop the savedDirectly step from markFailed (upload_staged_failed.go).
func TestStagedUpload_AFailureDoesNotMarkWhatWasSavedMeanwhile(t *testing.T) {
	hold := make(chan struct{})
	drv := &writerDriver{failWrite: true, hold: hold}
	f := newRefusingFixture(t, drv)

	_, nodeID, opID := f.stageAndCommitOnce(t, "plan.bin", randomBytes(10_000))
	require.Equal(t, model.TransferStateStaged, f.nodeState(t, nodeID))

	// What a direct save leaves behind: its bytes, and a row that describes them.
	saved := []byte("saved meanwhile")
	drv.mu.Lock()
	drv.object = saved
	drv.mu.Unlock()
	n, err := f.store.GetNode(context.Background(), nodeID)
	require.NoError(t, err)
	require.NoError(t, f.store.UpdateNodeMeta(context.Background(), nodeID, int64(len(saved)), n.Mime, "", n.CreatedAt))

	close(hold)
	require.Equal(t, "failed", f.waitForOp(t, opID))
	assert.Equal(t, model.TransferStateStored, f.nodeState(t, nodeID))
}

// Two uploads of one file wait, and the storage refuses both: the second to
// fail marks the file, though the first one's session was the last touched.
//
// Break: let markFailed ask for the newest session instead of one on its way.
func TestStagedUpload_TwoFailuresOfOneFileMarkIt(t *testing.T) {
	hold := make(chan struct{})
	drv := &writerDriver{failWrite: true, hold: hold}
	f := newRefusingFixture(t, drv)

	_, nodeID, first := f.stageAndCommitOnce(t, "plan.bin", randomBytes(10_000))
	_, again, second := f.stageAndCommitOnce(t, "plan.bin", randomBytes(9_000))
	require.Equal(t, nodeID, again)

	close(hold)
	require.Equal(t, "failed", f.waitForOp(t, first))
	require.Equal(t, "failed", f.waitForOp(t, second))
	assert.Equal(t, model.TransferStateFailed, f.nodeState(t, nodeID))
}

// turnDriver answers each write when the test says how it ends.
type turnDriver struct {
	writerDriver
	entered chan struct{}
	turn    chan error
}

func (d *turnDriver) Write(ctx context.Context, p string, r io.Reader, size int64) error {
	d.entered <- struct{}{}
	if err := <-d.turn; err != nil {
		return err
	}
	return d.writerDriver.Write(ctx, p, r, size)
}

// While another upload of the file is on its way, a failure does not mark it:
// that one says how it ended.
//
// Break: drop the OtherUploadCommitting step from markFailed.
func TestStagedUpload_AFailureLeavesTheMarkToTheUploadOnItsWay(t *testing.T) {
	drv := &turnDriver{entered: make(chan struct{}, 2), turn: make(chan error)}
	f := newRefusingFixture(t, drv)

	_, nodeID, first := f.stageAndCommitOnce(t, "plan.bin", randomBytes(10_000))
	<-drv.entered
	_, _, second := f.stageAndCommitOnce(t, "plan.bin", randomBytes(9_000))

	drv.turn <- errors.New("disk on fire")
	require.Equal(t, "failed", f.waitForOp(t, first))
	assert.Equal(t, model.TransferStateStaged, f.nodeState(t, nodeID))

	drv.turn <- nil
	require.Equal(t, "ok", f.waitForOp(t, second))
	assert.Equal(t, model.TransferStateStored, f.nodeState(t, nodeID))
}

// The upload before this one was marked stored after this one had published
// its size and ETag, so the row vouches for bytes that never arrive.
//
// Break: drop the vouchedByMistake step from markFailed.
func TestStagedUpload_AFailureTakesBackAStoredThatWasNotItsOwn(t *testing.T) {
	hold := make(chan struct{})
	f := newRefusingFixture(t, &writerDriver{failWrite: true, hold: hold})

	_, nodeID, opID := f.stageAndCommitOnce(t, "plan.bin", randomBytes(10_000))
	require.NoError(t, f.store.SetNodeTransferState(context.Background(), nodeID, model.TransferStateStored))

	close(hold)
	require.Equal(t, "failed", f.waitForOp(t, opID))
	assert.Equal(t, model.TransferStateFailed, f.nodeState(t, nodeID))
}
