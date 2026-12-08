// Command app-folderlook is the smallest app that sets how a folder looks:
// "Folder color…" on a folder's right-click menu opens a dialog with filex's
// colors and emblems, and its Apply writes the look on every selected folder
// (permission `folders:look`, filex 0.66).
//
// filex keeps the look and draws it the same way in every view, on every
// device; nothing is written to the folder or the storage. Two looks per
// folder, like tags: the person's own (`mine`, seen by them only, drawn over
// the team's) and the team's (`team`, seen by everybody who sees the folder,
// which needs edit permission on the folder). filex checks both at the call.
//
// The published app that does this for people - with the person's own SVG
// icon and "Back to default" - is filex-folder-colors; this one exists to be
// read, and to be built (the screenshots install it):
//
//	GOOS=wasip1 GOARCH=wasm go build -buildmode=c-shared -o folderlook.wasm ./examples/app-folderlook
//	# Admin → Plugins → Apps → Install an app → Upload files:
//	#   folderlook.wasm and examples/app-folderlook/filex-app.json
//
// docs/APP-PLUGINS-API.md → "Folder appearance" is the reference.
package main

import (
	"strings"

	"github.com/brf-tech/filex/backend/pkg/pluginkit"
	"github.com/brf-tech/filex/backend/pkg/pluginkit/folderlook"
	"github.com/brf-tech/filex/backend/pkg/pluginkit/wire"
)

// The ids filex-app.json declares, and the dialog's primary button.
const (
	actionLook  = "look"
	viewLook    = "look"
	buttonApply = "apply"
)

// manifest must equal filex-app.json next to this file (main_test.go checks).
var manifest = wire.Manifest{
	ManifestVersion: 1,
	Name:            "folderlook",
	Version:         "0.1.0",
	Label:           wire.Text{"en": "Folder look", "tr": "Klasör görünümü"},
	Description: wire.Text{
		"en": "Gives the folders you pick a color and one of filex's emblems, for you alone or for everyone who sees them.",
		"tr": "Seçtiğiniz klasörlere bir renk ve filex'in amblemlerinden birini verir; yalnız sizin için ya da onları gören herkes için.",
	},
	Filex:       ">=0.66.0",
	Languages:   []string{"en", "tr"},
	Permissions: []string{"folders:look"},
	PermissionReasons: map[string]wire.Text{
		"folders:look": {
			"en": "To set the color and the emblem of the folders you run it on.",
			"tr": "Üzerinde çalıştırdığınız klasörlerin rengini ve amblemini ayarlamak için.",
		},
	},
	Actions: []wire.Action{{
		ID:      actionLook,
		Label:   wire.Text{"en": "Folder color…", "tr": "Klasör rengi…"},
		Icon:    "palette",
		Applies: wire.Applies{Kind: "dir", Multi: true},
		View:    viewLook,
		MinRole: "viewer",
		Output:  wire.Output{Mode: "none"},
	}},
	Views: []wire.View{{
		ID:        viewLook,
		Placement: "modal",
		Label:     wire.Text{"en": "Folder color", "tr": "Klasör rengi"},
		Size:      "md",
	}},
}

// host is the part of filex this app calls, with pluginkit's names, so the
// tests hand it plugintest's fake filex as it is.
type host interface {
	FolderLookGet(ref string) (*pluginkit.FolderLooks, error)
	FolderLookSet(ref string, c pluginkit.FolderLookChange) (*pluginkit.FolderLook, error)
}

// sdk is the real filex.
type sdk struct{}

func (sdk) FolderLookGet(ref string) (*pluginkit.FolderLooks, error) {
	return pluginkit.FolderLookGet(ref)
}

func (sdk) FolderLookSet(ref string, c pluginkit.FolderLookChange) (*pluginkit.FolderLook, error) {
	return pluginkit.FolderLookSet(ref, c)
}

// ⚠ Registration happens in init(): a wasip1 module built with
// -buildmode=c-shared is a reactor, and main() never runs.
func main() {}

func init() { pluginkit.Run(plugin(sdk{})) }

func plugin(h host) *pluginkit.Plugin {
	return &pluginkit.Plugin{
		Manifest: manifest,
		Views:    map[string]pluginkit.ViewFunc{viewLook: func(in *wire.ViewEventInput) (*wire.Surface, error) { return screen(h, in) }},
		Actions:  map[string]pluginkit.ActionFunc{actionLook: func(in *wire.ActionRunInput) (*wire.ActionRunOutput, error) { return apply(h, in) }},
	}
}

func str(v map[string]any, key string) string {
	s, _ := v[key].(string)
	return strings.TrimSpace(s)
}

// canTeam: the person may set the team's look on every selected folder. A
// screen may read, so the dialog asks; the job does not trust the answer,
// and filex checks again at every write.
func canTeam(h host, inputs []wire.FileRef) bool {
	for _, f := range inputs {
		got, err := h.FolderLookGet(f.Ref)
		if err != nil || !got.CanSetTeam {
			return false
		}
	}
	return len(inputs) > 0
}

