package cliclient

import (
	"context"
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestWithProgress(t *testing.T) {
	c := New(Conn{})
	var at []int64
	ctx := WithProgress(context.Background(), func(n int64) { at = append(at, n) })
	b, err := io.ReadAll(io.LimitReader(c.sending(ctx, strings.NewReader("12345"), 10), 100))
	require.NoError(t, err)
	require.Equal(t, "12345", string(b))
	require.Equal(t, []int64{10, 15}, at)

	r := strings.NewReader("x")
	require.Same(t, r, c.sending(context.Background(), r, 0), "nobody asks, and nothing is in between")
}
