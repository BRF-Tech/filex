package notify

import (
	"context"
	"encoding/json"
	"regexp"
	"strconv"

	"github.com/brf-tech/filex/backend/internal/model"
)

// Where a click on each event goes, when the emitter did not say: the one
// table (places), from the event and its facts.
//
//   - own is the row's own place - a file, a folder, a pane of the reader's
//     settings - which anybody who reads the row can open. It fills in a row
//     that carries no target: one written before its emitter set one.
//   - panel is the page of the administrators' panel the row is about. Only a
//     reader who can open that page gets it (ShowPanel).
//
// ⚠⚠ Both are worked out when the row is READ, so a row stored years ago is
// followed as well as a new one, and a page that moves moves for every row.
//
// ⚠ A new event is decided HERE. place_test.go reads the constants of event.go
// and fails for one that is in neither places nor placeless.

// The pages a panel target can name (model.TargetAdmin's ID). ⚠ A closed list,
// mirrored by ADMIN_PAGES in packages/core/src/lib/notificationTarget.ts, which
// says each one's address; web/tests/lib/notificationAdminPages.test.ts holds
// the two and the router together.
const (
	pageUpdates        = "updates"
	pageApp            = "app"             // record: the app's name
	pageStoragePlugins = "storage-plugins" // the Plugins page's storage tab
	pagePluginRequests = "plugin-requests" // record: the request
	pageStorages       = "storages"        // record: the storage
	pageStorageSpace   = "storage-space"
	pageReplica        = "replica"        // the files that failed
	pageReplicaReport  = "replica-report" // the same page's report
	pageQueue          = "queue"
	pageLoginSecurity  = "login-security"
	pageAuthProviders  = "auth-providers" // record: the provider
	pageBotProtection  = "bot-protection"
	pageProtection     = "protection"
	pageUsers          = "users"
	pageRoles          = "roles"
	pageEncryption     = "encryption" // record: the request
	pageRules          = "rules"      // record: the rule
	pageNotifications  = "notifications"
	pageMyTenant       = "my-tenant"
	pageTenants        = "tenants"
)

// panelReader is who a page is open to: the panel's own menu says the same
// (web/src/lib/adminNav.ts `only`).
type panelReader int

const (
	everyAdmin    panelReader = iota // each administrator, a tenant's too
	platformAdmin                    // about the instance: never a tenant's administrator
	tenantAdmin                      // a tenant's own administrator
	operatorAdmin                    // the platform operator of a multi-tenant install
)

var panelPages = map[string]panelReader{
	pageUpdates:        platformAdmin,
	pageApp:            platformAdmin,
	pageStoragePlugins: platformAdmin,
	pagePluginRequests: platformAdmin,
	pageStorages:       everyAdmin,
	pageStorageSpace:   everyAdmin,
	pageReplica:        platformAdmin,
	pageReplicaReport:  platformAdmin,
	pageQueue:          platformAdmin,
	pageLoginSecurity:  platformAdmin,
	pageAuthProviders:  platformAdmin,
	pageBotProtection:  platformAdmin,
	pageProtection:     platformAdmin,
	pageUsers:          everyAdmin,
	pageRoles:          everyAdmin,
	pageEncryption:     everyAdmin,
	pageRules:          everyAdmin,
	pageNotifications:  everyAdmin,
	pageMyTenant:       tenantAdmin,
	pageTenants:        operatorAdmin,
}

// opensPage reports whether the reader of bell b can open a panel page.
func (b Bell) opensPage(page string) bool {
	who, known := panelPages[page]
	if !known {
		return false
	}
	switch b {
	case AdminBell:
		return who == everyAdmin || who == platformAdmin
	case PlatformAdminBell:
		return who == everyAdmin || who == platformAdmin || who == operatorAdmin
	case TenantAdminBell:
		return who == everyAdmin || who == tenantAdmin
	}
	return false
}

// rowFacts is what a place is worked out from: the part of a row's meta that
// says what the row is about.
type rowFacts struct {
	Node        *NodeRef  `json:"node"`
	Share       *ShareRef `json:"share"`
	Kind        string    `json:"kind"`
	Plugin      string    `json:"plugin"`
	Provider    string    `json:"provider"`
	Source      string    `json:"source"`
	Quarantined bool      `json:"quarantined"`
	RequestID   int64     `json:"request_id"`
	RuleID      int64     `json:"rule_id"`
	StorageID   int64     `json:"storage_id"`

	// A digest's (digest.go).
	Count  int `json:"count"`
	Groups []struct {
		Storage   string `json:"storage"`
		Path      string `json:"path"`
		Encrypted bool   `json:"encrypted"`
		E2ERoot   string `json:"e2e_root"`
	} `json:"groups"`
	Other map[string]int `json:"other"`
	Item  *struct {
		Event string          `json:"event"`
		Meta  json.RawMessage `json:"meta"`
	} `json:"item"`
}

