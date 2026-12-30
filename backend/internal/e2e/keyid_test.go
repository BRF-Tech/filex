package e2e

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type oneFile struct {
	content string
	err     error
	asked   string
}

func (f *oneFile) Read(_ context.Context, p string) (io.ReadCloser, error) {
	f.asked = p
	return io.NopCloser(strings.NewReader(f.content)), f.err
}

func TestKeyID(t *testing.T) {
	keyFile := func(verify string, id *KeyID) string {
		b, err := json.Marshal(map[string]any{"v": 2, "salt": "s", "verify": verify, "key_id": id})
		require.NoError(t, err)
		return string(b)
	}
	id := NewKeyID("wRwPEc4SqpU", "verify")
	assert.Equal(t, "oS3Tp_0yA6Q", id.Of, "as the browser writes it (web/tests/lib/e2ecrypto.test.ts)")
	assert.Equal(t, "wRwPEc4SqpU", KeyIDOf([]byte(keyFile("verify", id))))
	assert.Empty(t, KeyIDOf([]byte(keyFile("another password's", id))), "carried along by a program that does not know ids")
	assert.Empty(t, KeyIDOf([]byte(keyFile("verify", nil))))
	assert.Empty(t, KeyIDOf([]byte("not a key file")))

	ctx := context.Background()
	there := &oneFile{content: keyFile("verify", id)}
	require.NoError(t, SameKey(ctx, there, "a/b", "wRwPEc4SqpU"))
	assert.Equal(t, "a/b/.filex-e2e.json", there.asked)
	require.ErrorIs(t, SameKey(ctx, there, "a/b", "another"), ErrOtherKey)
	require.NoError(t, SameKey(ctx, &oneFile{content: keyFile("verify", nil)}, "", "another"), "it does not say")
	require.ErrorIs(t, SameKey(ctx, &oneFile{err: errors.New("slow")}, "", "another"), ErrUnknown)

	// It moves with the password, and is not something else that changed.
	before, after := keyFile("verify", id), keyFile("v2", NewKeyID(id.ID, "v2"))
	assert.Equal(t, []string{"password"}, DiffKeyFiles([]byte(before), []byte(after)).Changes)
}
