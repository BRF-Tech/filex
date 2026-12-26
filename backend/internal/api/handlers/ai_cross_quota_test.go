package handlers_test

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/pathkey"
	"github.com/brf-tech/filex/backend/internal/quota"
)

// The agent's move between storages asks the ceiling the queue's move asks:
// somebody else's file becomes the mover's where it lands, their own adds
// nothing.
func TestAI_Move_AcrossStorages_AsksTheQuota(t *testing.T) {
	srv, client, tok, hotDir, coldDir, store := aiTwoStorageFixtureStore(t, false)
	ctx := context.Background()
	hot, err := store.GetStorageByName(ctx, "hot")
	require.NoError(t, err)
	users, err := store.ListUsers(ctx)
	require.NoError(t, err)
	require.Len(t, users, 1)
	mover := users[0].ID
	ada, err := store.CreateUser(ctx, "ada@example.test", "x", model.RoleUser, "en", "UTC")
	require.NoError(t, err)
	require.NoError(t, quota.New(store).SetQuota(ctx, mover, 100))

	put := func(name string, owner int64) {
		require.NoError(t, os.WriteFile(filepath.Join(hotDir, name), []byte(strings.Repeat("x", 500)), 0o644))
		_, err := store.CreateNode(ctx, &model.Node{
			StorageID: hot.ID, Name: name, Path: "/" + name, PathHash: pathkey.Hash(hot.ID, "/"+name),
			Type: model.NodeTypeFile, Size: 500, OwnerID: &owner,
		})
		require.NoError(t, err)
	}
	put("adas.bin", ada.ID)
	put("mine.bin", mover)

	move := func(name string) (int, map[string]any) {
		resp := aiReq(t, client, "POST", srv.URL+"/api/ai/move", tok, map[string]any{"src": "hot://" + name, "dst": "cold://" + name})
		return resp.StatusCode, readBody(t, resp)
	}
	code, body := move("adas.bin")
	assert.Equal(t, http.StatusRequestEntityTooLarge, code, "%v", body)
	assert.Equal(t, "QUOTA_EXCEEDED", body["code"], "%v", body)
	assert.NoFileExists(t, filepath.Join(coldDir, "adas.bin"))
	assert.FileExists(t, filepath.Join(hotDir, "adas.bin"))

	code, body = move("mine.bin")
	require.Equal(t, http.StatusOK, code, "a move of one's own file: %v", body)
	assert.FileExists(t, filepath.Join(coldDir, "mine.bin"))
	assert.NoFileExists(t, filepath.Join(hotDir, "mine.bin"))
}