// screen draws the dialog; its Apply answers with the job, the only call
// that may write.
func screen(h host, in *wire.ViewEventInput) (*wire.Surface, error) {
	values := map[string]any{"scope": pluginkit.LookMine, "color": "", "icon": ""}
	if v, ok := in.Data["values"].(map[string]any); ok {
		for k, val := range v {
			if _, known := values[k]; known {
				values[k] = val
			}
		}
	}
	if in.Event == "submit" {
		return &wire.Surface{Job: &wire.JobRequest{ActionID: actionLook, Params: values}}, nil
	}
	lang := in.Context.Locale
	var fields []wire.Field
	if canTeam(h, in.Context.Inputs) {
		fields = append(fields, wire.Field{Key: "scope", Type: "select", Required: true,
			Label: wire.Text{"en": "Who sees it", "tr": "Kimler görür"}.Get(lang),
			Help:  wire.Text{"en": "Your own look is drawn over the team's.", "tr": "Kendi görünümünüz ekibinkinin üstünde çizilir."}.Get(lang),
			Options: []wire.FieldOption{
				{Value: pluginkit.LookMine, Label: wire.Text{"en": "Just for me", "tr": "Yalnız benim için"}.Get(lang)},
				{Value: pluginkit.LookTeam, Label: wire.Text{"en": "For everyone", "tr": "Herkes için"}.Get(lang)},
			}})
	} else {
		delete(values, "scope")
	}
	// The emblem's name is its label for a screen reader ("briefcase" →
	// "Briefcase"); an app that speaks more languages names them itself.
	emblems := make([]wire.FieldOption, 0, len(pluginkit.FolderEmblems))
	for _, e := range pluginkit.FolderEmblems {
		emblems = append(emblems, wire.FieldOption{Value: e, Label: strings.ToUpper(e[:1]) + e[1:]})
	}
	fields = append(fields,
		// No options: filex offers its own palette and a HEX box.
		wire.Field{Key: "color", Type: "color", Label: wire.Text{"en": "Color", "tr": "Renk"}.Get(lang)},
		wire.Field{Key: "icon", Type: "emblem", Label: wire.Text{"en": "Emblem", "tr": "Amblem"}.Get(lang), Options: emblems},
	)
	return &wire.Surface{
		Title: wire.Text{"en": "Folder color", "tr": "Klasör rengi"},
		Size:  "md",
		Nodes: []wire.Node{
			{Type: "text", Props: map[string]any{"text": wire.Text{"en": "Choose how the selected folders look in every view of filex, on every device.", "tr": "Seçili klasörlerin filex'in her görünümünde, her cihazda nasıl görüneceğini seçin."}}},
			{ID: "look", Type: "form", Props: map[string]any{"fields": fields, "values": values}},
		},
		Actions: []wire.SurfaceAction{{ID: buttonApply, Label: wire.Text{"en": "Apply", "tr": "Uygula"}, Primary: true}},
	}, nil
}

// apply writes the look on every selected folder. It checks its params
// itself: anybody allowed to run the action can call it with any params.
func apply(h host, in *wire.ActionRunInput) (*wire.ActionRunOutput, error) {
	scope := str(in.Params, "scope")
	if scope == "" {
		scope = pluginkit.LookMine
	}
	color, ok := folderlook.NormalizeColor(str(in.Params, "color"))
	icon := str(in.Params, "icon")
	switch {
	case scope != pluginkit.LookMine && scope != pluginkit.LookTeam:
		return &wire.ActionRunOutput{OK: false, Message: wire.Text{"en": "The look is yours (mine) or the team's (team).", "tr": "Görünüm sizin (mine) ya da ekibin (team) olur."}}, nil
	case !ok:
		return &wire.ActionRunOutput{OK: false, Message: wire.Text{"en": "A color is # and six hexadecimal digits.", "tr": "Renk # ve altı onaltılık basamaktır."}}, nil
	case icon != "" && !folderlook.IsEmblem(icon):
		return &wire.ActionRunOutput{OK: false, Message: wire.Text{"en": "The emblem is one of filex's.", "tr": "Amblem filex'inkilerden biridir."}}, nil
	}
	done := 0
	for _, f := range in.Inputs {
		if _, err := h.FolderLookSet(f.Ref, pluginkit.FolderLookChange{Scope: scope, Color: color, Icon: icon}); err == nil {
			done++
		}
	}
	if done == 0 {
		return &wire.ActionRunOutput{OK: false, Message: wire.Text{"en": "No folder was changed.", "tr": "Hiçbir klasör değişmedi."}}, nil
	}
	return &wire.ActionRunOutput{OK: true, Message: wire.Text{"en": "The look is set.", "tr": "Görünüm ayarlandı."}}, nil
}
