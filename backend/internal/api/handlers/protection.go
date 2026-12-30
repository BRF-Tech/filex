// Package handlers — protection.go ("Koru" v0.4)
//
// Admin protection-settings surface, frozen contract:
//
//	GET   /api/admin/protection → {"trash_retention_days":30,"versions_keep_n":0,
//	                               "recovery_days":30,"recovery_days_choices":[30,14,0],
//	                               "share_max_ttl_days":7,"shares_over_max_ttl":0,
//	                               "drafts_limit":50,"drafts_limit_min":1,
//	                               "drafts_limit_max":1000,
//	                               "antivirus":{ … see protectionAntivirusStatus }}
//	PATCH /api/admin/protection → {trash_retention_days?, versions_keep_n?,
//	                               recovery_days?,
//	                               share_max_ttl_days?, drafts_limit?,
//	                               file_check_enabled?, file_check_mb_per_second?,
//	                               file_check_every_days?,
//	                               av_save_scan_window_minutes?,
//	                               av_max_scan_mb?, av_enabled?, av_mode?,
//	                               av_clamd_addr?}
//
// The values live in the settings table (`trash.retention_days`,
// `versions.keep_n`, `share.max_ttl_days`, `drafts.limit`, `antivirus.enabled`,
// `antivirus.mode`, `antivirus.clamd_addr`,
// `antivirus.save_scan_window_minutes`, `antivirus.max_scan_mb`).
// `shares_over_max_ttl` is a read-only count of EXISTING live links that
// outlive the ceiling — they are reported, never shortened (see
// share.CountOverMaxTTL).
//
// # The antivirus block: STATUS fields and SETTING fields
//
// They are separated on purpose, because they can disagree and the
// disagreement is the interesting part. A SETTING is what the settings table
// holds — what an admin last saved. A STATUS field is what this process is
// actually doing. `scan_enabled` can be true while `enabled` is false
// (switched on, nothing to reach), and both can be true while `reachable` is
// false (clamd configured, clamd down).
//
// ⚠⚠ `av_enabled`, `av_mode` and `av_clamd_addr` take effect AT THE NEXT
// RESTART, in both directions, because the scan pipeline is wired once at boot
// (internal/server registers the queue handler and hands the upload surfaces
// an enqueue function). The response says so twice: the settings are echoed
// back immediately, and `restart_pending` is true for as long as the stored
// configuration differs from what this process booted with. The two live
// settings — the save-scan window and the size ceiling — are read at the point
// of use and are never pending.
//
// ⚠ The scanner BINARY is still not admin-writable, and for the original
// reason: it is a path this server EXECUTES, so a writable field for it would
// turn an admin account into arbitrary command execution. A clamd ADDRESS is
// a different thing — a dial target, never executed — and is writable, with
// its shape validated at save time (antivirus.AddrSetting.Check). It does let
// an admin point scanning at an arbitrary TCP endpoint, which is worth stating
// plainly, but it is the same authority an admin already has when configuring
// a storage backend's endpoint.
package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/brf-tech/filex/backend/internal/antivirus"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/dbsetting"
	"github.com/brf-tech/filex/backend/internal/drafts"
	"github.com/brf-tech/filex/backend/internal/filecheck"
	"github.com/brf-tech/filex/backend/internal/recovery"
	"github.com/brf-tech/filex/backend/internal/share"
	"github.com/brf-tech/filex/backend/internal/srvtext"
	"github.com/brf-tech/filex/backend/internal/trash"
	"github.com/brf-tech/filex/backend/internal/versioning"
)

// Validation bounds for PATCH (frozen contract): retention 1-3650 days,
// keep_n 0-1000 (0 = unlimited / retention job off).
const (
	protRetentionMin = 1
	protRetentionMax = 3650
	protKeepNMin     = 0
	protKeepNMax     = 1000
)

// protectionIsInstanceWide is the refusal an admin of a tenant reads. Every
// value on this page is a single global row: switching antivirus off, or
// pointing clamd somewhere else, does it for every tenant on the instance —
// which is why the surface belongs to the platform operator and not to
// whoever happens to be an admin of one customer.
//
// ⚠ The READ is gated as well as the write, and not out of tidiness: the
// response carries the clamd address in force, the mode, and a live probe of
// whether that daemon answers. That is a map of an operator's internal
// infrastructure, handed to somebody who has no business acting on it.
const protectionIsInstanceWide = "protection settings apply to the whole instance and are managed by the platform operator"

