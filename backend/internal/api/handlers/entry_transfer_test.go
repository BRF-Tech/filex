package handlers

import (
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/apierr"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/storage"
)

// A file whose bytes never reached the storage lists and opens like any other,
// so the listing has to say it.
//
// Break: drop the transferFields call from projectFileNodes (manager.go).
func TestProjectFileNodes_SaysWhatIsNotOnTheStorage(t *testing.T) {
	files := projectFileNodes("depo", []*model.Node{
		{ID: 1, Name: "failed.txt", Path: "/failed.txt", Type: model.NodeTypeFile, TransferState: model.TransferStateFailed},
		{ID: 2, Name: "staged.txt", Path: "/staged.txt", Type: model.NodeTypeFile, TransferState: model.TransferStateStaged},
		{ID: 3, Name: "stored.txt", Path: "/stored.txt", Type: model.NodeTypeFile, TransferState: model.TransferStateStored},
		{ID: 4, Name: "old.txt", Path: "/old.txt", Type: model.NodeTypeFile},
		{ID: 5, Name: "folder", Path: "/folder", Type: model.NodeTypeDirectory, TransferState: model.TransferStateStored},
	}, false, nil, nil, 0)
	require.Len(t, files, 5)

	said := map[string]any{}
	for _, e := range files {
		if v, ok := e["transfer_state"]; ok {
			said[e["basename"].(string)] = v
		}
	}
	assert.Equal(t, map[string]any{"failed.txt": "failed", "staged.txt": "staged"}, said)
}

// A name the storage refuses is the person's to change, and they are told so
// rather than that the file "could not be saved" with an id to report.
//
// Break: drop the IsNameTooLong case from stagedFailure (upload_staged.go).
func TestStagedFailure_ANameTheStorageRefuses(t *testing.T) {
	cause := fmt.Errorf("%w: %w", storage.ErrNameTooLong, errors.New("api error KeyTooLongError: key bucket/secret"))
	err := stagedFailure(cause, "0123456789abcdef")

	code, params := apierr.CodeOf(err)
	assert.Equal(t, "name_too_long", code)
	assert.Empty(t, params)
	assert.NotContains(t, err.Error(), "secret", "the store's words name its place: they are for the log")
	assert.True(t, storage.IsNameTooLong(err), "the cause stays in the chain")
}
