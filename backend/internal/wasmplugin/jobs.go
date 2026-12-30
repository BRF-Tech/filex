package wasmplugin

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/brf-tech/filex/backend/internal/apierr"
	"github.com/brf-tech/filex/backend/internal/assoc"
	"github.com/brf-tech/filex/backend/internal/confine"
	"github.com/brf-tech/filex/backend/internal/enginebin"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/ops"
	"github.com/brf-tech/filex/backend/internal/srvtext"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/writegate"
	"github.com/brf-tech/filex/backend/pkg/pluginkit/wire"
)

// ── Actions for a caller, jobs, and the ops runner ─────────────────────

// ActionRow is one menu entry as GET /api/files/plugins/actions returns it.
type ActionRow struct {
	Plugin  string       `json:"plugin"`
	ID      string       `json:"id"`
	Key     string       `json:"key"`
	Label   wire.Text    `json:"label"`
	Icon    string       `json:"icon,omitempty"`
	Applies wire.Applies `json:"applies"`
	View    string       `json:"view,omitempty"`
	// ViewPlacement is the declared placement of View (modal | page), so
	// the menu knows whether to open a dialog or a new tab.
	ViewPlacement string    `json:"view_placement,omitempty"`
	Confirm       wire.Text `json:"confirm,omitempty"`
	MinRole       string    `json:"min_role,omitempty"`
	Danger        bool      `json:"danger,omitempty"`
	OutputMode    string    `json:"output_mode"`
	// OutputElsewhere: the result may go into a folder the person chooses
	// (manifest output.elsewhere), so the action is offered on a read-only
	// storage too — its screen asks where the result should go.
	OutputElsewhere bool `json:"output_elsewhere,omitempty"`
	// ReadOnlyOK is the server's answer to "does the menu offer this action
	// on a file of a read-only storage?" (OffersOnReadOnly): the same rule
	// the run applies (handlers authorise), sent with the row so the menu
	// shows exactly what a click would be let do. Always sent.
	ReadOnlyOK bool `json:"read_only_ok"`
	// Gated is what the action WOULD also be offered on once a requirement
	// the server lacks is met — the extensions LibreOffice would add to the
	// signing app's "Sign…", say. Sent to administrators only: the owner's
	// rule for anything that depends on how the server is set up is "greyed
	// with the reason for an administrator, not shown to anybody else", so
	// the explorer draws each as a disabled row that says what is missing.
	Gated []GatedRule `json:"gated,omitempty"`
	// UI: the action opens the app's own interface (its view has a `ui`
	// file) — the explorer draws the frame; nothing is queued.
	UI *UIRef `json:"ui,omitempty"`
	// Requires is the app's user permission the action needs
	// (app.<app>.<id>, perm/app.go), empty for none; RequiresDefault is who
	// holds it until decided. The list handler drops what the caller does
	// not hold, so the menu never offers what the run would refuse.
	Requires        string `json:"requires,omitempty"`
	RequiresDefault string `json:"-"`
}

// OffersOnReadOnly reports whether an action may be STARTED from the menu on
// a file of a read-only storage: it writes nothing there (its manifest
// output is neither `sibling` nor `version`, and its rule is not `writable`),
// or it opens a screen whose result may go into a folder the person chooses
// (`view` + `output.elsewhere`), which then asks where.
//
// ⚠⚠ ONE rule for the menu and the run. The run (handlers authorise, a menu
// click with no params) refuses exactly what this answers false for, and the
// action list carries the answer (ActionRow.ReadOnlyOK) — the explorer used to
// rebuild it from `output_mode` and `output_elsewhere` and offered every
// "elsewhere" action, including one with no screen, which the run then
// refused with 409 read_only.
func OffersOnReadOnly(a *wire.Action, applies wire.Applies) bool {
	if a == nil {
		return true
	}
	writes := a.Output.Mode == "sibling" || a.Output.Mode == "version" || applies.Writable
	return !writes || (a.View != "" && a.Output.Elsewhere)
}

// UIRef is how a client opens an app's own interface.
type UIRef struct {
	// URL is the interface file's address: relative to the server's root
	// (`/_appui/<app>/<sha16>/<file>`, joined with the client's API base),
	// or absolute when interfaces have an origin of their own.
	URL string `json:"url"`
	// Grants are what the app was granted — what its bridge calls may do.
	Grants []string `json:"grants"`
	// Engine: the app has a module (engine.call and job.submit answer).
	Engine bool `json:"engine"`
	// Version is the app's version (the "updated" note compares it).
	Version string `json:"version"`
	// EditorLang is the language the administrator fixed for document
	// editors (filex 0.57, #214: External services → ONLYOFFICE → Editor
	// language, FILEX_ONLYOFFICE_LANG), "" while each person's own language
	// decides. Set per request by the list's handler; the interface is told
	// it as `session.editor_lang`.
	EditorLang string `json:"editor_lang,omitempty"`
}

// GatedRule is one "offered once X is there" part of an action's rule.
type GatedRule struct {
	Ext   []string `json:"ext,omitempty"`
	Needs Need     `json:"needs"`
}

// Need is a requirement the server does not meet: `kind` says which sort
// ("engine" today), `id` the machine's word, `name` the one a person reads.
type Need struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
	Name string `json:"name"`
}

// ViewRow is one non-modal view (inspector/home) the explorer may offer.
type ViewRow struct {
	Plugin    string       `json:"plugin"`
	ID        string       `json:"id"`
	Placement string       `json:"placement"`
	Label     wire.Text    `json:"label"`
	Icon      string       `json:"icon,omitempty"`
	Applies   wire.Applies `json:"applies"`
	// UI: the view is the app's own interface.
	UI *UIRef `json:"ui,omitempty"`
	// Requires is the app's user permission the view needs
	// (app.<app>.<id>), empty for none. The list handler drops what the
	// caller does not hold.
	Requires        string `json:"requires,omitempty"`
	RequiresDefault string `json:"-"`
}

// ActionsAnswer is the whole list for one caller.
type ActionsAnswer struct {
	Actions []ActionRow `json:"actions"`
	Views   []ViewRow   `json:"views"`
	// OpenRules are the administrator's rules for which handler opens a kind
	// of file (internal/assoc, capability open), by kind: the order handlers
	// are offered in and the ones switched off. A kind without a rule keeps
	// the default order - the apps' viewers, then filex's own. The explorer
	// applies them exactly as assoc.Apply does (packages/core lib/appViewer).
	OpenRules map[string]assoc.Rule `json:"open_rules,omitempty"`
}

