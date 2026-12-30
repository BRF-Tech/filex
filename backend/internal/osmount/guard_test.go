package osmount

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestTheGuardDetachesOnlyWhatNobodyDetached(t *testing.T) {
	const what = `{"How":"fuse","At":"/home/a/filex-drives/docs"}` + "\n"
	for _, c := range []struct {
		name, said string
		fails      int
		asked      int
		bad        bool
	}{
		{"filex detached it and said so", what + "over\n", 0, 0, false},
		{"filex is gone", what, 0, 1, false},
		{"gone in the middle of a word", what + "ov", 0, 1, false},
		{"the system lets go at the third time", what, 2, 3, false},
		{"started by hand", "", 0, 0, true},
		{"something else", "hello\n", 0, 0, true},
	} {
		asked := 0
		err := runGuard(strings.NewReader(c.said), func(a Attachment) error {
			if asked++; a.At != "/home/a/filex-drives/docs" || a.How != byFUSE {
				t.Errorf("%s: %+v", c.name, a)
			}
			if asked <= c.fails {
				return errors.New("busy")
			}
			return nil
		}, time.Millisecond)
		if asked != c.asked || (err != nil) != c.bad {
			t.Errorf("%s: asked %d times, want %d; %v", c.name, asked, c.asked, err)
		}
	}
}

func TestTheGuardRemovesTheFolderItMade(t *testing.T) {
	for _, made := range []bool{true, false} {
		at := filepath.Join(t.TempDir(), "docs")
		if err := os.Mkdir(at, 0o700); err != nil {
			t.Fatal(err)
		}
		line := `{"How":"fuse","At":"` + filepath.ToSlash(at) + `","Made":true}`
		if !made {
			line = strings.Replace(line, "true", "false", 1)
		}
		if err := runGuard(strings.NewReader(line+"\n"), func(Attachment) error { return nil }, 0); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(at); os.IsNotExist(err) != made {
			t.Errorf("made %v: %v", made, err)
		}
	}
}

const guardChild = "FILEX_TEST_GUARD_CHILD"

// The process itself: called off it ends, and it does not hold filex up.
func TestAGuardThatIsCalledOffEnds(t *testing.T) {
	if os.Getenv(guardChild) == "1" {
		if err := runGuard(os.Stdin, func(Attachment) error { return errors.New("it was called off") }, time.Hour); err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestAGuardThatIsCalledOffEnds$")
	cmd.Env = append(os.Environ(), guardChild+"=1")
	off, err := guard(cmd, Attachment{How: byFUSE, At: "/nowhere"})
	if err != nil {
		t.Fatal(err)
	}
	off()
	if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != 0 {
		t.Errorf("it ended with %v", cmd.ProcessState)
	}
	if off, err := Guard(Attachment{}); err != nil {
		t.Error(err)
	} else {
		off()
	}
}
