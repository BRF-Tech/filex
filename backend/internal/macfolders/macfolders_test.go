package macfolders

import (
	"bytes"
	"errors"
	"os"
	"strings"
	"testing"
)

func TestOpenAllGoesOnPastAFolderThatDoesNotOpen(t *testing.T) {
	var got []string
	var said bytes.Buffer
	// "one", not base64, "bad", nothing, "two".
	openAll("b25l,%%%,YmFk,,dHdv", func(b []byte) error {
		if string(b) == "bad" {
			return errors.New("refused")
		}
		got = append(got, string(b))
		return nil
	}, &said)
	if strings.Join(got, " ") != "one two" {
		t.Fatalf("opened %v", got)
	}
	if n := strings.Count(said.String(), "\n"); n != 2 {
		t.Fatalf("said %d lines, want one for each of the two: %q", n, said.String())
	}
}

func TestTheBookmarksAreNotPassedOn(t *testing.T) {
	t.Setenv(Env, "b25l")
	OpenFromEnv(&bytes.Buffer{})
	if _, left := os.LookupEnv(Env); left {
		t.Fatal("still in the environment")
	}
}