// Protection handles GET/PATCH /api/admin/protection.
type Protection struct {
	Store db.Store
}

// NewProtection constructs the handler.
func NewProtection(store db.Store) *Protection { return &Protection{Store: store} }

// protectionResponse is the wire shape both verbs return.
type protectionResponse struct {
	TrashRetentionDays int `json:"trash_retention_days"`
	VersionsKeepN      int `json:"versions_keep_n"`
	// RecoveryDays is the protection period (internal/recovery), 0 off;
	// RecoveryDaysChoices the values PATCH takes.
	RecoveryDays        int   `json:"recovery_days"`
	RecoveryDaysChoices []int `json:"recovery_days_choices"`
	// The bounds PATCH enforces for the three numbers above and below,
	// shipped with the values (as the drafts and antivirus numbers' are) so
	// the form offers exactly the range the API takes. The page checked the
	// lower bounds itself and never the upper ones, so a value over the top
	// came back as the API's English (0.54 audit, B8).
	TrashRetentionDaysMin int `json:"trash_retention_days_min"`
	TrashRetentionDaysMax int `json:"trash_retention_days_max"`
	VersionsKeepNMin      int `json:"versions_keep_n_min"`
	VersionsKeepNMax      int `json:"versions_keep_n_max"`
	ShareMaxTTLDaysMin    int `json:"share_max_ttl_days_min"`
	ShareMaxTTLDaysMax    int `json:"share_max_ttl_days_max"`
	// ShareMaxTTLDays is the longest life a NEW share link may be given
	// (0 = no ceiling). SharesOverMaxTTL counts existing live links that
	// outlive it — information for the operator, not something this API
	// changes.
	ShareMaxTTLDays  int `json:"share_max_ttl_days"`
	SharesOverMaxTTL int `json:"shares_over_max_ttl"`
	// DraftsLimit is how many drafts (issue #71) one person may keep; the
	// bounds are shipped with it so the form renders the limits the API
	// enforces instead of a second copy that drifts.
	DraftsLimit    int                       `json:"drafts_limit"`
	DraftsLimitMin int                       `json:"drafts_limit_min"`
	DraftsLimitMax int                       `json:"drafts_limit_max"`
	Antivirus      protectionAntivirusStatus `json:"antivirus"`
	FileCheck      protectionFileCheck       `json:"file_check"`
}

