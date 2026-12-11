package main

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/cliclient"
	"github.com/brf-tech/filex/backend/internal/cloudfiles"
	"github.com/brf-tech/filex/backend/internal/filesync"
	"github.com/brf-tech/filex/backend/internal/ondemand"
)

// Every stream code the on-demand reporter can say is a known code (and so
// has its sentence in both languages: TestSyncEvents_EveryCodeIsSaidInBothLanguages).
func TestOnDemand_StreamCodesAreKnown(t *testing.T) {
	known := map[string]bool{}
	for _, c := range syncEventCodes {
		known[c] = true
	}
	for engine, stream := range odStreamCodes {
		if stream != "" {
			require.True(t, known[stream], "%s -> %s is not in syncEventCodes", engine, stream)
		}
	}
	for c := range odErrorCodes {
		require.True(t, known[c], c)
	}
	require.True(t, known["ondemand.failed"])
}

func TestOnDemand_EventsInTurkish(t *testing.T) {
	rep, out, _ := jsonReporter("tr")
	rep.onDemand("pair-3", ondemand.Event{Code: "ondemand.uploaded", Path: `C:\Users\u\filex\docs\rapor.docx`})
	rep.onDemand("pair-3", ondemand.Event{Code: "ondemand.hydrate_failed", Path: `C:\x\b.bin`, Params: map[string]any{"error": "network down"}})
	rep.onDemand("pair-3", ondemand.Event{Code: "ondemand.added", Path: `C:\x\c.txt`})
	evs := streamEvents(t, out.String())
	require.Len(t, evs, 2, "bookkeeping events stay out of the stream")
	require.Equal(t, "ondemand.uploaded", evs[0]["code"])
	require.Equal(t, "ondemand", evs[0]["event"])
	require.Contains(t, evs[0]["message"], "Sunucuya gönderildi")
	require.Equal(t, "error", evs[1]["event"])
	require.Equal(t, "ondemand.failed", evs[1]["code"])
	require.Equal(t, "hydrate_failed", param(evs[1], "step"))
	require.Contains(t, evs[1]["message"], "network down")
}

func TestOnDemand_ErrorsSorted(t *testing.T) {
	api := func(status int) error { return &cliclient.APIError{Status: status} }
	require.ErrorIs(t, odErr(api(http.StatusNotFound)), ondemand.ErrNotFound)
	require.ErrorIs(t, odErr(api(http.StatusForbidden)), ondemand.ErrRefused)
	require.ErrorIs(t, odErr(api(http.StatusConflict)), ondemand.ErrRefused)
	require.ErrorIs(t, odErr(fmt.Errorf("x: %w", cliclient.ErrPreconditionFailed)), ondemand.ErrChanged)
	require.ErrorIs(t, odErr(fmt.Errorf("x: %w", cliclient.ErrTargetExists)), ondemand.ErrRefused)
	plain := errors.New("connection reset")
	got := odErr(plain)
	require.Equal(t, plain, got, "a network error is one to try again")
	require.False(t, errors.Is(odErr(api(http.StatusBadGateway)), ondemand.ErrRefused))
}

