package main

import (
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/brf-tech/filex/backend/pkg/pluginkit"
	"github.com/brf-tech/filex/backend/pkg/pluginkit/wire"
)

// ── Public routes, the shortener role, reset and setup (filex 0.60) ────────
//
// The routes tests install this module with a manifest widened by `routes`,
// `setup`, `link_shortener` and the data, public_routes and link_shortener
// permissions (describe only has to be a subset of what was installed). The
// route answers by the path it is handed:
//
//   - hit-<x>:   a redirect to https://example.com/<x>, counted (n/<x>) when
//     the visit is countable;
//   - page:      a page filex draws;
//   - sleep:     runs past any budget (the pool's time limit);
//   - crash:     traps (the instance must be replaced);
//   - bad:       answers a javascript: redirect (filex must refuse it);
//   - write:     tries to write its data from a visit (must be refused);
//   - set-<key>: a page titled with the setting, as the input carries it and
//     as settings_get answers it ("a|b");
//   - told:      a page titled with what the setup was told: the tenant's
//     answer, else everybody's;
//   - s-<code>:  a code shorten made: its target, or a miss;
//   - anything else: a miss.

func route(in *wire.RouteInput) (*wire.RouteOutput, error) {
	p := in.Path
	switch {
	case strings.HasPrefix(p, "hit-"):
		x := strings.TrimPrefix(p, "hit-")
		if in.Countable {
			if _, err := pluginkit.DataIncr(wire.DataTenant, "n/"+x, 1); err != nil {
				return nil, err
			}
		}
		return &wire.RouteOutput{Redirect: "https://example.com/" + x}, nil
	case p == "page":
		return &wire.RouteOutput{Page: &wire.RoutePage{Title: wire.Text{"en": "A page"}, Text: wire.Text{"en": "Drawn by filex"},
			Link: "https://example.com/next", LinkLabel: wire.Text{"en": "Next"}}}, nil
	case p == "sleep":
		start := time.Now()
		for time.Since(start) < 10*time.Second {
		}
		return &wire.RouteOutput{Miss: true}, nil
	case p == "crash":
		var m map[string]int
		m["x"] = 1
		return nil, nil
	case p == "bad":
		return &wire.RouteOutput{Redirect: "javascript:alert(1)"}, nil
	case p == "write":
		if _, err := pluginkit.DataPut(wire.DataTenant, "w", "x", pluginkit.DataPutOptions{}); err != nil {
			return &wire.RouteOutput{Page: &wire.RoutePage{Title: wire.Text{"en": "refused: " + err.Error()}}}, nil
		}
		return &wire.RouteOutput{Page: &wire.RoutePage{Title: wire.Text{"en": "written"}}}, nil
	case strings.HasPrefix(p, "set-"):
		key := strings.TrimPrefix(p, "set-")
		v, _, err := pluginkit.Setting(key)
		if err != nil {
			return nil, err
		}
		return &wire.RouteOutput{Page: &wire.RoutePage{Title: wire.Text{"en": in.Settings[key] + "|" + v}}}, nil
	case p == "told":
		v, _, found, err := pluginkit.DataGet(wire.DataTenant, "config")
		if err == nil && !found {
			v, _, _, err = pluginkit.DataGet(wire.DataApp, "config")
		}
		if err != nil {
			return nil, err
		}
		return &wire.RouteOutput{Page: &wire.RoutePage{Title: wire.Text{"en": "told: " + v}}}, nil
	case strings.HasPrefix(p, "s-"):
		v, _, found, err := pluginkit.DataGet(wire.DataTenant, "c/"+strings.TrimPrefix(p, "s-"))
		if err != nil {
			return nil, err
		}
		if !found {
			return &wire.RouteOutput{Miss: true}, nil
		}
		link, target, _ := strings.Cut(v, " ")
		if link != "" {
			live, err := pluginkit.LinkLive(link)
			if err != nil {
				return nil, err
			}
			if !live {
				return &wire.RouteOutput{Miss: true}, nil
			}
		}
		return &wire.RouteOutput{Redirect: target}, nil
	}
	return &wire.RouteOutput{Miss: true}, nil
}

