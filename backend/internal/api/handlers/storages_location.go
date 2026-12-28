package handlers

import (
	"encoding/json"
	"net/http"

	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/storage"
)

// Who decides where a storage points (GHSA-fq96-c5q8-9p75).
//
// ownsStorage asks whether the ROW is the caller's tenant's. It says nothing
// about the files: a row the tenant owns, pointed at another tenant's folder
// or at filex's data folder, serves those. So on a multi-tenant install the
// driver and the location in the configuration are the platform operator's
// alone, on every door that opens or stores a configuration a caller sent:
//
//   - Create, Discover: the operator's (requireSupertenant).
//   - Update, Test: a tenant's administrator too, on a storage of their
//     tenant, as long as the location stays the saved one
//     (keepStorageLocation).
//
// /api/ai/admin and the admin_storages_* MCP tools run the same methods. What
// counts as the location is storage.KeepLocation's, one rule for every driver.

// keepStorageLocation answers the configuration this caller may open or save.
// The platform's administrators, and every administrator of a single-tenant
// install, get next as it is. Anybody else gets it only for saved - a storage
// the caller has been found to own; nil for none - with the location as saved;
// a change of it is answered 403 supertenant_only (ok=false).
func keepStorageLocation(w http.ResponseWriter, r *http.Request, driver string, next json.RawMessage, saved *model.Storage) (json.RawMessage, bool) {
	if callerSeesInstance(r) {
		return next, true
	}
	if saved == nil {
		return nil, requireSupertenant(w, r, "a connection that is not a saved storage's")
	}
	kept, moved := storage.KeepLocation(driver, next, saved.Driver, saved.ConfigJSON)
	if moved != "" {
		return nil, requireSupertenant(w, r, "where a storage points: "+moved)
	}
	return kept, true
}