// factsOf reads a stored meta. A field of another type (an app's own fact may
// be called anything) reads as absent; the rest is kept.
func factsOf(meta json.RawMessage) rowFacts {
	var f rowFacts
	if len(meta) > 0 {
		_ = json.Unmarshal(meta, &f)
	}
	return f
}

// factsOfEvent is factsOf for an event that is not stored yet. Only the fields
// it reads are encoded: a replica report carries every failed path.
func factsOfEvent(e Event) rowFacts {
	some := e
	some.Meta, some.Target, some.Mail = map[string]any{}, nil, nil
	for _, k := range []string{"kind", "plugin", "provider", "source", "quarantined", "request_id", "rule_id",
		"storage_id", "count", "groups", "other", "item"} {
		if v, ok := e.Meta[k]; ok {
			some.Meta[k] = v
		}
	}
	raw, err := marshalMeta(some)
	if err != nil {
		return rowFacts{}
	}
	return factsOf(raw)
}

// subject is what a row is about: itself, or for a digest of one, that one.
func (f rowFacts) subject(event EventType) (EventType, rowFacts) {
	if event == EventNotificationDigest && f.Count == 1 && f.Item != nil &&
		f.Item.Event != "" && f.Item.Event != string(EventNotificationDigest) {
		return EventType(f.Item.Event), factsOf(f.Item.Meta)
	}
	return event, f
}

type place struct {
	own   func(f rowFacts) *Target
	panel func(f rowFacts) *Target
	// panelFirst: the page beats the row's own place for whoever can open it -
	// a request is answered there, not in the folder it is about.
	panelFirst bool
}

var places map[EventType]place

// placeless are the events with nowhere to go, each with why. ⚠ Empty, and
// meant to stay so: a ROW may still go nowhere (an app's notice that names no
// target, a save of a document that lives on the person's own computer), an
// event may not.
var placeless = map[EventType]string{}

func init() { // a digest's place reads the table: not an initialiser
	places = map[EventType]place{
		// ── routine file activity, and what happens to a file ──
		EventFileUploaded:     {own: itsFile},
		EventFileUpdated:      {own: itsFile},
		EventFileMoved:        {own: itsFile},
		EventFileUploadFailed: {own: itsParent},
		EventFileDeleted:      {own: itsParent},
		EventFileTrashed:      {own: itsTrash},
		EventFileInfected: {own: func(f rowFacts) *Target {
			if f.Quarantined {
				return itsTrash(f)
			}
			return itsFile(f)
		}},
		EventShareCreated: {own: func(f rowFacts) *Target {
			if f.Share != nil && f.Share.Token != "" {
				return ShareTarget(f.Share.Token)
			}
			return itsFile(f)
		}},
		EventShareDownloaded:  {own: itsFile},
		EventCommentAdded:     {own: itsFile},
		EventArchiveCreated:   {own: itsFile},
		EventArchiveExtracted: {own: itsFolder},
		EventDropReceived:     {own: itsFolder},

		// ── encryption ──
		EventE2EEscrowUsed:      {own: itsKind},
		EventE2EPasswordChanged: {own: itsKind},
		EventE2ERequestDecided:  {own: itsFolder},
		EventE2ERequestCreated: {own: itsFolder, panelFirst: true, panel: func(f rowFacts) *Target {
			return panelRecord(pageEncryption, id(f.RequestID))
		}},

		// ── rules ──
		EventRuleNotice:          {own: settings("rules")},
		EventRulePaused:          {own: settings("rules")},
		EventRuleApprovalDecided: {own: settings("rules")},
		EventRuleApprovalRequested: {own: itsFolder, panelFirst: true, panel: func(f rowFacts) *Target {
			return panelRecord(pageRules, id(f.RuleID))
		}},

		// ── the person's account ──
		EventDeviceConnected: {own: func(f rowFacts) *Target {
			if f.Source != "" && f.Source != model.TokenSourceDesktop {
				return SettingsTarget("api-keys")
			}
			return SettingsTarget("devices")
		}},
		EventTwoFactorReset: {own: settings("security")},

		// ── an app speaking ──
		// ⚠ No panel page, on purpose: the words are a third party's, and a
		// click on them must not walk an administrator to the page where that
		// app is given permissions. A notice that names no target opens
		// nothing (docs/APP-PLUGINS-API.md).
		EventPluginNotice: {own: itsFile},

		// ── apps, plugins and filex itself ──
		EventAppUpdated:             {panel: itsApp},
		EventAppUpdateAvailable:     {panel: itsApp},
		EventAppUpdateNeedsApproval: {panel: itsApp},
		EventAppUpdateFailed:        {panel: itsApp},
		EventPluginUpdateAvailable:  {panel: page(pageStoragePlugins)},
		EventPluginRequested: {panel: func(f rowFacts) *Target {
			return panelRecord(pagePluginRequests, id(f.RequestID))
		}},
		EventUpdateAvailable: {panel: page(pageUpdates)},
		EventUpdateApplied:   {panel: page(pageUpdates)},

		// ── storage ──
		EventReplicaFail:          {panel: page(pageReplica)},
		EventReplicaFailSpike:     {panel: page(pageReplica)},
		EventReplicaReconcileDone: {panel: page(pageReplicaReport)},
		EventReplicaStatusReport:  {panel: page(pageReplicaReport)},
		EventPrimaryReadFail:      {panel: itsStorage(pageReplica)},
		EventQuotaNearFull:        {panel: itsStorage(pageStorageSpace)},
		EventQuotaFull:            {panel: itsStorage(pageStorageSpace)},
		EventDiskFull:             {panel: page(pageStorageSpace)},
		EventFileDamaged:          {own: itsFile, panel: page(pageProtection)},
		EventQueueStuck:           {panel: page(pageQueue)},

		// ── signing in, people, tenants ──
		EventAuthFailSpike: {panel: page(pageLoginSecurity)},
		EventAuthProviderDown: {panel: func(f rowFacts) *Target {
			return panelRecord(pageAuthProviders, f.Provider)
		}},
		EventCaptchaFallback:            {panel: page(pageBotProtection)},
		EventCaptchaMisconfigured:       {panel: page(pageBotProtection)},
		EventLDAPLegacyAccountElsewhere: {panel: page(pageUsers)},
		EventPermissionGaps:             {panel: page(pageRoles)},
		EventTenantDomainSuspended:      {panel: page(pageMyTenant)},
		EventTenantDomainRestored:       {panel: page(pageMyTenant)},

		// ── the notifications themselves ──
		EventAdminTest:          {own: settings("notifications"), panel: page(pageNotifications), panelFirst: true},
		EventNotificationDigest: {own: digestPlace, panel: digestPanel, panelFirst: true},
	}
}

