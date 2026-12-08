package folderlook

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/brf-tech/filex/backend/internal/model"
)

// Pick: a person's own over the team's, the preferred tenant's over tenant
// 0's, and nothing of another tenant or another person, whatever arrives.
func TestPick_OwnOverTeamAndTenantsKeptApart(t *testing.T) {
	const me, other = int64(5), int64(6)
	pref := func(storageID int64) int64 {
		if storageID == 2 {
			return 9
		}
		return 0
	}
	rows := []model.FolderLookRow{
		// folder 1, storage 1 (tenant 0): team and mine → mine.
		{NodeID: 1, StorageID: 1, TenantID: 0, OwnerID: 0, Color: "#111111"},
		{NodeID: 1, StorageID: 1, TenantID: 0, OwnerID: me, Color: "#222222", Icon: "star"},
		// folder 2: another person's own only → nothing.
		{NodeID: 2, StorageID: 1, TenantID: 0, OwnerID: other, Color: "#333333"},
		// folder 3, storage 2 (preferred tenant 9): tenant 0's and 9's team → 9's.
		{NodeID: 3, StorageID: 2, TenantID: 0, OwnerID: 0, Color: "#444444"},
		{NodeID: 3, StorageID: 2, TenantID: 9, OwnerID: 0, Color: "#555555"},
		// folder 4, storage 2: only another tenant's → nothing.
		{NodeID: 4, StorageID: 2, TenantID: 7, OwnerID: 0, Color: "#666666"},
		// folder 5: tenant 0's team and my own in tenant 0 → mine.
		{NodeID: 5, StorageID: 2, TenantID: 9, OwnerID: 0, Color: "#777777"},
		{NodeID: 5, StorageID: 2, TenantID: 0, OwnerID: me, Color: "#888888"},
		// folder 6: a stored value that is not a colour is never drawn.
		{NodeID: 6, StorageID: 1, TenantID: 0, OwnerID: 0, Color: "red;background:url(x)"},
	}
	got := Pick(rows, me, pref)
	if l := got[1]; l.Color != "#222222" || l.Icon != "star" || !l.Mine || !strings.HasPrefix(l.IconURL, EmblemPathPrefix+"star.svg?v=") {
		t.Errorf("folder 1: %+v", l)
	}
	if _, ok := got[2]; ok {
		t.Error("folder 2: another person's own appearance was drawn")
	}
	if l := got[3]; l.Color != "#555555" || l.Mine {
		t.Errorf("folder 3: %+v", l)
	}
	if _, ok := got[4]; ok {
		t.Error("folder 4: another tenant's appearance was drawn")
	}
	if l := got[5]; l.Color != "#888888" || !l.Mine {
		t.Errorf("folder 5: %+v", l)
	}
	if _, ok := got[6]; ok {
		t.Error("folder 6: a value that is not a colour was drawn")
	}
	// Nobody signed in: the team's only.
	if l := Pick(rows, 0, pref)[1]; l.Color != "#111111" || l.Mine {
		t.Errorf("anonymous folder 1: %+v", l)
	}
}

func TestIconURL(t *testing.T) {
	sha := strings.Repeat("0f", 32)
	if got := IconURL(4, SVGPrefix+sha); got != IconPathPrefix+"4/"+sha+".svg" {
		t.Errorf("svg: %q", got)
	}
	if got := IconURL(4, "heart"); !strings.HasPrefix(got, EmblemPathPrefix+"heart.svg?v=") {
		t.Errorf("emblem: %q", got)
	}
	for _, none := range []string{"", "rocket", "svg:zz", "javascript:alert(1)"} {
		if got := IconURL(0, none); got != "" {
			t.Errorf("%q: %q", none, got)
		}
	}
}

// memStore is WriteStore in memory.
type memStore struct {
	rows  map[[3]int64]model.FolderLookRow
	icons map[string][]byte // tenant/sha
	at    map[string]int64
}

func newMem() *memStore {
	return &memStore{rows: map[[3]int64]model.FolderLookRow{}, icons: map[string][]byte{}, at: map[string]int64{}}
}

func ikey(tenant int64, sha string) string { return string(rune('0'+tenant)) + "/" + sha }

func (m *memStore) PutFolderLook(_ context.Context, r model.FolderLookRow) (string, error) {
	k := [3]int64{r.NodeID, r.TenantID, r.OwnerID}
	prev := m.rows[k].IconSHA
	m.rows[k] = r
	return prev, nil
}