// ActionsFor lists what the caller may see: running plugins, enabled
// actions, admin-only ones only for admins.
func (r *Registry) ActionsFor(ctx context.Context, isAdmin bool) (*ActionsAnswer, error) {
	out := &ActionsAnswer{Actions: []ActionRow{}, Views: []ViewRow{}}
	for _, p := range r.All() {
		if state, _ := p.State(); state != StateRunning {
			continue
		}
		effs, err := r.effectiveActions(ctx, p)
		if err != nil {
			return nil, err
		}
		for _, e := range effs {
			if !e.Enabled || (e.AdminOnly && !isAdmin) || e.Action.Hidden {
				continue
			}
			row := ActionRow{
				Plugin: p.Row.Name, ID: e.Action.ID, Key: "plugin:" + p.Row.Name + "/" + e.Action.ID,
				Label: e.Action.Label, Icon: e.Action.Icon, Applies: e.Applies, View: e.Action.View,
				Confirm: e.Action.Confirm, MinRole: e.Action.MinRole, Danger: e.Action.Danger,
				OutputMode: e.Action.Output.Mode, OutputElsewhere: e.Action.Output.Elsewhere,
				ReadOnlyOK: OffersOnReadOnly(e.Action, e.Applies),
			}
			if isAdmin {
				row.Gated = e.Gated
			}
			if e.Action.Requires != "" {
				if up, ok := p.Manifest.UserPermission(e.Action.Requires); ok {
					row.Requires = AppPermKey(p.Row.Name, up.ID)
					row.RequiresDefault = up.Default
				}
			}
			if v, ok := p.Manifest.View(e.Action.View); ok {
				row.ViewPlacement = v.Placement
				row.UI = r.uiRef(p, v)
			}
			out.Actions = append(out.Actions, row)
		}
		for _, v := range p.Manifest.Views {
			if v.Placement == "modal" || v.Placement == "page" {
				continue
			}
			row := ViewRow{Plugin: p.Row.Name, ID: v.ID, Placement: v.Placement, Label: v.Label, Icon: p.Manifest.Icon, Applies: v.Applies, UI: r.uiRef(p, &v)}
			if v.Requires != "" {
				if up, ok := p.Manifest.UserPermission(v.Requires); ok {
					row.Requires = AppPermKey(p.Row.Name, up.ID)
					row.RequiresDefault = up.Default
				}
			}
			out.Views = append(out.Views, row)
		}
	}
	return out, nil
}

// uiRef is how a client opens view v of p, when v is the app's interface.
func (r *Registry) uiRef(p *Installed, v *wire.View) *UIRef {
	if v == nil || v.UI == "" {
		return nil
	}
	b := p.UI()
	if b == nil {
		return nil
	}
	return &UIRef{
		URL:     r.uiOrigin() + UIPrefix + p.Row.Name + "/" + b.short + "/" + v.UI,
		Grants:  permStrings(p.Perms),
		Engine:  p.HasModule(),
		Version: p.Row.Version,
	}
}

// ResolveAction finds a running plugin's enabled action for a run request.
// isAdmin gates admin-only actions. The error is a *CallError with
// CodeUnsupported (not running / disabled) or CodeRefused (admin only).
func (r *Registry) ResolveAction(ctx context.Context, plugin, action string, isAdmin bool) (*Installed, *wire.Action, wire.Applies, error) {
	p, ok := r.ByName(plugin)
	if !ok {
		return nil, nil, wire.Applies{}, &CallError{Code: CodeUnsupported, Message: "no such plugin"}
	}
	if state, serr := p.State(); state != StateRunning {
		return nil, nil, wire.Applies{}, &CallError{Code: CodeUnsupported, Message: "plugin is not running: " + serr}
	}
	effs, err := r.effectiveActions(ctx, p)
	if err != nil {
		return nil, nil, wire.Applies{}, err
	}
	for _, e := range effs {
		if e.Action.ID != action {
			continue
		}
		if !e.Enabled {
			return nil, nil, wire.Applies{}, &CallError{Code: CodeUnsupported, Message: "action is disabled by the administrator"}
		}
		if e.AdminOnly && !isAdmin {
			return nil, nil, wire.Applies{}, &CallError{Code: CodeRefused, Message: "action is restricted to administrators"}
		}
		return p, e.Action, e.Applies, nil
	}
	return nil, nil, wire.Applies{}, &CallError{Code: CodeUnsupported, Message: "no such action"}
}

// PersonalStateKeys is the view of a file's state keys (`<plugin>:<key>`)
// that ONE person gets: a personal key `<key>@<id>` (wire.PersonalState) is
// that person's own and reads `<key>@me`; anybody else's is left out, so a
// listing never says who else has something to do on the file. Other keys
// pass as they are. The listing (app badges) and the run check (authorise)
// both read the state through this, so the menu and the server agree.
func PersonalStateKeys(keys []string, userID int64) []string {
	out := keys[:0:0]
	for _, k := range keys {
		at := strings.LastIndexByte(k, '@')
		if at < 0 || at == len(k)-1 || !allDigits(k[at+1:]) {
			out = append(out, k)
			continue
		}
		if userID > 0 && k[at+1:] == strconv.FormatInt(userID, 10) {
			out = append(out, k[:at]+wire.PersonalStateSuffix)
		}
	}
	return out
}

func allDigits(s string) bool {
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return s != ""
}

// NewJobID mints the random token pending_ops.dest carries.
func NewJobID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// OutputSink lands a finished output on a storage with filex's own
// bookkeeping (kind guard, version snapshot on overwrite, node row, index,
// thumbnail, write hook, change frame). Implemented by the HTTP layer, which
// owns those services; the registry only decides WHAT to write WHERE.
type OutputSink interface {
	// CommitSibling writes a NEW file next to the first input, taking a
	// unique name when the preferred one is taken. Returns the final path.
	CommitSibling(ctx context.Context, storageID int64, dir, name string, r io.Reader, size int64, actor *int64) (string, error)
	// CommitVersion overwrites rel in place (the previous bytes become a
	// version when versioning is on).
	CommitVersion(ctx context.Context, storageID int64, rel string, r io.Reader, size int64, actor *int64) error
}

// Cataloguer records in the catalogue a file the STORAGE has and the
// catalogue has not seen yet, with the same bookkeeping a write through filex
// gets (node row, parent rows, index, thumbnail), and answers its node.
//
// The output sink implements it (handlers.AppPlugins, through protocolsync);
// it is a separate interface so a sink that does not — every test double of
// OutputSink — leaves share_create exactly as strict as it was.
type Cataloguer interface {
	Catalogue(ctx context.Context, storageID int64, rel string) (*model.Node, error)
}

