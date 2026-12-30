package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/cliclient"
	"github.com/brf-tech/filex/backend/internal/e2edecrypt"
	"github.com/brf-tech/filex/backend/internal/e2eview"
)

// keyFileOnly is a server that holds one encrypted folder's key file.
type keyFileOnly struct {
	e2eview.Server
	marker []byte
}

func (k keyFileOnly) List(context.Context, string) (*cliclient.ListResult, error) {
	return &cliclient.ListResult{E2ERoot: "docs://Kasa"}, nil
}

func (k keyFileOnly) Version(context.Context, string) (cliclient.FileVersion, error) {
	return cliclient.FileVersion{Size: int64(len(k.marker))}, nil
}

func (k keyFileOnly) ReadRangeOf(_ context.Context, _ string, off, n int64, _ cliclient.FileVersion) ([]byte, error) {
	return k.marker[off : off+n], nil
}

// What a drive leaves on this computer when it cannot upload it
// (e2eview.Sealed.Keep) is opened by the command its notice names: the folder
// whole, the file next to its key file, and the file alone with --marker. It
// comes back under its own name, and lies there under none.
func TestDecrypt_WhatADriveKept(t *testing.T) {
	const text = "yuklenemeyen icerik"
	for _, names := range []bool{false, true} {
		for _, name := range []string{"Bütçe 2027 İzmir.xlsx", strings.Repeat("uzun ad ", 25) + "son.txt"} {
			made, err := e2edecrypt.CreateFolder("a good password", e2edecrypt.CreateOptions{EncryptNames: names})
			require.NoError(t, err)
			v := e2eview.New(keyFileOnly{marker: made.Marker}, e2eview.Config{TempDir: t.TempDir()})
			root, err := v.Unlock(context.Background(), "docs://Kasa", e2eview.Secret{Password: "a good password"})
			require.NoError(t, err)
			s := v.Sealed(root + "/alt/" + name)
			require.Equal(t, names, s.HidesNames())
			dir := filepath.Join(t.TempDir(), "kept")
			require.NoError(t, os.Mkdir(dir, 0o700))
			require.NoError(t, s.Keep(dir, name, strings.NewReader(text), int64(len(text))))
			v.Close()

			file := ""
			list, err := os.ReadDir(dir)
			require.NoError(t, err)
			for _, e := range list {
				b, err := os.ReadFile(filepath.Join(dir, e.Name()))
				require.NoError(t, err)
				require.NotContains(t, string(b), text)
				if names {
					require.NotContains(t, e.Name()+string(b), "uzun")
					require.NotContains(t, e.Name()+string(b), "2027")
				}
				if e2edecrypt.HasMagic(b) {
					file = filepath.Join(dir, e.Name())
				}
			}
			require.NotEmpty(t, file)
			key := filepath.Join(t.TempDir(), "key.json")
			require.NoError(t, os.WriteFile(key, s.KeyFile(), 0o600))
			opens := func(secret string, args ...string) {
				t.Helper()
				out := filepath.Join(t.TempDir(), "out")
				_, stderr, err := runDecrypt(t, secret+"\n", append(args, "-o", out, "--password-stdin")...)
				require.NoError(t, err)
				require.Empty(t, stderr, "nothing to warn of")
				b, err := os.ReadFile(filepath.Join(out, name))
				require.NoError(t, err)
				require.Equal(t, text, string(b))
			}
			opens("a good password", dir)
			opens(made.RecoveryKey, dir, "--recovery-key")
			opens("a good password", file)
			opens("a good password", file, "--marker", key)
			opens("a good password", dir, "--marker", key)
		}
	}
}
