package storage

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/leafname"
)

// foldingShare holds names and finds them in any letter case, as an SMB share
// does; it counts what it is asked.
type foldingShare struct {
	names        map[string][]string // folder -> names
	lists, stats int
	err          error
}

func (s *foldingShare) list(_ context.Context, dir string) ([]string, error) {
	s.lists++
	if s.err != nil {
		return nil, s.err
	}
	for d, names := range s.names {
		if strings.EqualFold(d, dir) {
			return names, nil
		}
	}
	return nil, ErrNotFound
}

func (s *foldingShare) there(_ context.Context, p string) (bool, error) {
	s.stats++
	for d, names := range s.names {
		for _, n := range names {
			if strings.EqualFold(path.Join(d, n), p) {
				return true, nil
			}
		}
	}
	return false, s.err
}

func TestListed_OneSpellingForOneFile(t *testing.T) {
	ctx := context.Background()
	s := &foldingShare{names: map[string][]string{"": {"Reports", "x"}, "Reports": {"May.txt"}}}
	l := &Listed{Names: s.list, There: s.there}
	now := time.Now()
	l.now = func() time.Time { return now }
	ask := func(p string) error { return AsHeld(ctx, p, l.Held) }

	require.NoError(t, ask(""))
	require.NoError(t, ask("Reports/May.txt"))
	assert.Equal(t, 2, s.lists)
	require.NoError(t, ask("/Reports/May.txt"))
	assert.Equal(t, 2, s.lists, "kept for a few seconds")
	assert.Zero(t, s.stats)

	for _, p := range []string{"reports", "reports/May.txt", "Reports/may.txt", "REPORTS/new.txt"} {
		err := ask(p)
		assert.ErrorIs(t, err, ErrOtherSpelling, p)
		assert.ErrorIs(t, NotThere(err), ErrNotFound, p)
	}
	require.NoError(t, ask("Reports/new.txt"), "a new name is the caller's")
	require.NoError(t, ask("new/a/b"))

	// What this process makes is known without another listing.
	s.names["Reports"] = append(s.names["Reports"], "New.txt")
	l.Made("Reports/New.txt")
	lists := s.lists
	require.NoError(t, ask("Reports/New.txt"))
	assert.Equal(t, lists, s.lists)
	assert.ErrorIs(t, ask("Reports/new.txt"), ErrOtherSpelling)

	// A folder that was renamed is not known by its old name.
	delete(s.names, "Reports")
	s.names[""] = []string{"reports", "x"}
	s.names["reports"] = []string{"May.txt"}
	l.Gone("Reports")
	l.Made("reports")
	require.NoError(t, ask("reports/May.txt"))
	assert.ErrorIs(t, ask("Reports/May.txt"), ErrOtherSpelling)

	// Changed by somebody else: seen when the listing has aged.
	s.names[""] = []string{"REPORTS", "x"}
	now = now.Add(listedFor)
	assert.ErrorIs(t, ask("reports"), ErrOtherSpelling)
	require.NoError(t, ask("REPORTS"))
}

func TestListed_NoAnswerIsNoLeave(t *testing.T) {
	away := errors.New("away")
	s := &foldingShare{err: away}
	l := &Listed{Names: s.list, There: s.there}
	assert.ErrorIs(t, AsHeld(context.Background(), "a/b", l.Held), away)
}

// A server that is away has used up its time with the first question: a second
// one makes everybody wait twice as long.
func TestListed_AServerThatIsAwayIsAskedOnce(t *testing.T) {
	s := &foldingShare{err: fmt.Errorf("share: %w", ErrUnavailable)}
	l := &Listed{Names: s.list, There: s.there}
	assert.ErrorIs(t, AsHeld(context.Background(), "a/b", l.Held), ErrUnavailable)
	assert.Equal(t, 1, s.lists)
	assert.Zero(t, s.stats)
}

func TestWindowsName(t *testing.T) {
	for _, p := range []string{"", "a/b.txt", ".hidden/x", " a", "Mühür/ı.txt"} {
		assert.NoError(t, WindowsName(p), p)
	}
	for _, p := range []string{"a./b", "a /b", "a.txt.", "a.txt::$DATA", "a:b", "a*", "?", `a"`, "a<", "a>", "a|b"} {
		err := WindowsName(p)
		assert.ErrorIs(t, err, leafname.ErrRefused, p)
		assert.ErrorIs(t, err, ErrNotFound, p)
	}
}

func TestOtherSpellings(t *testing.T) {
	assert.Equal(t, []string{"rEPORT 1.TXT"}, OtherSpellings("Report 1.txt"))
	assert.Empty(t, OtherSpellings("2025-01"))
	assert.Empty(t, OtherSpellings("ı"), "no disk folds it")
	assert.Equal(t, []string{"Kı"}, OtherSpellings("kı"))
	assert.Equal(t, []string{"Ü", "u\u0308"}, OtherSpellings("ü"))
	assert.Equal(t, []string{"ü"}, OtherSpellings("u\u0308")[1:])
	assert.Equal(t, []string{"か\u3099"}, OtherSpellings("が"), "no case, two forms")
	assert.Equal(t, "müşTERI", OtherSpellings("Müşteri")[0], "only the ASCII letters where there are some")
	assert.Contains(t, OtherSpellings("Straße"), "strasse")
	assert.Equal(t, []string{"fi"}, OtherSpellings("ﬁ"))
}