// catalogueInput is share_create's answer to "the job's own input has no
// node" (see hfShareCreate). nil when there is nothing to catalogue with or
// the storage does not have the file either — the caller then answers "no
// such file", as it always did.
func (r *Registry) catalogueInput(ctx context.Context, p *Installed, storageID int64, rel string) *model.Node {
	c, ok := r.sink.(Cataloguer)
	if !ok {
		return nil
	}
	n, err := c.Catalogue(ctx, storageID, rel)
	if err != nil || n == nil {
		if err != nil {
			p.log("warn", "the document "+rel+" is not in the catalogue and could not be added: "+err.Error())
		}
		return nil
	}
	p.log("info", "catalogued "+rel+", which the storage had and the catalogue had not seen yet")
	return n
}

// JobOutput is one committed output, as the ops row reports it.
type JobOutput struct {
	Path string `json:"path"`
	// Open marks the output the finished job sends its person to, and the
	// app's own screen to start there (openAfter). At most one output of a
	// job carries it; kept in the job row's outputs, so no column of its own.
	Open *JobOpen `json:"open,omitempty"`
}

// JobOpen is the screen a finished job asked for on one of its outputs: an
// action or a view of the app that ran it, or neither (just open the file).
type JobOpen struct {
	Action string `json:"action,omitempty"`
	View   string `json:"view,omitempty"`
}

// openAfter reads a finished job's `surface.open` (ActionRunOutput.Surface,
// the only part of a job result's surface the host acts on) and marks the
// committed output it names. It answers why it dropped the request, or "".
//
// ⚠⚠ Why a job and not only a screen may say "go there". A screen's `open`
// can name a file that already exists; a job's result is a file that did not
// exist when the screen was drawn, and only the host knows the name it was
// committed under (a free name beside the source, another storage). The
// signing app's "Convert to PDF" queued a conversion and its page then sat on
// "the job is queued" for good: nothing said when the PDF landed, and the
// person had to find it and ask for signatures again (filex #78).
//
// The path is the app's own REF for one of its outputs (`file_create`'s
// answer), or empty for the first one. Nothing else: a job may send its
// person to a file it produced for them, never to any other, so a path that
// is not one of this job's outputs is dropped. The screen it names is
// checked like a screen's `open` (CheckOpen): this app's own, not both.
func openAfter(p *Installed, out *wire.ActionRunOutput, committed []JobOutput) string {
	if out == nil || out.Surface == nil || out.Surface.Open == nil {
		return ""
	}
	o := out.Surface.Open
	if err := CheckOpen(p, &wire.Surface{Open: o}); err != nil {
		return err.Error()
	}
	at := -1
	if ref := strings.TrimSpace(o.Path); ref == "" {
		at = 0
	} else {
		for i, w := range out.Outputs {
			if w.Ref == ref {
				at = i
				break
			}
		}
	}
	if at < 0 || at >= len(committed) {
		return "open names " + o.Path + ", which is not a file this job produced"
	}
	committed[at].Open = &JobOpen{Action: o.Action, View: o.View}
	return ""
}

// ── ops integration ────────────────────────────────────────────────────

// RunPluginAction is what the ops worker calls for an OpPluginAction row.
// op.Dest carries the job id. Progress is fed to live so the tray can draw
// a bar; the job row records status, message and outputs.
func (r *Registry) RunPluginAction(ctx context.Context, op *ops.Op, live func(done, total int64)) error {
	job, err := r.opts.Store.GetAppPluginJob(ctx, op.Dest)
	if err != nil || job == nil {
		return errors.New("app-plugins: job row missing for op")
	}
	if job.Status == model.AppPluginJobOK {
		// It is done: the server that ran it did not get to say so on the
		// queue's row. Run again it would write every output a second time.
		return nil
	}
	if job.Status == model.AppPluginJobRunning && len(outputsOf(job)) > 0 {
		// A killed server left it between two of its outputs.
		now := time.Now()
		job.Status, job.Error, job.FinishedAt = model.AppPluginJobFailed, msgJobRestarted, &now
		_ = r.opts.Store.UpdateAppPluginJob(context.WithoutCancel(ctx), job)
		return errors.New(job.Error)
	}
	job.Status = model.AppPluginJobRunning
	_ = r.opts.Store.UpdateAppPluginJob(ctx, job)

	outputs, msg, err := r.runJob(ctx, job, live)
	stopping := err != nil && ops.Stopping(ctx)
	written := errors.As(err, new(writtenError))
	if stopping && !written {
		// Nobody cancelled it, and it has written nothing: the server is
		// stopping, and the queue runs the job again at the next start. A
		// Cancel that comes from here on is told to JobEnded.
		job.Status = model.AppPluginJobPending
		_ = r.opts.Store.UpdateAppPluginJob(context.WithoutCancel(ctx), job)
		return err
	}
	now := time.Now()
	job.FinishedAt = &now
	job.Message = msg
	if err != nil {
		switch {
		case stopping && errors.Is(err, ops.ErrOutOfTime):
			job.Status = model.AppPluginJobFailed
			job.Error = msgJobRestarted
		case ctx.Err() != nil && !stopping:
			job.Status = model.AppPluginJobCancelled
			job.Error = msgJobCancelled
		default:
			job.Status = model.AppPluginJobFailed
			job.Error = userMessage(err)
		}
		_ = r.opts.Store.UpdateAppPluginJob(context.WithoutCancel(ctx), job)
		if stopping {
			// Run again it would write those outputs a second time.
			return ops.Ended(errors.New(job.Error))
		}
		return errors.New(job.Error)
	}
	job.Status = model.AppPluginJobOK
	job.OutputsJSON = jsonOf(outputs)
	_ = r.opts.Store.UpdateAppPluginJob(context.WithoutCancel(ctx), job)
	return nil
}

// outputsOf is what a job's row says it has written.
func outputsOf(job *model.AppPluginJob) []JobOutput {
	var outs []JobOutput
	_ = json.Unmarshal([]byte(job.OutputsJSON), &outs)
	return outs
}

// writtenError is why a job ended after it had written some of its outputs:
// it is never run again from the beginning.
type writtenError struct{ error }

func (e writtenError) Unwrap() error { return e.error }

// JobEnded is ops.EndNotice: the queue ended the job without running it to its
// end, and its own row says so too.
func (r *Registry) JobEnded(ctx context.Context, op *ops.Op) {
	job, err := r.opts.Store.GetAppPluginJob(ctx, op.Dest)
	if err != nil || job == nil {
		return
	}
	switch {
	case job.Status == model.AppPluginJobPending, job.Status == model.AppPluginJobRunning:
	case op.Status == ops.StatusCancelled && job.Status == model.AppPluginJobFailed && job.Error == msgJobRestarted:
		// The Cancel came as the stop's time ran out.
	default:
		return
	}
	now := time.Now()
	job.FinishedAt = &now
	job.Status, job.Error = model.AppPluginJobCancelled, msgJobCancelled
	if op.Status == ops.StatusFailed {
		job.Status, job.Error = model.AppPluginJobFailed, clip(op.Error, 500)
	}
	if err := r.opts.Store.UpdateAppPluginJob(ctx, job); err != nil {
		r.log.Warn("app-plugins: end a job the queue ended", "job", job.ID, "err", err.Error())
	}
}

