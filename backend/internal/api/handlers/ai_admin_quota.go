package handlers

import (
	"net/http"
	"net/url"
)

// The Storage space page's tools (quota_breakdown.go): what fills a quota,
// the uploads still holding space, and ending one of them.

type quotaScopeIn struct {
	Tenant int64 `json:"tenant,omitempty" jsonschema:"platform operator of a multi-tenant server: one tenant's numeric id (admin_tenants_list); omitted, the whole server. A tenant's administrator always gets their own tenant"`
}

func (in quotaScopeIn) query() url.Values {
	q := url.Values{}
	if in.Tenant != 0 {
		q.Set("tenant", itoa(in.Tenant))
	}
	return q
}

type uploadsListIn struct {
	quotaScopeIn
	Sort   string `json:"sort,omitempty" jsonschema:"last_activity (default), total_bytes or received_bytes"`
	Dir    string `json:"dir,omitempty" jsonschema:"asc (default: the longest idle first) or desc"`
	Limit  int64  `json:"limit,omitempty" jsonschema:"rows to return, 50 by default, 200 at most"`
	Offset int64  `json:"offset,omitempty" jsonschema:"rows to skip"`
}

type uploadCancelIn struct {
	ID string `json:"id" jsonschema:"the upload's id, from admin_uploads_list"`
}

func registerQuotaTools(r *adminReg, a *AIAdmin) {
	const base = "/api/ai/admin/quota"
	regAdminTool(r, "admin_quota_breakdown", "What a storage quota's figure is made of, in bytes: live_bytes and trash_bytes "+
		"(together used_bytes), pending_bytes (uploads still arriving) and counted_bytes, the total held to the quota. "+
		"version_bytes, the version history, is NOT counted toward a quota; gone_version_bytes is the part of it kept of files "+
		"deleted on the storage itself, until the protection period ends. unmatched_bytes is not 0 only when an account's "+
		"usage counter has drifted from its files. Figures are up to 30 seconds old, the version history up to 5 minutes.",
		func(in quotaScopeIn) reqSpec {
			return reqSpec{handler: a.quota.Breakdown, method: http.MethodGet, path: base + "/breakdown", query: in.query()}
		})
	regAdminTool(r, "admin_uploads_list", "List the uploads that hold space on the server: who began each, its storage and path, "+
		"total_bytes (the size declared), received_bytes, reserved_bytes (what the quota counts for it), last_activity_at and "+
		"cleanup_at, when an idle one becomes due for removal (looked for every sweep_interval_seconds). state is staging "+
		"(arriving), committing (being stored) or failed (storing it failed; its file is listed). cancellable says whether "+
		"admin_upload_cancel takes it.",
		func(in uploadsListIn) reqSpec {
			q := in.query()
			for k, v := range map[string]string{"sort": in.Sort, "dir": in.Dir} {
				if v != "" {
					q.Set(k, v)
				}
			}
			if in.Limit > 0 {
				q.Set("limit", itoa(in.Limit))
			}
			if in.Offset > 0 {
				q.Set("offset", itoa(in.Offset))
			}
			return reqSpec{handler: a.quota.UploadsList, method: http.MethodGet, path: base + "/uploads", query: q}
		})
	regAdminTool(r, "admin_upload_cancel", "Cancel an upload that is still arriving, by id. What arrived is deleted for good, the "+
		"person cannot resume it and has to start again, and the space it reserved is free at once. Ask before calling it: "+
		"the upload may be running. One that is being stored (upload_being_stored) or already listed as a file "+
		"(upload_already_file) is refused. Recorded in the audit log.",
		func(in uploadCancelIn) reqSpec {
			return reqSpec{handler: a.quota.UploadCancel, method: http.MethodDelete, path: base + "/uploads/" + url.PathEscape(in.ID),
				urlParams: map[string]string{"id": in.ID}}
		})
}