// placeOf is the row's own place; nil when its facts name none. ⚠ A file or a
// folder comes without its storage's name: hydrate and resolveTarget put it on.
func placeOf(event EventType, f rowFacts) *Target {
	event, f = f.subject(event)
	if p, ok := places[event]; ok && p.own != nil {
		return p.own(f)
	}
	return nil
}

// panelPlace is the page of the administrators' panel an event is about; nil
// when it is about none.
func panelPlace(event EventType, f rowFacts) *Target {
	event, f = f.subject(event)
	if p, ok := places[event]; ok && p.panel != nil {
		return p.panel(f)
	}
	return nil
}

// hydrate fills in where row n goes: Target, its own place, and Panel, the
// panel page that is better for a reader who can open it. names remembers the
// storages' names over one read.
func (s *service) hydrate(ctx context.Context, n *model.Notification, names map[int64]string) {
	n.HydrateTarget()
	f := factsOf(n.MetaJSON)
	event, subject := f.subject(EventType(n.Event))
	if n.Target == nil {
		n.Target = s.withStorage(ctx, placeOf(event, subject), subject.Node, names)
	}
	n.Panel = panelPlace(event, subject)
	if n.Target != nil && !places[event].panelFirst {
		n.Panel = nil
	}
}

// withStorage names the storage of a file's or folder's place; nil when it
// cannot be named, as resolveTarget refuses half an address.
func (s *service) withStorage(ctx context.Context, t *Target, nd *NodeRef, names map[int64]string) *Target {
	if t == nil || t.Storage != "" {
		return t
	}
	switch t.Kind {
	case TargetFile, TargetDir, TargetTrash:
	default:
		return t
	}
	if nd != nil && nd.StorageID != 0 {
		name, seen := names[nd.StorageID]
		if !seen && s.store != nil {
			if st, err := s.store.GetStorage(ctx, nd.StorageID); err == nil && st != nil {
				name = st.Name
			}
			names[nd.StorageID] = name
		}
		t.Storage = name
	}
	if t.Storage == "" {
		if t.Kind == TargetTrash {
			return &Target{Kind: TargetTrash}
		}
		return nil
	}
	return t
}

// ShowPanel gives the rows the panel pages their reader can open, in place of
// what the row opens for everybody else. For a client that knows the kind.
func ShowPanel(b Bell, rows []*model.Notification) {
	for _, n := range rows {
		if n == nil || n.Panel == nil {
			continue
		}
		n.Target = targetFor(b, n)
		opens := Opens(n.Target)
		n.Opens = &opens
	}
}