// defaultOutputGrace is how long a stopping server goes on writing the outputs
// of a job that has done its work (ops.Outlast).
const defaultOutputGrace = 4 * time.Second

// SetOutputGrace sets that time. It has to end before the queue stops waiting
// for the job (ops.SetFinishGrace), or the job cannot say how it ended.
func (r *Registry) SetOutputGrace(d time.Duration) { r.outputGrace = d }

// The host's own words for a failed job. They are also what
// classifyJobError reads back, so the two cannot drift apart.
const (
	msgJobTimeout       = "the plugin ran out of time"
	msgJobOOM           = "the plugin ran out of memory"
	msgJobTrap          = "the plugin crashed"
	msgJobPluginRemoved = "plugin was removed"
	msgJobActionRemoved = "action no longer exists"
	msgJobCancelled     = "cancelled"
	msgJobRestarted     = "the server restarted before every result was written"
)

// engineMissingMessage is the host's answer to an engine call on a host that
// has no such binary. An app usually passes it on as its own error, so
// classifyJobError finds it anywhere in the job's text.
func engineMissingMessage(engine string) string {
	return "engine " + engine + " is not installed on this host"
}

var engineMissingRe = regexp.MustCompile(`engine ([A-Za-z0-9_.-]+) is not installed on this host`)

// classifyJobError names a failed job's error for the CLIENT, which says it
// in the person's language (ops row `error_code`, lib/errorWords `jobFailure`).
//
// ⚠⚠ QA, 2026-09-21: the operations centre printed "engine libreoffice is not
// installed on this host" to whoever ran a conversion — English, and a
// sentence about the server's plumbing. The job keeps its text (an
// administrator's second line); the code is what a person reads. "app" is the
// app's own words, which the client shows as they are unless they look like
// plumbing.
func classifyJobError(status, text string) (code, engine string) {
	if status == model.AppPluginJobCancelled || text == msgJobCancelled {
		return "cancelled", ""
	}
	if m := engineMissingRe.FindStringSubmatch(text); m != nil {
		return "engine_missing", m[1]
	}
	// The office engine is not installed but CONNECTED: a document server the
	// administrator sets up under External services (office.go).
	if m := officeUnconfiguredRe.FindStringSubmatch(text); m != nil {
		return "office_unconfigured", enginebin.Canonical(m[1])
	}
	// Or it is there, and still being compiled (office.go): a moment's wait,
	// not a missing piece.
	if m := officePreparingRe.FindStringSubmatch(text); m != nil {
		return "office_preparing", enginebin.Canonical(m[1])
	}
	switch text {
	case msgJobTimeout:
		return "timeout", ""
	case msgJobOOM:
		return "out_of_memory", ""
	case msgJobTrap:
		return "crashed", ""
	case msgJobPluginRemoved:
		return "app_removed", ""
	case msgJobActionRemoved:
		return "action_removed", ""
	case msgJobRestarted:
		return "restarted", ""
	case "":
		return "", ""
	}
	return "app", ""
}

// userMessage is what a failed job tells the user: the plugin's own error
// text, or a short host classification — never a wazero stack.
func userMessage(err error) string {
	var ce *CallError
	if errors.As(err, &ce) {
		switch ce.Code {
		case CodeTimeout:
			return msgJobTimeout
		case CodePluginOOM:
			return msgJobOOM
		case CodePluginTrap:
			return msgJobTrap
		}
		return clip(ce.Message, 500)
	}
	// filex's own refusal of a result keeps its code, for the reader's
	// language (DecorateOps).
	code, params := apierr.CodeOf(err)
	return apierr.Encode(code, params, clip(err.Error(), 500))
}

