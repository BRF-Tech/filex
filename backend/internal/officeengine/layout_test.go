package officeengine

import (
	"context"
	"testing"
	"testing/fstest"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/tetratelabs/wazero"
)

// Where randomHost keeps what it read.
const (
	randomAt  = 64
	randomLen = 16
)

// randomHost is a layout host of a few instructions: it reads randomLen random
// bytes to randomAt, says it is ready and ends.
func randomHost() []byte {
	name := func(s string) []byte { return append([]byte{byte(len(s))}, s...) }
	join := func(parts ...[]byte) (b []byte) {
		for _, p := range parts {
			b = append(b, p...)
		}
		return b
	}
	// Every section here is shorter than 128 bytes: one byte says its length.
	section := func(id byte, parts ...[]byte) []byte {
		body := join(parts...)
		return append([]byte{id, byte(len(body))}, body...)
	}
	wasi := name("wasi_snapshot_preview1")
	hello := "{\"ready\":true}\n"
	return join(
		[]byte("\x00asm\x01\x00\x00\x00"),
		section(1, []byte{3, // types
			0x60, 2, 0x7f, 0x7f, 1, 0x7f, // random_get
			0x60, 4, 0x7f, 0x7f, 0x7f, 0x7f, 1, 0x7f, // fd_write
			0x60, 0, 0}), // _start
		section(2, []byte{2}, // imports
			wasi, name("random_get"), []byte{0, 0},
			wasi, name("fd_write"), []byte{0, 1}),
		section(3, []byte{1, 2}),    // one function, of type 2
		section(5, []byte{1, 0, 1}), // one memory of one page
		section(7, []byte{2}, // exports
			name("memory"), []byte{2, 0},
			name("_start"), []byte{0, 2}),
		section(10, []byte{1, 21, 0, // code: one body, no locals
			0x41, 0xc0, 0, 0x41, randomLen, 0x10, 0, 0x1a, // random_get(randomAt, randomLen)
			0x41, 1, 0x41, 0, 0x41, 1, 0x41, 32, 0x10, 1, 0x1a, // fd_write(stdout, the vector at 0, 1, 32)
			0x0b}),
		section(11, []byte{1, 0, 0x41, 0, 0x0b, byte(8 + len(hello)), // data at 0
			8, 0, 0, 0, byte(len(hello)), 0, 0, 0}, []byte(hello)),
	)
}

func TestLayoutWorkersReadTheSystemsRandomSource(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cache := wazero.NewCompilationCache()
	defer cache.Close(ctx)
	l, err := newLayout(ctx, cache, randomHost(), 16, fstest.MapFS{}, t.TempDir(), "")
	require.NoError(t, err)
	defer l.close(ctx)

	read := func(kind string) string {
		w, err := l.workerFor(ctx, kind)
		require.NoError(t, err)
		select {
		case <-w.exited:
		case <-ctx.Done():
			t.Fatal("the worker did not end")
		}
		require.NoError(t, w.exitErr)
		b, ok := w.inst.Memory().Read(randomAt, randomLen)
		require.True(t, ok)
		return string(b)
	}
	first, second := read("word"), read("cell")
	require.NotEqual(t, make([]byte, randomLen), []byte(first))
	require.NotEqual(t, first, second, "two workers read the same random bytes")
}
