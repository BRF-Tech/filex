package main

import (
	"context"
	"encoding/hex"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func (f *fakeVault) set(change func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	change()
}

func (f *fakeVault) packs() map[string]bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := map[string]bool{}
	for k := range f.files {
		if strings.HasPrefix(k, "v/p/") {
			out[k] = true
		}
	}
	return out
}

// strangerPack stores a pack of another writer. The caller holds mu. ⚠ The
// collection that comes with the lock takes every pack no generation names, so
// a test stores it after that.
func (f *fakeVault) strangerPack() string {
	id := hex.EncodeToString([]byte("another writer's"))
	p := "v/p/" + id[:2] + "/" + id + ".fxp"
	f.put(p, []byte("another writer's pack"))
	return p
}

// A commit that is refused after its packs were stored (the room ended, the
// index is refused) takes them back. Each try stored them again under new
// names, every 30 seconds, for as long as the refusal stood.
func TestVaultMount_ARefusedCommitTakesItsPacksBack(t *testing.T) {
	f := newFakeVault(t, vaultFixtureDir)
	m, s, clock, _ := newTestMount(t, f)
	ctx := context.Background()
	before := f.packs()
	f.refusing(http.StatusInsufficientStorage, "quota_exceeded")
	f.set(func() { f.indexOnly = true })
	require.Equal(t, http.StatusCreated, mountDo(m, http.MethodPut, "/rapor.txt", "a chapter", nil).Code)
	clock.Add(vaultCommitQuiet)
	require.NoError(t, m.tick(ctx))
	require.Equal(t, before, f.packs(), "after the first refusal")
	f.set(func() { before[f.strangerPack()] = true })
	for range 10 {
		clock.Add(vaultRefusedEvery + time.Second)
		require.NoError(t, m.tick(ctx))
	}
	require.Equal(t, before, f.packs(), "after ten more")

	f.refusing(0, "")
	clock.Add(vaultRefusedEvery + time.Second)
	require.NoError(t, m.tick(ctx))
	got, _ := readFromServer(t, s, "rapor.txt")
	require.Equal(t, "a chapter", string(got))
}

func TestVaultMount_ARefusedCommitAtTheEndTakesItsPacksBack(t *testing.T) {
	f := newFakeVault(t, vaultFixtureDir)
	m, _, _, _ := newTestMount(t, f)
	before := f.packs()
	f.refusing(http.StatusInsufficientStorage, "quota_exceeded")
	f.set(func() {
		f.indexOnly = true
		f.onRefused = func() { before[f.strangerPack()] = true }
	})
	require.Equal(t, http.StatusCreated, mountDo(m, http.MethodPut, "/rapor.txt", "a chapter", nil).Code)
	require.Error(t, m.shutdown(context.Background()))
	require.Equal(t, before, f.packs())
	require.NotEmpty(t, keptCopies(t))
}

// The delete is refused too: the packs are nobody's from then on, and the next
// collection takes them.
func TestVaultMount_PacksThatCouldNotBeTakenBackAreCollected(t *testing.T) {
	f := newFakeVault(t, vaultFixtureDir)
	m, s, clock, _ := newTestMount(t, f)
	ctx := context.Background()
	before := f.packs()
	f.refusing(http.StatusInsufficientStorage, "quota_exceeded")
	f.set(func() { f.indexOnly, f.keeps = true, true })
	require.Equal(t, http.StatusCreated, mountDo(m, http.MethodPut, "/rapor.txt", "a chapter", nil).Code)
	clock.Add(vaultCommitQuiet)
	require.NoError(t, m.tick(ctx))
	require.Greater(t, len(f.packs()), len(before))

	f.refusing(0, "")
	f.set(func() { f.keeps = false })
	clock.Add(vaultRefusedEvery + time.Second)
	require.NoError(t, m.tick(ctx))
	require.NoError(t, m.tick(ctx)) // the collection after the commit
	live := map[string]bool{}
	for p := range before {
		live[p] = true
	}
	for _, id := range m.base.Packs {
		h := hex.EncodeToString(id[:])
		live["v/p/"+h[:2]+"/"+h+".fxp"] = true
	}
	for p := range f.packs() {
		require.True(t, live[p], "%s is named by nothing and was not collected", p)
	}
	got, _ := readFromServer(t, s, "rapor.txt")
	require.Equal(t, "a chapter", string(got))
}

// An index the server stored, with an answer that says it did not: the packs
// are the vault's content now, and nothing deletes them.
func TestVaultMount_PacksOfACommitThatMayHaveLandedStay(t *testing.T) {
	f := newFakeVault(t, vaultFixtureDir)
	m, s, clock, _ := newTestMount(t, f)
	ctx := context.Background()
	f.set(func() { f.dropped = true })
	require.Equal(t, http.StatusCreated, mountDo(m, http.MethodPut, "/rapor.txt", "a chapter", nil).Code)
	clock.Add(vaultCommitQuiet)
	require.NoError(t, m.tick(ctx))
	stored := f.packs()
	got, _ := readFromServer(t, s, "rapor.txt")
	require.Equal(t, "a chapter", string(got))
	f.set(func() { f.dropped = false })
	for range 3 {
		clock.Add(vaultRefusedEvery + time.Second)
		_ = m.tick(ctx)
	}
	for p := range stored {
		require.Contains(t, f.packs(), p)
	}
	got, _ = readFromServer(t, s, "rapor.txt")
	require.Equal(t, "a chapter", string(got))
}

// No room for it, and the server says so when asked: nothing is uploaded.
func TestVaultMount_NoRoomIsKnownBeforeTheUpload(t *testing.T) {
	f := newFakeVault(t, vaultFixtureDir)
	m, s, clock, log := newTestMount(t, f)
	ctx := context.Background()
	free := int64(5)
	f.set(func() { f.free = &free })
	writes := f.writes
	require.Equal(t, http.StatusCreated, mountDo(m, http.MethodPut, "/rapor.txt", "a chapter", nil).Code)
	clock.Add(vaultCommitQuiet)
	require.NoError(t, m.tick(ctx))
	require.Equal(t, writes, f.writes, "something was uploaded")
	require.Contains(t, log.String(), "room for 5 bytes")
	require.Equal(t, http.StatusForbidden, mountDo(m, http.MethodPut, "/daha.txt", "more", nil).Code)

	f.set(func() { free = 1 << 20 })
	clock.Add(vaultRefusedEvery + time.Second)
	require.NoError(t, m.tick(ctx))
	got, _ := readFromServer(t, s, "rapor.txt")
	require.Equal(t, "a chapter", string(got))
}