func (r *Registry) runJob(ctx context.Context, job *model.AppPluginJob, live func(done, total int64)) ([]JobOutput, string, error) {
	p, ok := r.ByID(job.PluginID)
	if !ok {
		return nil, "", &CallError{Code: CodeUnsupported, Message: msgJobPluginRemoved}
	}
	c, err := p.running()
	if err != nil {
		return nil, "", err
	}
	action, ok := p.Manifest.Action(job.ActionID)
	if !ok {
		return nil, "", &CallError{Code: CodeUnsupported, Message: msgJobActionRemoved}
	}
	select {
	case p.sem <- struct{}{}:
	case <-ctx.Done():
		return nil, "", ctx.Err()
	}
	defer func() { <-p.sem }()
	// ⚠ Asked again once the slot is ours: a hold (or a switch-off) that
	// came while the job waited for one must stop it here, and the module
	// it runs is the one the app has now.
	if c, err = p.running(); err != nil {
		return nil, "", err
	}

	if r.opts.StorageResolver == nil {
		return nil, "", errors.New("no storage resolver")
	}
	drv, err := r.opts.StorageResolver(job.StorageID)
	if err != nil {
		return nil, "", fmt.Errorf("storage: %w", err)
	}
	var paths []string
	_ = json.Unmarshal([]byte(job.PathsJSON), &paths)
	if len(paths) == 0 {
		return nil, "", errors.New("job has no inputs")
	}
	var params map[string]any
	_ = json.Unmarshal([]byte(job.ParamsJSON), &params)
	root, rooted := JobRoot(params)
	delete(params, rootParamKey)
	var outDirStorage int64
	if ov := OutputOverride(params); ov != nil {
		// The surface's choice for this one job (JobRequest.Output); the
		// handler validated it at submit and put it under __output, with
		// the id of the storage a chosen folder was checked on.
		eff := *action
		eff.Output = *ov
		action = &eff
		outDirStorage = OutputFolderStorage(params)
		delete(params, outputOverrideKey)
	}

	actor := &model.User{}
	if job.ActorID != nil {
		if u, err := r.opts.Store.GetUser(ctx, *job.ActorID); err == nil && u != nil {
			actor = u
		}
	}
	scope, err := newScope(p, r, job.ID, job.StorageID, drv, actor, job.Locale, true)
	if err != nil {
		return nil, "", err
	}
	defer scope.Close()
	scope.storageName, scope.readOnly = r.storageFacts(ctx, job.StorageID)
	if rooted {
		scope.confineTo(root)
	}
	// What this job will do with what the plugin writes. share_create reads it
	// to refuse a link against an action that keeps no outputs, which would be
	// a token nothing ever answers.
	scope.outputMode = action.Output.Mode
	scope.progress = func(done, total int64, msg string) {
		if live != nil {
			live(done, total)
		}
		if msg != "" {
			job.Message = msg
			_ = r.opts.Store.UpdateAppPluginJob(context.WithoutCancel(ctx), job)
		}
	}
	for _, rel := range paths {
		rel = strings.TrimPrefix(rel, "/")
		// ⚠⚠ A job held to a root runs only on files inside it, judged again
		// HERE, when it runs, and before the file is looked at: the job writes
		// a version onto its input and a sibling beside it (below) by path,
		// not through a ref. A visitor's job on a link is queued on the link's
		// document where it lies now, and the document may have been moved
		// out of the root since the link was opened (filex #185); a root that
		// does not read as one holds the job to nothing (JobRoot).
		if !scope.inOwnRoot(rel) {
			return nil, "", &CallError{Code: CodeRefused, Message: path.Base(rel) + " is not inside the folder this job is held to"}
		}
		obj, err := drv.Stat(ctx, rel)
		if err != nil {
			return nil, "", fmt.Errorf("%s: %w", path.Base(rel), err)
		}
		if obj.Kind == storage.KindDirectory {
			if action.Applies.Kind == "file" {
				return nil, "", fmt.Errorf("%s is a folder", path.Base(rel))
			}
		} else if r.opts.MaxInputBytes > 0 && obj.Size > r.opts.MaxInputBytes {
			return nil, "", &CallError{Code: CodeRefused, Message: fmt.Sprintf("%s exceeds the %d MiB input limit", path.Base(rel), r.opts.MaxInputBytes>>20)}
		}
		scope.AddInput(rel, obj.Size, obj.Mime)
	}

	in := wire.ActionRunInput{
		JobID: job.ID, ActionID: job.ActionID, Params: params, Inputs: scope.Inputs(),
		Output: action.Output,
		Actor:  r.wireActor(ctx, p, actor, ""),
		Locale: job.Locale, Settings: scope.settings(ctx), Engines: r.enginesFor(ctx, p),
		ShareMaxTTLDays: r.linkCeiling(ctx, p),
	}
	inb, _ := json.Marshal(in)
	budget := time.Duration(JobTimeout(action.Limits)) * time.Second
	outb, err := c.Call(WithScope(ctx, scope), "action_run", inb, budget)
	if err != nil {
		p.log("warn", "action "+job.ActionID+" failed: "+err.Error())
		return nil, "", err
	}
	var out wire.ActionRunOutput
	if err := json.Unmarshal(outb, &out); err != nil {
		return nil, "", &CallError{Code: CodePluginError, Message: "action_run returned malformed JSON"}
	}
	// The job's own language for the error text an administrator reads (and
	// classifyJobError parses); every language the app wrote for the row
	// (EncodeJobText), which the ops list reads in its reader's.
	msg := out.Message.Get(job.Locale)
	words := EncodeJobText(out.Message)
	if !out.OK {
		if msg == "" {
			msg = "the plugin reported a failure"
		}
		return nil, words, &CallError{Code: CodePluginError, Message: msg}
	}
	if action.Output.Mode == "none" || len(out.Outputs) == 0 {
		if out.Surface != nil && out.Surface.Open != nil {
			p.log("warn", "action "+job.ActionID+": open dropped - the job kept no output to open")
		}
		return []JobOutput{}, words, nil
	}
	if r.sink == nil {
		return nil, "", errors.New("no output sink wired")
	}
	committed := make([]JobOutput, 0, len(out.Outputs))
	// The committer judges every output with writegate, which lets the app
	// that holds a lock write into the file it froze and nobody else — so
	// it has to be told which app this is.
	ctx = writegate.WithApp(ctx, job.PluginID)
	// ⚠⚠ The outputs are one result. A server that stopped between two of them
	// put the job back in the queue, and the next run wrote the first ones a
	// second time, under a `-copy` name or as one more version. So a job that
	// has not begun to write when the stop comes is run again; one that has
	// finishes writing, for outputGrace at most.
	if err := ctx.Err(); err != nil {
		return nil, "", err
	}
	grace := r.outputGrace
	if grace <= 0 {
		grace = defaultOutputGrace
	}
	ctx, done := ops.Outlast(ctx, grace)
	defer done()
	// wrote puts each output on the job's row as it lands: what a server
	// killed before the last one leaves is known by it (RunPluginAction).
	wrote := func(o JobOutput) {
		committed = append(committed, o)
		job.OutputsJSON = jsonOf(committed)
		_ = r.opts.Store.UpdateAppPluginJob(context.WithoutCancel(ctx), job)
	}
	fail := func(err error) ([]JobOutput, string, error) {
		if errors.Is(context.Cause(ctx), ops.ErrOutOfTime) {
			err = errors.Join(err, ops.ErrOutOfTime)
		}
		if len(committed) == 0 {
			return nil, "", err
		}
		return committed, "", writtenError{err}
	}
	first := strings.TrimPrefix(paths[0], "/")
	var (
		outStorage int64  // a chosen folder's storage (mode folder)
		outName    string // …and its name
	)
	for i, o := range out.Outputs {
		f, ok := scope.Output(o.Ref)
		if !ok {
			return fail(&CallError{Code: CodePluginError, Message: "output " + o.Ref + " was not created by this job"})
		}
		if err := scope.closeAllFor(f); err != nil {
			return fail(err)
		}
		src, err := os.Open(f.Path)
		if err != nil {
			return fail(fmt.Errorf("open output: %w", err))
		}
		st, _ := src.Stat()
		size := int64(-1)
		if st != nil {
			size = st.Size()
		}
		var rel string
		switch action.Output.Mode {
		case "version":
			target := first
			if i < len(paths) {
				target = strings.TrimPrefix(paths[i], "/")
			}
			err = r.sink.CommitVersion(ctx, job.StorageID, target, src, size, job.ActorID)
			rel = target
		default:
			name := safeName(o.Name)
			if name == "" || name == f.Name && strings.HasPrefix(f.Ref, "eng:") && action.Output.Name != "" {
				name = outputName(action.Output.Name, first, o.Name)
			}
			if name == "" {
				name = outputName(action.Output.Name, first, "")
			}
			if action.Output.Mode == "folder" {
				// The folder the person chose (checked at submit; the sink
				// judges the written file again with writegate).
				dest, dir, ferr := r.outputFolder(ctx, action.Output.Dir, outDirStorage)
				if ferr != nil {
					err = ferr
					break
				}
				outStorage, outName = dest.ID, dest.Name
				rel, err = r.sink.CommitSibling(ctx, dest.ID, dir, name, src, size, job.ActorID)
				break
			}
			rel, err = r.sink.CommitSibling(ctx, job.StorageID, path.Dir(first), name, src, size, job.ActorID)
		}
		src.Close()
		if err != nil {
			return fail(fmt.Errorf("write %s: %w", o.Name, err))
		}
		if outName != "" {
			// Written on ANOTHER storage: say which, so the tray and the
			// explorer land on it (DecorateOps qualifies only bare paths).
			wrote(JobOutput{Path: outName + "://" + rel})
			r.keepPromisedShares(context.WithoutCancel(ctx), scope, p, outStorage, o.Ref, rel)
			r.keepPromisedLock(context.WithoutCancel(ctx), scope, p, outStorage, o.Ref, rel)
			continue
		}
		wrote(JobOutput{Path: rel})
		// ⚠ The output now HAS a node, which is the one fact a share of it was
		// waiting for. Any link the plugin promised against this ref becomes a
		// row here — and nowhere else, so a job that fails before this point
		// leaves the token it handed out answering nothing (public_promised.go).
		//
		// The context is detached: the person who queued the job closing their
		// browser must not cancel the opening of a link that has already been
		// mailed to somebody else.
		r.keepPromisedShares(context.WithoutCancel(ctx), scope, p, job.StorageID, o.Ref, rel)
		r.keepPromisedLock(context.WithoutCancel(ctx), scope, p, job.StorageID, o.Ref, rel)
	}
	// Only now, with every output committed under the name it really got:
	// the file the person is sent to is one that exists.
	if why := openAfter(p, &out, committed); why != "" {
		p.log("warn", "action "+job.ActionID+": open dropped - "+why)
	}
	return committed, words, nil
}