func TestMayBeAnother(t *testing.T) {
	for _, n := range []string{"2025.", "2025 ", "202501~1", "RAPOR~1.DOC"} {
		assert.True(t, MayBeAnother(n), n)
	}
	for _, n := range []string{"2025", "a.txt", "~a", "~$a.docx", ".b"} {
		assert.False(t, MayBeAnother(n), n)
	}
}

// Another spelling of what is there is no file for a question, and no free name
// for whoever is about to write or to forget one.
func TestHeldAs(t *testing.T) {
	ctx := context.Background()
	s := &foldingShare{names: map[string][]string{"": {"Reports"}, "Reports": {"May.txt"}}}
	l := &Listed{Names: s.list, There: s.there}
	for p, want := range map[string]string{
		"reports": "Reports", "reports/May.txt": "Reports/May.txt", "Reports/may.txt": "Reports/May.txt",
	} {
		write := AsHeld(ctx, p, l.Held)
		assert.ErrorIs(t, write, os.ErrExist, p)
		asked := NotThere(write)
		assert.NotErrorIs(t, asked, os.ErrExist, p)
		assert.ErrorIs(t, asked, ErrNotFound, p)
		assert.False(t, Absent(asked), p)
		as, otherwise := HeldAs(asked)
		assert.True(t, otherwise, p)
		assert.Equal(t, want, as, p)
	}
	assert.True(t, Absent(ErrNotFound))
	assert.False(t, Absent(errors.New("away")))
	assert.True(t, Gone(ErrNotFound))
	for _, err := range []error{nil, errors.New("away"), ErrHeldOtherwise, WindowsName("a."), OnePath(`a\b`)} {
		assert.False(t, Gone(err), "%v", err)
	}
	assert.True(t, Absent(WindowsName("a.")), "nothing can be there for a write to meet")
	_, otherwise := HeldAs(ErrNotFound)
	assert.False(t, otherwise)

	// Found by a name no listing explains, a short name: not told which.
	l = &Listed{Names: s.list, There: func(context.Context, string) (bool, error) { return true, nil }}
	as, otherwise := HeldAs(NotThere(AsHeld(ctx, "REPORT~1", l.Held)))
	assert.True(t, otherwise)
	assert.Empty(t, as)
}

func TestBeforeAWrite_AnotherSpellingIsNotFree(t *testing.T) {
	ctx := context.Background()
	s := &foldingShare{names: map[string][]string{"": {"May.txt"}}}
	l := &Listed{Names: s.list, There: s.there}
	d := newFakeDriver("share")
	d.statErr = NotThere(AsHeld(ctx, "may.txt", l.Held))

	assert.True(t, Exists(ctx, d, "may.txt"))
	assert.ErrorIs(t, EnsureFileTarget(ctx, d, "may.txt"), ErrOtherSpelling)
	assert.ErrorIs(t, EnsureDirTarget(ctx, d, "may.txt"), ErrOtherSpelling)
	assert.ErrorIs(t, StillFree(ctx, d, "may.txt", "June.txt"), ErrTakenMeanwhile)
	assert.ErrorIs(t, StillFree(ctx, d, "may.txt", ""), ErrTakenMeanwhile)
	assert.NoError(t, StillFree(ctx, d, "may.txt", "/May.txt"), "the source itself, in another case")

	d.statErr = WindowsName("a.txt.")
	assert.ErrorIs(t, EnsureFileTarget(ctx, d, "a.txt."), leafname.ErrRefused)
	d.statErr = ErrNotFound
	assert.False(t, Exists(ctx, d, "x"))
	assert.NoError(t, EnsureFileTarget(ctx, d, "x"))
	assert.NoError(t, StillFree(ctx, d, "x", ""))
}

func TestRemade(t *testing.T) {
	require.True(t, Remade(WindowsName("Notes.")))
	require.True(t, Remade(NotThere(&otherSpelling{})))
	require.False(t, Remade(NotThere(&otherSpelling{as: "notes."})), "the storage says which")
	require.False(t, Remade(ErrNotFound))
	require.False(t, Remade(nil))
}

func TestWindowsMadePath(t *testing.T) {
	for in, want := range map[string]string{
		"/Acme Ltd./sub ./a.txt.": "/Acme Ltd/sub/a.txt",
		"Acme Ltd":                "Acme Ltd",
		"/a/.../b.":               "/a/.../b.",
		"":                        "",
	} {
		require.Equal(t, want, WindowsMadePath(in))
	}
}