func (m *memStore) DeleteFolderLook(_ context.Context, n, t, o int64) (string, error) {
	k := [3]int64{n, t, o}
	prev := m.rows[k].IconSHA
	delete(m.rows, k)
	return prev, nil
}

func (m *memStore) PutFolderLookIcon(_ context.Context, t int64, sha string, svg []byte, now int64) error {
	if _, ok := m.icons[ikey(t, sha)]; !ok {
		m.icons[ikey(t, sha)] = svg
		m.at[ikey(t, sha)] = now
	}
	return nil
}

func (m *memStore) FolderLookIcon(_ context.Context, t int64, sha string) ([]byte, bool, error) {
	b, ok := m.icons[ikey(t, sha)]
	return b, ok, nil
}

func (m *memStore) used(t int64, sha string) bool {
	for _, r := range m.rows {
		if r.TenantID == t && r.IconSHA == sha {
			return true
		}
	}
	return false
}

func (m *memStore) DropFolderLookIcon(_ context.Context, t int64, sha string) (bool, error) {
	if m.used(t, sha) {
		return false, nil
	}
	_, ok := m.icons[ikey(t, sha)]
	delete(m.icons, ikey(t, sha))
	return ok, nil
}

func (m *memStore) PruneFolderLookIcons(context.Context, int64) (int64, error) { return 0, nil }

const starSVG = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><path d="M12 2l3 7h7l-6 4 2 7-6-4-6 4 2-7-6-4h7z"/></svg>`

func TestApply_WritesClearsAndLetsGoOfReplacedPictures(t *testing.T) {
	ctx, now := context.Background(), time.Unix(1_765_000_000, 0)
	m := newMem()

	l, err := Apply(ctx, m, Write{NodeID: 1, Tenant: 3, Owner: 0, Color: "#3B82F6", SVG: []byte(starSVG), App: "folder-colors", SetBy: 5}, now)
	if err != nil {
		t.Fatal(err)
	}
	sha := HashSVG([]byte(starSVG))
	if l.Color != "#3b82f6" || l.Icon != SVGPrefix+sha || l.IconURL != IconPathPrefix+"3/"+sha+".svg" {
		t.Fatalf("look: %+v", l)
	}
	if _, ok := m.icons[ikey(3, sha)]; !ok {
		t.Fatal("the picture was not kept")
	}

	// The same picture named again on another folder, by its key.
	if _, err := Apply(ctx, m, Write{NodeID: 2, Tenant: 3, Icon: SVGPrefix + sha}, now); err != nil {
		t.Fatal(err)
	}
	// Folder 1 moves to an emblem: the picture stays, folder 2 still uses it.
	if _, err := Apply(ctx, m, Write{NodeID: 1, Tenant: 3, Icon: "star"}, now); err != nil {
		t.Fatal(err)
	}
	if _, ok := m.icons[ikey(3, sha)]; !ok {
		t.Fatal("a picture still in use was dropped")
	}
	// Folder 2 back to default: the row goes, and so does the picture.
	l, err = Apply(ctx, m, Write{NodeID: 2, Tenant: 3}, now)
	if err != nil || l.Color != "" || l.Icon != "" {
		t.Fatalf("clear: %+v %v", l, err)
	}
	if _, ok := m.rows[[3]int64{2, 3, 0}]; ok {
		t.Fatal("the cleared row is still there")
	}
	if _, ok := m.icons[ikey(3, sha)]; ok {
		t.Fatal("a picture nobody names was kept")
	}
}

func TestApply_Refuses(t *testing.T) {
	ctx, now := context.Background(), time.Unix(1_765_000_000, 0)
	cases := []struct {
		name string
		w    Write
		code string
	}{
		{"a colour name", Write{NodeID: 1, Color: "red"}, BadColor},
		{"an unknown emblem", Write{NodeID: 1, Icon: "rocket"}, BadIcon},
		{"another tenant's picture", Write{NodeID: 1, Tenant: 2, Icon: SVGPrefix + HashSVG([]byte(starSVG))}, BadIcon},
		{"a picture with a script", Write{NodeID: 1, SVG: []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><script>alert(1)</script></svg>`)}, "svg_element"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			m := newMem()
			// The picture exists in tenant 1, not 2.
			_ = m.PutFolderLookIcon(ctx, 1, HashSVG([]byte(starSVG)), []byte(starSVG), now.Unix())
			_, err := Apply(ctx, m, c.w, now)
			var p *Problem
			if !errors.As(err, &p) || p.Code != c.code {
				t.Fatalf("err = %v, want %s", err, c.code)
			}
			if len(m.rows) != 0 {
				t.Fatal("a refused write was kept")
			}
		})
	}
}