// closeAllFor shuts any handle still open on f so its bytes are complete.
func (s *Scope) closeAllFor(f *scopeFile) error {
	s.mu.Lock()
	var ids []uint64
	for id, h := range s.handles {
		if h.f == f {
			ids = append(ids, id)
		}
	}
	s.mu.Unlock()
	for _, id := range ids {
		if err := s.closeHandle(id); err != nil {
			return err
		}
	}
	return nil
}

// outputName renders an output pattern: {stem}, {ext} (with dot), {name}.
// outputOverrideKey is where enqueue stashes a JobRequest.Output inside the
// job params; runJob lifts it back out and hides it from the guest.
const outputOverrideKey = "__output"

// OutputOverride reads the per-job output stored in params, or nil.
func OutputOverride(params map[string]any) *wire.Output {
	raw, ok := params[outputOverrideKey]
	if !ok {
		return nil
	}
	b, err := json.Marshal(raw)
	if err != nil {
		return nil
	}
	var o wire.Output
	if json.Unmarshal(b, &o) != nil || !ValidOutputMode(o.Mode) {
		return nil
	}
	return &o
}

// outputFolder resolves a chosen folder (`docs://reports`) to its storage and
// storage-relative path. A storage that is gone or now read-only refuses the
// write: the submit checked it, but a job runs later.
//
// ⚠⚠ storageID is the storage the submit checked the folder on
// (OutputFolderStorage), and when it is set the storage is that one, whatever
// its name is by now: the adapter in qualified is only how it read at the
// submit. Resolved by NAME (before 0.59), a job that waited in the queue while
// the platform operator deleted the storage and created another of the same
// name - for another tenant, even - wrote its result into the new one, and a
// storage renamed in the meantime failed the job. Only a row queued before
// 0.59 carries no id, and is resolved by the name it carries.
func (r *Registry) outputFolder(ctx context.Context, qualified string, storageID int64) (*model.Storage, string, error) {
	adapter, rel, ok := strings.Cut(strings.TrimSpace(qualified), "://")
	if !ok || adapter == "" {
		return nil, "", fmt.Errorf("the chosen folder %q is not adapter-qualified", qualified)
	}
	var st *model.Storage
	var err error
	if storageID > 0 {
		st, err = r.opts.Store.GetStorage(ctx, storageID)
	} else {
		st, err = r.opts.Store.GetStorageByName(ctx, adapter)
	}
	if err != nil || st == nil {
		return nil, "", fmt.Errorf("the chosen folder's storage %q is gone", adapter)
	}
	if st.ReadOnly {
		return nil, "", fmt.Errorf("read_only: the chosen folder's storage is read-only")
	}
	rel = strings.Trim(path.Clean("/"+rel), "/")
	if rel == "." {
		rel = ""
	}
	return st, rel, nil
}

// Parameter names only the HOST writes into a job row: the per-job output a
// person chose on a screen (outputOverrideKey, which runJob obeys without
// asking again), the root of the token that queued it (rootParamKey), and the
// stamps the public page door adds (which visitor's link acted — an app binds
// a signature to a signer by it).
const (
	ParamPageTokenHash = "page_token_hash"
	ParamShareID       = "share_id"
)

var hostParamKeys = map[string]bool{outputOverrideKey: true, ParamPageTokenHash: true, ParamShareID: true, rootParamKey: true}

// rootParamKey is where the door that queues a job made with a `root:` token
// stamps that token's root (SetJobRoot); runJob confines the job's scope to it
// and hides it from the guest. A job runs on the ops worker, long after the
// request, so the root has to travel on the row (filex #154).
const rootParamKey = "__root"

// SetJobRoot stamps a confined caller's root into a job's params.
func SetJobRoot(params map[string]any, root confine.Root) {
	StampJobRoot(params, root.String())
}

// StampJobRoot stamps a root as it was recorded (`<adapter>://<rel>`): the
// public page door's, whose job carries the root of the job that opened the
// link (model.Share.AppRoot). An empty spec stamps nothing - a link opened
// with no root - and one that does not read as a root confines the job to
// nothing when it runs (JobRoot).
func StampJobRoot(params map[string]any, spec string) {
	if spec == "" {
		return
	}
	params[rootParamKey] = spec
}

// JobRoot reads the root a job's door stamped, ok=false when there is none.
//
// ⚠ Fails CLOSED: a stamp that is there but does not read as a root (not a
// string, no storage named) confines the job to no folder at all rather than
// to none - the host wrote it, so a stamp that will not parse is a broken row,
// never an unconfined one.
func JobRoot(params map[string]any) (confine.Root, bool) {
	raw, ok := params[rootParamKey]
	if !ok {
		return confine.Root{}, false
	}
	s, _ := raw.(string)
	return recordedRoot(s), true
}

// linkRoot reads the root a link recorded (model.Share.AppRoot), ok=false for
// a link opened with no root ("", what StampJobRoot stamps nothing for). The
// public page holds the visitor's screen to it (PageEvent), as the door holds
// the job the visitor's submit queues.
//
// ⚠ Fails CLOSED like JobRoot: a recorded root that does not read as one
// confines the screen to no folder at all.
func linkRoot(spec string) (confine.Root, bool) {
	if spec == "" {
		return confine.Root{}, false
	}
	return recordedRoot(spec), true
}

