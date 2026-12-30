package e2e_test

import (
	"bytes"
	"crypto/rand"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/e2e"
	"github.com/brf-tech/filex/backend/internal/e2edecrypt"
	"github.com/brf-tech/filex/backend/internal/testutil/sealedtest"
)

func check(s string) error { return e2e.CheckSealed(strings.NewReader(s)) }

// Everything filex encrypts passes: what it writes now, and every file a
// version of it left in the test folders.
func TestCheckSealed_WhatFilexWrites(t *testing.T) {
	fmk := make([]byte, 32)
	for n := range 700 {
		b, err := e2edecrypt.EncryptContent(fmk, bytes.Repeat([]byte("a"), n), rand.Reader)
		require.NoError(t, err)
		require.NoError(t, check(string(b)), "%d bytes", n)
	}
	for _, n := range []int64{0, 1, 1 << 10, 1<<10 + 1, 5 << 10, 5<<10 + 17} {
		h, dek, prefix, err := e2edecrypt.StreamFileHeader(fmk, 10, rand.Reader)
		require.NoError(t, err)
		out := bytes.NewBuffer(h)
		_, err = e2edecrypt.EncryptStream(out, bytes.NewReader(make([]byte, n)), dek, prefix, 10, n)
		require.NoError(t, err)
		require.NoError(t, check(out.String()), "a stream of %d", n)
	}
	seen := 0
	for _, dir := range []string{"folders", "folders-go", "vault", "vault-go", "vault-web"} {
		err := filepath.WalkDir(filepath.Join("..", "e2edecrypt", "testdata", dir), func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			b, err := os.ReadFile(p)
			if err == nil && e2e.HasEncryptedPrefix(b) {
				seen++
				assert.NoError(t, check(string(b)), p)
			}
			return err
		})
		require.NoError(t, err)
	}
	assert.Greater(t, seen, 20)
}

// Ciphertext never looks readable: 64 MiB of it, looked at from many places.
func TestCheckSealed_CiphertextIsNotTakenForText(t *testing.T) {
	head := sealedtest.File("one", 0)[:97]
	for i := range 64 {
		body := make([]byte, 1<<20+i*13)
		_, _ = rand.Read(body)
		require.NoError(t, check(head+string(body)), "%d", i)
	}
}

func TestCheckSealed_WhatAProgramChanged(t *testing.T) {
	for _, n := range []int{0, 40, 5000, 300_000} {
		f := sealedtest.File("one", n)
		require.NoError(t, check(f))
		_, changed := sealedtest.Changed(f)
		for what, got := range changed {
			assert.ErrorIs(t, check(got), e2e.ErrNotSealed, "%d bytes, %s", n, what)
		}
	}
	for what, got := range map[string]string{
		"nothing": "", "the name of it": "filexe2e", "text": "filexe2e\x01ciphertext",
		"a stream cut in a tag":   sealedtest.Stream("s", 1<<20+40)[:97+1<<20+16+9],
		"a .fxe and one byte":     sealedtest.Fxe("f", 30) + "x",
		"a .fxe short of one":     sealedtest.Fxe("f", 30)[:200],
		"an index and a few more": sealedtest.VaultIndex(3) + "abc",
	} {
		assert.ErrorIs(t, check(got), e2e.ErrNotSealed, what)
	}
	assert.NoError(t, check(sealedtest.Stream("s", 1<<20+40)))
	assert.NoError(t, check(sealedtest.Fxe("f", 3<<20)))
	assert.NoError(t, check(sealedtest.VaultIndex(3)))
}

// The parts of a file, looked at as they come: at any cut they pass, and a
// readable one does not.
func TestCheckSealedPart(t *testing.T) {
	for kind, f := range map[string]string{"file": sealedtest.File("one", 5000), "fxe": sealedtest.Fxe("two", 5000)} {
		for at := 8; at < len(f); at += 37 {
			r := strings.NewReader(f[:at])
			require.NoError(t, e2e.CheckSealedPart(r, int64(at), 0, int64(at)), "%s up to %d", kind, at)
		}
		g := f + sealedtest.Text
		err := e2e.CheckSealedPart(strings.NewReader(g), int64(len(g)), int64(len(f)), int64(len(g)))
		assert.ErrorIs(t, err, e2e.ErrNotSealed, kind)
	}
}

func ExampleSealHead() {
	one := sealedtest.File("one", 40)
	a, _ := e2e.SealHead(strings.NewReader(one))
	b, _ := e2e.SealHead(strings.NewReader(one + "more"))
	fmt.Println(len(a), bytes.Equal(a, b))
	// Output: 97 true
}