// targetFor is where row n goes for the reader of bell b.
func targetFor(b Bell, n *model.Notification) *Target {
	t := n.Panel
	if t != nil && t.ID == pageMyTenant && b.opensPage(pageTenants) {
		// The platform's own tenant is one of the operator's list.
		t = page(pageTenants)(rowFacts{})
	}
	if t != nil && b.opensPage(t.ID) {
		return t
	}
	return n.Target
}

// ── the parts of a place ────────────────────────────────────────────────

func itsFile(f rowFacts) *Target {
	if f.Node == nil || cleanTargetPath(f.Node.Path) == "" {
		return nil
	}
	return FileTarget(f.Node.Path)
}

func itsParent(f rowFacts) *Target {
	if itsFile(f) == nil {
		return nil
	}
	return ParentDirTarget(f.Node.Path)
}

func itsTrash(f rowFacts) *Target {
	if itsFile(f) == nil {
		return nil
	}
	return TrashTarget(f.Node.Path)
}

// itsFolder is the folder the node is; the top of a storage has no path.
func itsFolder(f rowFacts) *Target {
	if f.Node == nil {
		return nil
	}
	return DirTarget(f.Node.Path)
}

// itsKind is an encrypted folder, or a single encrypted file (meta.kind).
func itsKind(f rowFacts) *Target {
	if f.Kind == "file" {
		return itsFile(f)
	}
	return itsFolder(f)
}

func settings(pane string) func(rowFacts) *Target {
	return func(rowFacts) *Target { return SettingsTarget(pane) }
}

func page(name string) func(rowFacts) *Target {
	return func(rowFacts) *Target { return &Target{Kind: TargetAdmin, ID: name} }
}

func itsApp(f rowFacts) *Target { return panelRecord(pageApp, f.Plugin) }

// itsStorage is the storage the alarm is about, or the page otherwise where it
// names none.
func itsStorage(otherwise string) func(rowFacts) *Target {
	return func(f rowFacts) *Target {
		st := f.StorageID
		if st == 0 && f.Node != nil {
			st = f.Node.StorageID
		}
		if st == 0 {
			return page(otherwise)(f)
		}
		return panelRecord(pageStorages, id(st))
	}
}

// panelRecordRe is what a record may look like: one segment of an address that
// means nothing to it - no slash, no leading dot.
var panelRecordRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._@-]{0,127}$`)

// panelRecord is a page with what to open on it; the page alone when the
// record is not one an address can carry.
func panelRecord(name, record string) *Target {
	t := &Target{Kind: TargetAdmin, ID: name}
	if panelRecordRe.MatchString(record) {
		t.Record = record
	}
	return t
}

func id(n int64) string {
	if n <= 0 {
		return ""
	}
	return strconv.FormatInt(n, 10)
}

// ── a digest of several ─────────────────────────────────────────────────

// digestPlace is where a digest of several rows goes: the folder most of them
// are about (the groups come most changed first), else the encrypted folder it
// is all in: its own top, which has a name, not the ciphertext below. A digest that names no folder goes where its
// rows would, when that is one place; else to the reader's own notification
// settings, where what is held and for how long is decided.
func digestPlace(f rowFacts) *Target {
	for _, g := range f.Groups {
		if g.Storage != "" && !g.Encrypted {
			return &Target{Kind: TargetDir, Storage: g.Storage, Path: cleanTargetPath(g.Path)}
		}
	}
	for _, g := range f.Groups {
		if g.Storage != "" && g.E2ERoot != "" {
			return &Target{Kind: TargetDir, Storage: g.Storage, Path: cleanTargetPath(g.E2ERoot)}
		}
	}
	if one := sameFor(f.Other, func(p place) *Target {
		if p.own == nil {
			return nil
		}
		return p.own(rowFacts{})
	}); one != nil && one.Kind == TargetSettings {
		return one
	}
	return SettingsTarget("notifications")
}

// digestPanel is the panel page of a digest that names no folder and carries
// administrator alerts: the page they are all about, or the notification
// history that lists them.
func digestPanel(f rowFacts) *Target {
	if len(f.Groups) > 0 {
		return nil
	}
	pageOf := func(p place) *Target {
		if p.panel == nil {
			return nil
		}
		return p.panel(rowFacts{})
	}
	if one := sameFor(f.Other, pageOf); one != nil {
		return one
	}
	for event := range f.Other {
		if pageOf(places[EventType(event)]) != nil {
			return page(pageNotifications)(f)
		}
	}
	return nil
}

// sameFor is the place every event of a digest's counts has, by of; nil when
// they differ or one has none.
func sameFor(counts map[string]int, of func(place) *Target) *Target {
	var one *Target
	for event := range counts {
		t := of(places[EventType(event)])
		if t == nil || (one != nil && *one != *t) {
			return nil
		}
		one = t
	}
	return one
}