// protectionFileCheck is the file check (internal/filecheck): its settings
// with their bounds, where the latest pass is, and what it found.
type protectionFileCheck struct {
	Enabled        bool `json:"enabled"`
	MBPerSecond    int  `json:"mb_per_second"`
	MBPerSecondMin int  `json:"mb_per_second_min"`
	MBPerSecondMax int  `json:"mb_per_second_max"`
	EveryDays      int  `json:"every_days"`
	EveryDaysMin   int  `json:"every_days_min"`
	EveryDaysMax   int  `json:"every_days_max"`

	// Running is a pass under way AND the switch on: one switched off keeps
	// its place, it does not run.
	Running    bool       `json:"running"`
	StartedAt  *time.Time `json:"started_at,omitempty"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
	Files      int64      `json:"files"`
	Bytes      int64      `json:"bytes"`
	Recorded   int64      `json:"recorded"`
	Unread     int64      `json:"unread"`
	Skipped    int64      `json:"skipped"`
	// LeftOut names the storages the pass left out: they did not answer.
	LeftOut []string `json:"left_out"`

	// DamagedTotal counts every finding; Damaged is the newest of them.
	DamagedTotal int                     `json:"damaged_total"`
	Damaged      []protectionDamagedFile `json:"damaged"`
}

type protectionDamagedFile struct {
	ID        int64     `json:"id"`
	StorageID int64     `json:"storage_id"`
	Storage   string    `json:"storage"`
	Path      string    `json:"path"`
	Name      string    `json:"name"`
	Size      int64     `json:"size"`
	Expected  string    `json:"expected"`
	Found     string    `json:"found"`
	FoundAt   time.Time `json:"found_at"`
	CheckedAt time.Time `json:"checked_at"`

	// Version is a kept version an administrator can restore: the newest one
	// with the digest the file should have, else the newest there is. Absent
	// when none is kept. filex never puts it back by itself.
	Version *protectionKeptVersion `json:"version,omitempty"`
}

type protectionKeptVersion struct {
	N         int       `json:"version_n"`
	CreatedAt time.Time `json:"created_at"`
	// Same: its recorded digest is the one the file should have.
	Same bool `json:"same"`
}

// keptVersionOf is the version to offer for a damaged file.
func (h *Protection) keptVersionOf(ctx context.Context, nodeID int64, expected string) (*protectionKeptVersion, error) {
	versions, err := h.Store.ListNodeVersions(ctx, nodeID)
	if err != nil {
		return nil, err
	}
	var best *protectionKeptVersion
	for _, v := range versions {
		c := &protectionKeptVersion{N: v.VersionN, CreatedAt: v.CreatedAt.UTC(), Same: expected != "" && v.SHA256 == expected}
		if best == nil || c.Same && !best.Same || c.Same == best.Same && c.N > best.N {
			best = c
		}
	}
	return best, nil
}

// protectionDamagedShown is how many findings one answer carries.
const protectionDamagedShown = 200

func (h *Protection) fileCheck(ctx context.Context) (protectionFileCheck, error) {
	st := filecheck.LoadState(ctx, h.Store)
	on := filecheck.EnabledSetting.Resolve(ctx, h.Store)
	out := protectionFileCheck{
		Enabled:        on,
		MBPerSecond:    filecheck.RateSetting.Resolve(ctx, h.Store),
		MBPerSecondMin: filecheck.RateSetting.Min,
		MBPerSecondMax: filecheck.RateSetting.Max,
		EveryDays:      filecheck.EveryDaysSetting.Resolve(ctx, h.Store),
		EveryDaysMin:   filecheck.EveryDaysSetting.Min,
		EveryDaysMax:   filecheck.EveryDaysSetting.Max,
		Running:        on && st.Running(),
		Files:          st.Files,
		Bytes:          st.Bytes,
		Recorded:       st.Recorded,
		Unread:         st.Unread,
		Skipped:        st.Skipped,
		LeftOut:        []string{},
		Damaged:        []protectionDamagedFile{},
	}
	if !st.StartedAt.IsZero() {
		out.StartedAt = &st.StartedAt
	}
	if !st.FinishedAt.IsZero() {
		out.FinishedAt = &st.FinishedAt
	}
	found, total, err := h.Store.ListFileDamage(ctx, protectionDamagedShown)
	if err != nil {
		return out, err
	}
	out.DamagedTotal = total
	if len(found) == 0 && len(st.Left) == 0 {
		return out, nil
	}
	names := map[int64]string{}
	storages, err := h.Store.ListStorages(ctx)
	if err != nil {
		return out, err
	}
	for _, s := range storages {
		names[s.ID] = s.Name
	}
	for _, id := range st.Left {
		if name := names[id]; name != "" { // "": deleted since
			out.LeftOut = append(out.LeftOut, name)
		}
	}
	for _, d := range found {
		kept, err := h.keptVersionOf(ctx, d.NodeID, d.Expected)
		if err != nil {
			return out, err
		}
		out.Damaged = append(out.Damaged, protectionDamagedFile{
			ID: d.NodeID, StorageID: d.StorageID, Storage: names[d.StorageID],
			Path: d.Path, Name: d.Name, Size: d.Size, Expected: d.Expected, Found: d.Found,
			FoundAt: time.Unix(d.FoundAt, 0).UTC(), CheckedAt: time.Unix(d.CheckedAt, 0).UTC(),
			Version: kept,
		})
	}
	return out, nil
}

type protectionAntivirusStatus struct {
	// ---- STATUS: what this process is doing right now ----

	// Enabled is scanning being both switched on AND reachable-in-principle
	// (a binary resolved, or a clamd address is configured and parses). It is
	// the badge on the page, and it is NOT the toggle — see ScanEnabled.
	Enabled bool `json:"enabled"`
	// Binary names what answers a scan: "clamscan", "clamdscan", or "clamd"
	// in daemon mode. Empty when unavailable.
	Binary string `json:"binary"`
	// Mode is the transport in force ("binary" | "daemon"), empty when
	// unavailable. Address is the clamd address in force, empty in binary
	// mode.
	Mode    string `json:"mode"`
	Address string `json:"address,omitempty"`
	// Reachable is a live probe — clamd PING/PONG in daemon mode, an
	// existence check on the executable in binary mode. Health carries the
	// reason when it is false.
	//
	// ⚠⚠ This field is the point of the daemon mode's admin surface. A
	// scanner that cannot reach clamd does not report files clean (Scan
	// returns an error and the queue op fails), but nothing on a page would
	// otherwise SAY so, and an operator would read the green Enabled badge as
	// "files are being scanned". Reachable is what makes an unreachable
	// daemon visible instead of merely non-fatal.
	Reachable bool   `json:"reachable"`
	Health    string `json:"health,omitempty"`
	// Version is clamd's VERSION reply in daemon mode (decoration; empty when
	// it could not be asked).
	Version string `json:"version,omitempty"`
	// RestartPending is true while the stored antivirus configuration differs
	// from the one this process wired itself with at boot.
	RestartPending bool `json:"restart_pending"`

	// ---- SETTINGS: what the settings table holds (writable) ----

	// ScanEnabled is the `antivirus.enabled` row — the toggle. Deferred to
	// the next restart, in both directions.
	ScanEnabled bool `json:"scan_enabled"`
	// ScanMode is the `antivirus.mode` row, ClamdAddr the
	// `antivirus.clamd_addr` row. Reported even when scanning is off, because
	// the form has to render the choice an admin made regardless of whether
	// it is in force.
	ScanMode  string `json:"scan_mode"`
	ClamdAddr string `json:"clamd_addr"`
	// Modes is the closed set the API accepts, shipped with the value so the
	// form cannot offer an option the API refuses — the same reason the
	// numeric settings below ship their bounds.
	Modes []string `json:"modes"`
	// SaveScanWindowMinutes is how long a save from the browser's text
	// editor waits before its antivirus scan is queued; repeat saves inside
	// the window are absorbed into that one scan. Writable (unlike the two
	// fields above), and takes effect without a restart.
	SaveScanWindowMinutes int `json:"save_scan_window_minutes"`
	// The bounds are shipped with the value so the admin UI can render the
	// same limits the API enforces instead of hard-coding a second copy that
	// drifts.
	SaveScanWindowMin int `json:"save_scan_window_min"`
	SaveScanWindowMax int `json:"save_scan_window_max"`
	// MaxScanMB is the largest file that will be scanned; bigger files are
	// skipped, not failed. Writable, and live — the next file scanned uses
	// the new value.
	MaxScanMB    int `json:"max_scan_mb"`
	MaxScanMBMin int `json:"max_scan_mb_min"`
	MaxScanMBMax int `json:"max_scan_mb_max"`
}

// Get returns the current protection settings + antivirus status.
func (h *Protection) Get(w http.ResponseWriter, r *http.Request) {
	if !requireSupertenant(w, r, protectionIsInstanceWide) {
		return
	}
	h.answer(w, r)
}

// protectionPatch is the PATCH body; pointer fields distinguish "absent"
// from zero values (keep_n 0 is a legal write meaning "unlimited").
type protectionPatch struct {
	TrashRetentionDays *int `json:"trash_retention_days"`
	VersionsKeepN      *int `json:"versions_keep_n"`
	ShareMaxTTLDays    *int `json:"share_max_ttl_days"`
	RecoveryDays       *int `json:"recovery_days"`
	// DraftsLimit is validated against drafts.LimitSetting and refused when
	// out of range, like the antivirus numbers below.
	DraftsLimit *int `json:"drafts_limit"`
	// The file check: the switch, and two numbers validated like the others.
	// All three reach a pass that is running.
	FileCheckEnabled     *bool `json:"file_check_enabled"`
	FileCheckMBPerSecond *int  `json:"file_check_mb_per_second"`
	FileCheckEveryDays   *int  `json:"file_check_every_days"`
	// AVSaveScanWindowMinutes is validated against antivirus.SaveWindowSetting
	// bounds and REFUSED when out of range, rather than being clamped: an
	// operator typing 5 must be told no while they are looking at the form.
	// (The read path clamps as a last resort — for rows written by hand, or
	// written before a bound changed — but a clamp nobody sees is how a
	// setting comes to mean something other than what the UI shows.)
	AVSaveScanWindowMinutes *int `json:"av_save_scan_window_minutes"`
	// AVMaxScanMB is validated the same way and for the same reason.
	AVMaxScanMB *int `json:"av_max_scan_mb"`
	// ⚠⚠ The three below are DEFERRED: they are stored immediately and take
	// effect at the next restart. The response's restart_pending stays true
	// for as long as that is so.
	AVEnabled   *bool   `json:"av_enabled"`
	AVMode      *string `json:"av_mode"`
	AVClamdAddr *string `json:"av_clamd_addr"`
}

// Patch updates one or both settings and echoes the fresh GET shape.
func (h *Protection) Patch(w http.ResponseWriter, r *http.Request) {
	if !requireSupertenant(w, r, protectionIsInstanceWide) {
		return
	}
	var req protectionPatch
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		// A number box sent empty or with a fraction lands here.
		writeJSON(w, http.StatusBadRequest, map[string]string{
			"error":   "bad json",
			"message": srvtext.Text(requestLang(r), "server.protection.whole_number", nil),
		})
		return
	}
	if req.TrashRetentionDays == nil && req.VersionsKeepN == nil && req.RecoveryDays == nil &&
		req.ShareMaxTTLDays == nil && req.DraftsLimit == nil && req.AVSaveScanWindowMinutes == nil &&
		req.AVMaxScanMB == nil && req.AVEnabled == nil && req.AVMode == nil &&
		req.AVClamdAddr == nil && req.FileCheckEnabled == nil &&
		req.FileCheckMBPerSecond == nil && req.FileCheckEveryDays == nil {
		// `{"trash_retention_days": null}` - an emptied number box - too.
		writeJSON(w, http.StatusBadRequest, map[string]string{
			"error":   "no fields to update",
			"message": srvtext.Text(requestLang(r), "server.protection.whole_number", nil),
		})
		return
	}
	// ⚠ Every refusal of a number is the server's sentence (`message`), with
	// the field and its bounds: the page shows it under the field and has no
	// range rule of its own.
	for _, b := range []struct {
		field    string
		v        *int
		min, max int
		spec     *dbsetting.IntSpec
	}{
		{"share_max_ttl_days", req.ShareMaxTTLDays, 0, share.MaxTTLDaysLimit, nil},
		{"trash_retention_days", req.TrashRetentionDays, protRetentionMin, protRetentionMax, nil},
		{"versions_keep_n", req.VersionsKeepN, protKeepNMin, protKeepNMax, nil},
		{"drafts_limit", req.DraftsLimit, drafts.LimitSetting.Min, drafts.LimitSetting.Max, &drafts.LimitSetting},
		{"file_check_mb_per_second", req.FileCheckMBPerSecond, filecheck.RateSetting.Min, filecheck.RateSetting.Max, &filecheck.RateSetting},
		{"file_check_every_days", req.FileCheckEveryDays, filecheck.EveryDaysSetting.Min, filecheck.EveryDaysSetting.Max, &filecheck.EveryDaysSetting},
		{"av_save_scan_window_minutes", req.AVSaveScanWindowMinutes, antivirus.SaveWindowSetting.Min, antivirus.SaveWindowSetting.Max, &antivirus.SaveWindowSetting},
		{"av_max_scan_mb", req.AVMaxScanMB, antivirus.MaxScanSetting.Min, antivirus.MaxScanSetting.Max, &antivirus.MaxScanSetting},
	} {
		if b.v == nil {
			continue
		}
		english := ""
		if b.spec != nil {
			if err := b.spec.Validate(*b.v); err != nil {
				english = err.Error()
			}
		} else if *b.v < b.min || *b.v > b.max {
			english = fmt.Sprintf("%s must be between %d and %d", b.field, b.min, b.max)
		}
		if english != "" {
			writeProtectionOutOfRange(w, r, b.field, english, b.min, b.max)
			return
		}
	}
	if v := req.RecoveryDays; v != nil {
		if err := recovery.Validate(*v); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{
				"error": err.Error(), "field": "recovery_days",
				"message": srvtext.Text(requestLang(r), "server.protection.recovery_choice", nil),
			})
			return
		}
	}
	// ⚠ Both are canonicalised HERE and the canonical text is what gets
	// stored, so the row can never hold a value this API's own read path would
	// then reject and quietly replace with a default.
	var avMode, avAddr string
	if v := req.AVMode; v != nil {
		c, err := antivirus.ModeSetting.Canonical(*v)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "av_mode " + err.Error()})
			return
		}
		avMode = c
	}
	if v := req.AVClamdAddr; v != nil {
		c, err := antivirus.AddrSetting.Canonical(*v)
		if err != nil {
			// ⚠ The package prefix belongs in a log line, not under a form
			// field: the person reading this typed the value two seconds ago
			// and needs the sentence, not the package that produced it.
			writeJSON(w, http.StatusBadRequest, map[string]string{
				"error": strings.TrimPrefix(err.Error(), "antivirus: ")})
			return
		}
		avAddr = c
	}
	// ⚠ Daemon mode with no address is refused as a PAIR, not field by
	// field: each half is individually legal, and the combination is a
	// scanner that is switched on and can reach nothing. Refusing it here is
	// the only place an operator finds out while still looking at the form.
	if req.AVMode != nil && avMode == antivirus.ModeDaemon {
		addr := avAddr
		if req.AVClamdAddr == nil {
			addr = antivirus.AddrSetting.Resolve(r.Context(), h.Store)
		}
		if addr == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{
				"error": "daemon mode needs a clamd address (host:port or a unix socket path)"})
			return
		}
	}
	if v := req.TrashRetentionDays; v != nil {
		if err := h.Store.UpsertSetting(r.Context(), trash.SettingKey, strconv.Itoa(*v)); err != nil {
			writeInternal(w, r, "Patch", err)
			return
		}
	}
	if v := req.VersionsKeepN; v != nil {
		if err := h.Store.UpsertSetting(r.Context(), versioning.SettingKeyKeepN, strconv.Itoa(*v)); err != nil {
			writeInternal(w, r, "Patch", err)
			return
		}
	}
	if v := req.RecoveryDays; v != nil {
		if err := recovery.Set(r.Context(), h.Store, *v); err != nil {
			writeInternal(w, r, "Patch", err)
			return
		}
	}
	if v := req.ShareMaxTTLDays; v != nil {
		if err := h.Store.UpsertSetting(r.Context(), share.SettingKeyMaxTTLDays, strconv.Itoa(*v)); err != nil {
			writeInternal(w, r, "Patch", err)
			return
		}
	}
	if v := req.DraftsLimit; v != nil {
		if err := h.Store.UpsertSetting(r.Context(), drafts.LimitSetting.Key, strconv.Itoa(*v)); err != nil {
			writeInternal(w, r, "Patch", err)
			return
		}
	}
	if v := req.FileCheckMBPerSecond; v != nil {
		if err := h.Store.UpsertSetting(r.Context(), filecheck.RateSetting.Key, strconv.Itoa(*v)); err != nil {
			writeInternal(w, r, "Patch", err)
			return
		}
	}
	if v := req.FileCheckEveryDays; v != nil {
		if err := h.Store.UpsertSetting(r.Context(), filecheck.EveryDaysSetting.Key, strconv.Itoa(*v)); err != nil {
			writeInternal(w, r, "Patch", err)
			return
		}
	}
	if v := req.FileCheckEnabled; v != nil {
		if err := h.Store.UpsertSetting(r.Context(), filecheck.EnabledSetting.Key, dbsetting.FormatBool(*v)); err != nil {
			writeInternal(w, r, "Patch", err)
			return
		}
	}
	if v := req.AVSaveScanWindowMinutes; v != nil {
		if err := h.Store.UpsertSetting(r.Context(), antivirus.SaveWindowSetting.Key, strconv.Itoa(*v)); err != nil {
			writeInternal(w, r, "Patch", err)
			return
		}
	}
	if v := req.AVMaxScanMB; v != nil {
		if err := h.Store.UpsertSetting(r.Context(), antivirus.MaxScanSetting.Key, strconv.Itoa(*v)); err != nil {
			writeInternal(w, r, "Patch", err)
			return
		}
	}
	if v := req.AVEnabled; v != nil {
		if err := h.Store.UpsertSetting(r.Context(), antivirus.EnabledSetting.Key, dbsetting.FormatBool(*v)); err != nil {
			writeInternal(w, r, "Patch", err)
			return
		}
	}
	if req.AVMode != nil {
		if err := h.Store.UpsertSetting(r.Context(), antivirus.ModeSetting.Key, avMode); err != nil {
			writeInternal(w, r, "Patch", err)
			return
		}
	}
	if req.AVClamdAddr != nil {
		if err := h.Store.UpsertSetting(r.Context(), antivirus.AddrSetting.Key, avAddr); err != nil {
			writeInternal(w, r, "Patch", err)
			return
		}
	}
	h.answer(w, r)
}

// answer writes the fresh GET shape. The list of damaged files that could not
// be read is an error, never an empty list: that would say every file is fine.
func (h *Protection) answer(w http.ResponseWriter, r *http.Request) {
	fc, err := h.fileCheck(r.Context())
	if err != nil {
		writeInternal(w, r, "Get", err)
		return
	}
	out := h.snapshot(r)
	out.FileCheck = fc
	writeJSON(w, http.StatusOK, out)
}

// snapshot assembles the response from the settings table + the live
// antivirus binary probe.
func (h *Protection) snapshot(r *http.Request) protectionResponse {
	ctx := r.Context()
	retention := trash.DefaultRetentionDays
	if v, err := h.Store.GetSetting(ctx, trash.SettingKey); err == nil && v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			retention = n
		}
	}
	keepN := 0
	if v, err := h.Store.GetSetting(ctx, versioning.SettingKeyKeepN); err == nil && v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			keepN = n
		}
	}
	shareSvc := share.NewService(h.Store)
	maxTTL := shareSvc.MaxTTLDays(ctx)
	over, _ := shareSvc.CountOverMaxTTL(ctx, time.Now())
	// ⚠ ONE resolution, shared with internal/capability and the scan
	// pipeline: the badge on this page cannot drift from what actually scans,
	// because there is nothing else for it to be derived from.
	avRes := antivirus.Resolve(ctx, h.Store)
	// The SETTINGS as saved, which is a different question from the status
	// above: a disabled scanner still has a mode and an address an admin
	// chose, and the form has to render them.
	avCfg := antivirus.Configured(ctx, h.Store)
	sc := antivirus.NewWithResolution(avRes)
	// Live probe. Costs a dial + PING in daemon mode, bounded to a few
	// seconds — an admin is watching this page render, and "clamd did not
	// answer" is the answer they came for.
	health := ""
	if err := sc.Health(ctx); err != nil {
		health = err.Error()
	}
	version := ""
	if health == "" {
		if v, verr := sc.Version(ctx); verr == nil {
			version = v
		}
	}
	return protectionResponse{
		TrashRetentionDays: retention,
		VersionsKeepN:      keepN,
		RecoveryDays:       recovery.Days(ctx, h.Store),
		ShareMaxTTLDays:    maxTTL,
		SharesOverMaxTTL:   over,
		DraftsLimit:        drafts.Limit(ctx, h.Store),
		DraftsLimitMin:     drafts.MinLimit,
		DraftsLimitMax:     drafts.MaxLimit,

		RecoveryDaysChoices:   recovery.Choices,
		TrashRetentionDaysMin: protRetentionMin,
		TrashRetentionDaysMax: protRetentionMax,
		VersionsKeepNMin:      protKeepNMin,
		VersionsKeepNMax:      protKeepNMax,
		ShareMaxTTLDaysMin:    0,
		ShareMaxTTLDaysMax:    share.MaxTTLDaysLimit,
		Antivirus: protectionAntivirusStatus{
			Enabled:               sc.Supports(),
			Binary:                sc.BinName(),
			Mode:                  sc.Mode(),
			Address:               sc.Address(),
			Reachable:             sc.Supports() && health == "",
			Health:                health,
			Version:               version,
			RestartPending:        antivirus.RestartPending(avRes),
			ScanEnabled:           avCfg.Enabled,
			ScanMode:              avCfg.Mode,
			ClamdAddr:             avCfg.Addr,
			Modes:                 antivirus.Modes,
			SaveScanWindowMinutes: antivirus.SaveWindowSetting.Resolve(ctx, h.Store),
			SaveScanWindowMin:     antivirus.MinSaveWindowMinutes,
			SaveScanWindowMax:     antivirus.MaxSaveWindowMinutes,
			MaxScanMB:             antivirus.MaxScanSetting.Resolve(ctx, h.Store),
			MaxScanMBMin:          antivirus.MinMaxScanMB,
			MaxScanMBMax:          antivirus.MaxMaxScanMB,
		},
	}
}

// writeProtectionOutOfRange refuses a number outside its bounds: `error`
// keeps the English a script has always read, `message` is the sentence in
// the reader's language, and `field` says which box it is about.
func writeProtectionOutOfRange(w http.ResponseWriter, r *http.Request, field, english string, min, max int) {
	said := srvtext.Text(requestLang(r), "server.protection.out_of_range",
		srvtext.Vars{"min": strconv.Itoa(min), "max": strconv.Itoa(max)})
	writeJSON(w, http.StatusBadRequest, map[string]string{
		"error":   english,
		"field":   field,
		"message": said,
	})
}
