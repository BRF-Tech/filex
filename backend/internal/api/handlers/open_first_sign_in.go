// Package handlers — open_first_sign_in.go
//
// A storage with per-item access control off is open to every signed-in
// account with the access of its role (internal/acl). A sign-in provider that
// opens an account for whoever it lets in at a first sign-in (auto_create on,
// no allowed_groups) makes "every signed-in account" mean "everybody the
// identity provider knows": the first time they sign in, they read and write
// that storage (task #381, measured on a live install: a brand-new SSO account
// with the `user` role saw a whole storage, folder names, sizes and two
// thumbnails, with editor access).
//
// Nothing here changes access. It says so to the administrator, where they
// look: on each storage of the storage list and page (`open_first_sign_in`:
// the providers that open it) and on the Identity providers page
// (`open_storages`: the storages, each with its providers). The panel links
// from the warning to the storage's Access section, where access control is
// turned on after choosing who keeps access.
package handlers

import (
	"context"
	"net/http"

	"github.com/brf-tech/filex/backend/internal/authsetup"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/tenant"
)

// openDoor is a provider that opens an account for anybody at a first sign-in.
type openDoor struct {
	// Name is the provider's slug (the driver's name for its first instance).
	Name string `json:"name"`
	// Driver is its kind: oidc, ldap, proxy-header, pam, windows.
	Driver string `json:"driver"`
	// Label is what the sign-in page calls it ("" = the driver's words).
	Label string `json:"label,omitempty"`
}

// openStorage is a storage a first sign-in opens, and through which providers.
type openStorage struct {
	ID        int64      `json:"id"`
	Name      string     `json:"name"`
	Providers []openDoor `json:"providers"`
}

// callerSeesInstance reports whether the request may be told about the
// instance's sign-in providers: an install with one tenant, or the platform's
// own administrators. A tenant's administrator manages neither the providers
// nor the other tenants' storages, and is not told about them.
func callerSeesInstance(r *http.Request) bool {
	scope, ok := tenant.FromContext(r.Context())
	return !ok || (scope != nil && scope.IsSupertenant)
}

// openToFirstSignIn maps each storage of storages whose per-item access control
// is off to the providers that open it to anybody at a first sign-in. Storages
// it leaves out are closed to a newcomer (access control on) or reached by no
// such provider. nil when nothing is open, or nothing can be known (no sign-in
// providers wired, as in a bare handler test).
//
// On a multi-tenant install a provider opens accounts in the tenants it
// serves (authsetup.Set.OpenDoors), and a tenant's accounts reach the storages
// linked to that tenant - every storage, for the platform's own tenant
// (tenantstore.confine) - so a storage is listed only with the providers whose
// newcomers would really see it.
func openToFirstSignIn(ctx context.Context, store db.Store, live *authsetup.Live, storages []*model.Storage) map[int64][]openDoor {
	if live == nil || store == nil {
		return nil
	}
	set := live.Current()
	if set == nil {
		return nil
	}
	var off []*model.Storage
	for _, st := range storages {
		if st != nil && !st.RBACEnabled {
			off = append(off, st)
		}
	}
	if len(off) == 0 {
		return nil
	}
	out := map[int64][]openDoor{}
	add := func(st *model.Storage, doors []authsetup.Entry) {
		for _, e := range doors {
			d := openDoor{Name: e.Slug, Driver: e.Name, Label: e.Label}
			if d.Name == "" {
				d.Name = e.Name
			}
			seen := false
			for _, have := range out[st.ID] {
				if have.Name == d.Name {
					seen = true
					break
				}
			}
			if !seen {
				out[st.ID] = append(out[st.ID], d)
			}
		}
	}
	b := set.Bindings()
	if !set.MultiTenant() || b == nil {
		if doors := set.OpenDoors(0); len(doors) > 0 {
			for _, st := range off {
				add(st, doors)
			}
		}
		return emptyAsNil(out)
	}
	for _, tid := range b.Tenants() {
		doors := set.OpenDoors(tid)
		if len(doors) == 0 {
			continue
		}
		reaches := func(int64) bool { return true }
		if tid != b.Main {
			ids, err := store.ListProviderStorageIDs(ctx, tid)
			if err != nil {
				continue
			}
			linked := make(map[int64]bool, len(ids))
			for _, id := range ids {
				linked[id] = true
			}
			reaches = func(id int64) bool { return linked[id] }
		}
		for _, st := range off {
			if reaches(st.ID) {
				add(st, doors)
			}
		}
	}
	return emptyAsNil(out)
}

func emptyAsNil(m map[int64][]openDoor) map[int64][]openDoor {
	if len(m) == 0 {
		return nil
	}
	return m
}

// openStoragesOf is openToFirstSignIn as the Identity providers page lists it:
// the open storages in the storage list's order, each with its providers.
// Never nil, so the answer says `[]` when nothing is open.
func openStoragesOf(ctx context.Context, store db.Store, live *authsetup.Live) []openStorage {
	out := []openStorage{}
	if store == nil {
		return out
	}
	all, err := store.ListStorages(ctx)
	if err != nil {
		return out
	}
	doors := openToFirstSignIn(ctx, store, live, all)
	for _, st := range all {
		if d := doors[st.ID]; len(d) > 0 {
			out = append(out, openStorage{ID: st.ID, Name: st.Name, Providers: d})
		}
	}
	return out
}