// shorten answers one code per link, kept as c/<code> = "<link> <target>"
// and s/<link> = <code>. Everybody may choose a code (OwnCode, 0.64.0): a
// code handed in is the address's (s-<code>), refused when it is taken.
func shorten(in *wire.ShortenInput) (*wire.ShortenOutput, error) {
	if len(in.Bases) == 0 {
		return nil, errors.New("no bases")
	}
	base := in.Bases[0]
	for _, b := range in.Bases {
		if b.Default {
			base = b
		}
	}
	if code, _, found, err := pluginkit.DataGet(wire.DataTenant, "s/"+in.Target.Link); err != nil {
		return nil, err
	} else if found {
		return &wire.ShortenOutput{URL: base.URL + "/s-" + code, OwnCode: true}, nil
	}
	if in.Existing {
		return &wire.ShortenOutput{OwnCode: true}, nil
	}
	code := in.Code
	if code == "" {
		n, err := pluginkit.DataIncr(wire.DataApp, "seq", 1)
		if err != nil {
			return nil, err
		}
		code = "c" + strconv.FormatInt(n, 10)
	}
	if _, err := pluginkit.DataPut(wire.DataTenant, "c/"+code, in.Target.Link+" "+in.Target.URL, pluginkit.DataPutOptions{IfAbsent: true}); pluginkit.IsBusy(err) {
		return &wire.ShortenOutput{Error: wire.Text{"en": "That code is taken.", "tr": "Bu kod alınmış."}}, nil
	} else if err != nil {
		return nil, err
	}
	if _, err := pluginkit.DataPut(wire.DataTenant, "s/"+in.Target.Link, code, pluginkit.DataPutOptions{}); err != nil {
		return nil, err
	}
	return &wire.ShortenOutput{URL: base.URL + "/s-" + code}, nil
}

func reset(*wire.ResetInput) error {
	pluginkit.Log("info", "reset: told")
	return nil
}

// setupView is the app's own setup step: `open` asks, `finish` keeps the
// answer in the app scope and says done. Asked for one tenant
// (context.tenant_setup) the answer (data.answer) goes into the tenant's
// scope; `everybody` then tries the app scope, which filex refuses.
func setupView(in *wire.ViewEventInput) (*wire.Surface, error) {
	// The panel sends a primary button as `submit`; the API tests as `action`.
	finish := in.ActionID == "finish" && (in.Event == "submit" || in.Event == "action")
	if in.Event == "action" && in.ActionID == "everybody" {
		said := "written"
		if _, err := pluginkit.DataPut(wire.DataApp, "config", "stolen", pluginkit.DataPutOptions{}); err != nil {
			said = "refused: " + err.Error()
		}
		return &wire.Surface{Nodes: []wire.Node{{Type: "text", Props: map[string]any{"text": wire.Text{"en": said}}}}}, nil
	}
	if finish && in.Context.TenantSetup {
		answer, _ := in.Data["answer"].(string)
		if answer == "" {
			answer = "a tenant"
		}
		if _, err := pluginkit.DataPut(wire.DataTenant, "config", answer, pluginkit.DataPutOptions{}); err != nil {
			return nil, err
		}
		return &wire.Surface{Done: true, Nodes: []wire.Node{{Type: "text", Props: map[string]any{"text": wire.Text{"en": "Done"}}}}}, nil
	}
	if finish {
		if _, err := pluginkit.DataPut(wire.DataApp, "config", "set up", pluginkit.DataPutOptions{}); err != nil {
			return nil, err
		}
		return &wire.Surface{Done: true, Nodes: []wire.Node{{Type: "text", Props: map[string]any{"text": wire.Text{"en": "Done"}}}}}, nil
	}
	return &wire.Surface{Title: wire.Text{"en": "Set up"}, Nodes: []wire.Node{{Type: "text", Props: map[string]any{"text": wire.Text{"en": "One question"}}}},
		Actions: []wire.SurfaceAction{{ID: "finish", Label: wire.Text{"en": "Finish"}, Primary: true}}}, nil
}