// recordedRoot is a root the host recorded, read back; the zero Root - which
// holds no path on any storage - when it does not read as one.
func recordedRoot(spec string) confine.Root {
	root, ok := confine.ParseRoot(spec)
	if !ok {
		return confine.Root{}
	}
	return root
}

// StripHostParams is params without the host's own keys, never nil.
//
// ⚠⚠ runJob obeys these without asking again, so they may only carry what a
// door checked: the output-folder validation (the storage's tenant, the
// person's editor right there, filex's own folders) lives at submit. Every
// door that queues a job — the run request, a surface's job, a public page's
// job, a scheduled item — strips them first and then stamps only its own.
func StripHostParams(params map[string]any) map[string]any {
	out := make(map[string]any, len(params))
	for k, v := range params {
		if hostParamKeys[k] {
			continue
		}
		out[k] = v
	}
	return out
}

// SetOutputOverride stores o under the override key.
func SetOutputOverride(params map[string]any, o *wire.Output) {
	v := map[string]any{"mode": o.Mode, "name": o.Name}
	if o.Dir != "" {
		v["dir"] = o.Dir
	}
	params[outputOverrideKey] = v
}

// outputDirStorageKey is where, inside the override, the host pins a chosen
// folder to the storage it was checked on (outputFolder says why). Not part
// of wire.Output: it is the host's, never an app's or a surface's, and it
// rides under __output, which StripHostParams drops from whatever a caller
// sends.
const outputDirStorageKey = "dir_storage_id"

// SetOutputFolderStorage pins the override's chosen folder (mode "folder") to
// storage storageID. Call it after SetOutputOverride; without an override it
// does nothing.
func SetOutputFolderStorage(params map[string]any, storageID int64) {
	if v, ok := params[outputOverrideKey].(map[string]any); ok && storageID > 0 {
		v[outputDirStorageKey] = storageID
	}
}

// OutputFolderStorage reads back the storage a chosen folder is pinned to, 0
// when there is none (no folder, or a row queued before 0.59).
func OutputFolderStorage(params map[string]any) int64 {
	v, ok := params[outputOverrideKey].(map[string]any)
	if !ok {
		return 0
	}
	switch n := v[outputDirStorageKey].(type) {
	case float64:
		return int64(n)
	case int64:
		return n
	case json.Number:
		id, _ := n.Int64()
		return id
	}
	return 0
}

// ValidOutputMode is the closed set an Output.Mode may take. `folder` is a
// per-job choice only (a manifest declares `sibling` + `elsewhere`).
func ValidOutputMode(m string) bool {
	return m == "sibling" || m == "version" || m == "none" || m == "folder"
}

func outputName(pattern, firstInput, suggested string) string {
	base := path.Base(firstInput)
	ext := path.Ext(base)
	stem := strings.TrimSuffix(base, ext)
	if pattern == "" {
		if suggested != "" {
			return safeName(suggested)
		}
		pattern = "{stem}-out{ext}"
	}
	out := strings.NewReplacer("{stem}", stem, "{ext}", ext, "{name}", base).Replace(pattern)
	return safeName(out)
}

// enginesFor is the engine map a call carries (CallContext.Engines): each
// engine present AND granted. An engine's old name is in it too, with the
// same answer: an app built for LibreOffice reads `libreoffice` and is told
// about the office engine.
func (r *Registry) enginesFor(ctx context.Context, p *Installed) map[string]bool {
	out := map[string]bool{}
	for name, present := range r.engines.Available(ctx) {
		out[name] = present && p.Grants.HasEngine(name)
		for _, alias := range enginebin.AliasesOf(name) {
			out[alias] = out[name]
		}
	}
	return out
}

// DecorateOps fills the plugin fields of ops rows that are plugin jobs.
// DecorateOps fills the plugin columns of ops rows. A read failure is
// logged rather than swallowed: the row still renders, but as a nameless
// "plugin-action" with no message, which is how two different lost-update
// bugs stayed invisible.
func (r *Registry) DecorateOps(ctx context.Context, rows []*ops.Op) {
	var ids []int64
	for _, op := range rows {
		if op != nil && op.Kind == ops.OpPluginAction {
			ids = append(ids, op.ID)
		}
	}
	if len(ids) == 0 {
		return
	}
	jobs, err := r.opts.Store.ListAppPluginJobsByOp(ctx, ids)
	if err != nil {
		r.log.Warn("app-plugins: ops rows cannot be decorated", "ops", len(ids), "err", err.Error())
		return
	}
	names := map[int64]string{}
	// The reader's language: the words were kept in every language the app
	// wrote (jobtext.go), and are said here in the one on the reader's screen.
	lang := srvtext.Reader(ctx)
	for _, op := range rows {
		j := jobs[op.ID]
		if j == nil {
			continue
		}
		op.Plugin = j.PluginName
		op.Action = j.ActionID
		op.Label = JobText(j.Label, lang)
		op.Message = JobText(j.Message, lang)
		if j.Status == model.AppPluginJobFailed || j.Status == model.AppPluginJobCancelled {
			code, params, said := apierr.Decode(j.Error)
			if code != "" && j.Status == model.AppPluginJobFailed {
				op.ErrorCode, op.ErrorParams = code, params
			} else {
				op.ErrorCode, op.ErrorEngine = classifyJobError(j.Status, said)
			}
			// An app that said WHY it failed said it in every language it
			// speaks; the queue row only kept the job's own.
			if j.Status == model.AppPluginJobFailed && op.ErrorCode == "app" && j.Message != "" {
				op.Error = JobText(j.Message, lang)
			}
		}
		kept := outputsOf(j)
		// Outputs are reported adapter-qualified (`docs://x/y.pdf`), the form
		// the explorer navigates by; the job row keeps them storage-relative.
		name, ok := names[j.StorageID]
		if !ok {
			if st, err := r.opts.Store.GetStorage(ctx, j.StorageID); err == nil && st != nil {
				name = st.Name
			}
			names[j.StorageID] = name
		}
		if op.ErrorCode == "restarted" && len(kept) > 0 {
			// Some results are there: which ones, and not "start it again".
			var written []string
			for _, k := range kept {
				written = append(written, path.Base(k.Path))
			}
			op.ErrorText = apierr.Text(lang, "restarted_partly", apierr.Params{"files": strings.Join(written, ", ")})
		}
		var outs []ops.OpOutput
		if kept != nil {
			outs = make([]ops.OpOutput, 0, len(kept))
		}
		for _, k := range kept {
			p := k.Path
			if name != "" && !strings.Contains(p, "://") {
				p = name + "://" + strings.TrimPrefix(p, "/")
			}
			outs = append(outs, ops.OpOutput{Path: p})
			// Where the finished job sends the person who queued it (openAfter).
			// ⚠ Only on a job that FINISHED: the mark is written with the
			// outputs, and a row that says "go there" while the job is still
			// running, or after it failed, would send somebody to nothing.
			if k.Open != nil && op.Open == nil && j.Status == model.AppPluginJobOK && strings.Contains(p, "://") {
				op.Open = &ops.OpOpen{Path: p, Action: k.Open.Action, View: k.Open.View}
			}
		}
		op.Outputs = outs
	}
}