// Two sync stores of one Windows account number their pairs alike: the
// same pair id in two folders must not name one registration (#432).
func TestOnDemand_RootIDsTellFoldersApart(t *testing.T) {
	const sid = "S-1-5-21-1-2-3-1001"
	a, err := odRootIDFor(sid, filesync.Pair{ID: "pair-1", Local: `D:\fx\od`})
	require.NoError(t, err)
	b, err := odRootIDFor(sid, filesync.Pair{ID: "pair-1", Local: `D:\fx\od-bob`})
	require.NoError(t, err)
	require.NotEqual(t, a, b, "same pair id, two folders")
	again, err := odRootIDFor(sid, filesync.Pair{ID: "pair-1", Local: `d:\FX\od\`})
	require.NoError(t, err)
	require.Equal(t, a, again, "the same folder, written another way, is the same registration")
	require.True(t, strings.HasPrefix(a, "filex!"+sid+"!pair-1-"), a)
	require.NotContains(t, strings.ToLower(a), "od", "the id names no folder")
}

// A root an older filex registered with another policy is registered
// again; one already right is left alone (#432).
func TestOnDemand_RegistersAgainOnlyWhenThePolicyDiffers(t *testing.T) {
	for _, env := range []string{"", "0"} {
		t.Setenv("FILEX_ONDEMAND_AUTODEHYDRATE", env)
		want := env != "0"
		require.Equal(t, want, odAutoDehydrate(), "FILEX_ONDEMAND_AUTODEHYDRATE=%q", env)
		require.True(t, odRegisterAgain(cloudfiles.RootInfo{}, false, nil), "not registered")
		require.True(t, odRegisterAgain(cloudfiles.RootInfo{}, true, errors.New("boom")), "unreadable")
		require.True(t, odRegisterAgain(cloudfiles.RootInfo{AutoDehydrate: !want}, true, nil), "another policy")
		require.False(t, odRegisterAgain(cloudfiles.RootInfo{AutoDehydrate: want}, true, nil), "already right")
	}
}

func TestOnDemand_DisplayNameNamesNoPerson(t *testing.T) {
	require.Equal(t, "filex", odDisplayName(pairWithAccount("")))
	require.Equal(t, "filex (fm.example.com)", odDisplayName(pairWithAccount("someone@fm.example.com")))
	require.Equal(t, "filex (fm.example.com)", odDisplayName(pairWithAccount("fm.example.com")))
}

func pairWithAccount(a string) filesync.Pair {
	return filesync.Pair{ID: "pair-1", Account: a, OnDemand: true}
}

// A sync root has one owner: the copy that registered it serves it, another
// copy on the same computer (the engine state is shared) leaves it alone and
// says so once, and takes it over only when the owner's registration is
// gone (the Store copy was uninstalled and Windows removed its root).
func TestOnDemand_OneOwnerPerFolder(t *testing.T) {
	st := &filesync.Store{Dir: t.TempDir()}
	p, err := st.AddPair(filesync.Pair{Local: t.TempDir(), Remote: "adapter://", OnDemand: true, OnDemandBy: "msstore"})
	require.NoError(t, err)
	rep, out, _ := jsonReporter("en")
	h := newOnDemandHost(st, nil, rep, nil)
	registered := true
	old := odRootRegistered
	odRootRegistered = func(filesync.Pair) (bool, error) { return registered, nil }
	defer func() { odRootRegistered = old }()
	t.Setenv("FILEX_COPY", "nsis")

	_, err = h.owned(p)
	var other errOtherCopy
	require.ErrorAs(t, err, &other)
	h.report(p.ID, err)
	h.report(p.ID, err)
	evs := streamEvents(t, out.String())
	require.Len(t, evs, 1, "said once, not on every pass")
	require.Equal(t, "ondemand.other_copy", evs[0]["code"])
	pairs, err := st.LoadPairs()
	require.NoError(t, err)
	require.Equal(t, "msstore", pairs[0].OnDemandBy, "the owner stays while its registration is there")

	registered = false
	q, err := h.owned(p)
	require.NoError(t, err)
	require.Equal(t, "nsis", q.OnDemandBy)
	pairs, err = st.LoadPairs()
	require.NoError(t, err)
	require.Equal(t, "nsis", pairs[0].OnDemandBy)

	q, err = h.owned(q)
	require.NoError(t, err, "its own folder")
	require.Equal(t, "nsis", q.OnDemandBy)

	t.Setenv("FILEX_COPY", "")
	require.Equal(t, "cli", odCopy())
	t.Setenv("FILEX_COPY", "portable")
	require.Equal(t, "cli", odCopy(), "only the two installed copies name themselves")
}
