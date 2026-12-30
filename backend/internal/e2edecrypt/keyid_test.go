package e2edecrypt

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/e2e"
)

func TestKeyID_TheSameAsTheBrowsers(t *testing.T) {
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i)
	}
	id, err := KeyID(key)
	require.NoError(t, err)
	require.Equal(t, "wRwPEc4SqpU", id) // web/tests/lib/e2ecrypto.test.ts

	made, err := CreateFolder("a password of its own", CreateOptions{})
	require.NoError(t, err)
	mine, err := KeyID(made.Keys.FMK)
	require.NoError(t, err)
	require.Equal(t, mine, e2e.KeyIDOf(made.Marker))
}