// ── Views (M1: modal views opened from an action; sanitised surfaces) ──

// screenScope is the call scope of a SCREEN — a view event, and an
// interface's call to its module (uicall.go): read-only, the files the screen
// was opened on as inputs (refs, never paths), the storage's facts. The
// caller closes it.
func (r *Registry) screenScope(ctx context.Context, p *Installed, storageID int64, rels []string, actor *model.User, locale string) (*Scope, error) {
	var drv storage.Driver
	if storageID > 0 && r.opts.StorageResolver != nil {
		drv, _ = r.opts.StorageResolver(storageID)
	}
	scope, err := newScope(p, r, "", storageID, drv, actor, locale, false)
	if err != nil {
		return nil, err
	}
	scope.storageName, scope.readOnly = r.storageFacts(ctx, storageID)
	// The screen is asked on the person's request: a `root:` token's root
	// holds what it is told and what it names (Scope.root).
	if root, ok := confine.CallerRoot(ctx); ok {
		scope.confineTo(root)
	}
	for _, rel := range rels {
		rel = strings.TrimPrefix(rel, "/")
		var size int64
		var mime string
		if drv != nil {
			if obj, err := drv.Stat(ctx, rel); err == nil {
				size, mime = obj.Size, obj.Mime
			}
		}
		scope.AddInput(rel, size, mime)
	}
	return scope, nil
}

// ViewEvent runs one view event and returns the sanitised surface.
func (r *Registry) ViewEvent(ctx context.Context, plugin, view string, storageID int64, rels []string, actor *model.User, locale string, in wire.ViewEventInput) (*wire.Surface, error) {
	p, ok := r.ByName(plugin)
	if !ok {
		return nil, &CallError{Code: CodeUnsupported, Message: "no such plugin"}
	}
	c, err := p.running()
	if err != nil {
		return nil, err
	}
	// A setup view is asked by the setup doors alone (SetupView,
	// TenantSetupView): it writes the app's answers for everybody, and this
	// door is every signed-in person's.
	if v, ok := p.Manifest.View(view); !ok || v.Placement == wire.PlacementSetup {
		return nil, &CallError{Code: CodeUnsupported, Message: "no such view"}
	}
	release, err := p.enterCall(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	// Asked again with the slot held: a hold that came while the event
	// waited for a slot stops it (runJob says why).
	if c, err = p.running(); err != nil {
		return nil, err
	}
	scope, err := r.screenScope(ctx, p, storageID, rels, actor, locale)
	if err != nil {
		return nil, err
	}
	defer scope.Close()
	in.ViewID = view
	in.Context = wire.CallContext{Inputs: scope.Inputs(), Locale: locale, Settings: scope.settings(ctx), Engines: r.enginesFor(ctx, p),
		ShareMaxTTLDays: r.linkCeiling(ctx, p)}
	// Where a result goes when it cannot go beside its source — asked only
	// for an app that can put one elsewhere (it costs a look at every
	// storage the person has).
	if r.home != nil && actor != nil && p.Manifest.WritesElsewhere() {
		in.Context.Home = r.home(ctx, actor)
	}
	if actor != nil {
		a := r.wireActor(ctx, p, actor, actorIPFrom(ctx))
		in.Context.Actor = &a
	}
	in.Context.Routes = r.callRoutes(ctx, p, actor)
	inb, _ := json.Marshal(in)
	outb, err := c.Call(WithScope(ctx, scope), "view_event", inb, 0)
	if err != nil {
		return nil, err
	}
	var s wire.Surface
	if err := json.Unmarshal(outb, &s); err != nil {
		return nil, &CallError{Code: CodePluginError, Message: "view_event returned malformed JSON"}
	}
	SanitizeSurface(&s)
	if err := CheckOpen(p, &s); err != nil {
		return nil, err
	}
	return &s, nil
}

type actorIPKey struct{}

// WithActorIP carries the address a signed-in person's request came from
// into a view call, where it becomes `context.actor.ip` (wire.Actor.IP). The
// handler knows the request (and the trusted-proxy rule that reads it); the
// registry does not, and should not have to.
func WithActorIP(ctx context.Context, ip string) context.Context {
	if ip == "" {
		return ctx
	}
	return context.WithValue(ctx, actorIPKey{}, ip)
}

func actorIPFrom(ctx context.Context) string {
	ip, _ := ctx.Value(actorIPKey{}).(string)
	return ip
}

// storageName is the adapter name a scope qualifies its paths with.
func (r *Registry) storageFacts(ctx context.Context, storageID int64) (name string, readOnly bool) {
	if storageID <= 0 {
		return "", false
	}
	st, err := r.opts.Store.GetStorage(ctx, storageID)
	if err != nil || st == nil {
		return "", false
	}
	return st.Name, st.ReadOnly
}

// AppPermKey is an app's user permission key, app.<app>.<id> — the same
// spelling as perm.AppKey (kept here so this package needs no perm import).
func AppPermKey(app, id string) string { return "app." + app + "." + id }

// UserPermRow is one app user permission as the role editor lists it.
type UserPermRow struct {
	Key         string    `json:"key"` // app.<app>.<id>
	App         string    `json:"app"`
	AppLabel    wire.Text `json:"app_label"`
	ID          string    `json:"id"`
	Label       wire.Text `json:"label"`
	Description wire.Text `json:"description,omitempty"`
	Default     string    `json:"default"`
}

// UserPermissions lists every installed app's user permissions (manifest
// `user_permissions`), app by app in install order — what the role editor
// and a person's exceptions offer under the app's name. A stopped app's are
// listed too: the decision outlives a restart.
func (r *Registry) UserPermissions() []UserPermRow {
	out := []UserPermRow{}
	if r == nil {
		return out
	}
	for _, p := range r.All() {
		if p.Manifest == nil {
			continue
		}
		for _, up := range p.Manifest.UserPermissions {
			out = append(out, UserPermRow{
				Key: AppPermKey(p.Row.Name, up.ID), App: p.Row.Name, AppLabel: p.Manifest.Label,
				ID: up.ID, Label: up.Label, Description: up.Description, Default: up.Default,
			})
		}
	}
	return out
}
