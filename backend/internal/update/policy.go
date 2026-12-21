package update

import (
	"strconv"
	"strings"
	"time"
)

// Policy is how far an install is willing to move on its own.
type Policy string

const (
	// PolicyOff disables the update check entirely — no outbound request.
	PolicyOff Policy = "off"
	// PolicyManual checks and announces, but never applies anything by itself.
	PolicyManual Policy = "manual"
	// PolicyPatch (the default) applies z-moves automatically; y and x are
	// announced. This is what AUTO_UPGRADE=true selects.
	PolicyPatch Policy = "patch"
	// PolicyMinor also applies y-moves automatically. Refused while the
	// install is on a 0.x version — see Decide.
	PolicyMinor Policy = "minor"
)

// ParsePolicy maps config text to a Policy, falling back to PolicyManual for
// anything unrecognized: an unreadable setting must not silently grant MORE
// automation than the operator asked for.
func ParsePolicy(s string) Policy {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "off", "none", "disabled":
		return PolicyOff
	case "patch", "auto":
		return PolicyPatch
	case "minor":
		return PolicyMinor
	default:
		return PolicyManual
	}
}

// InstallMode is how this filex was installed, which decides whether it can
// replace itself at all. It answers "who owns the binary on disk?" — filex,
// an image, or a package manager — and stays a small closed set: the policy
// and the admin page branch on it, while WHICH package manager (install.go)
// only changes the command an operator is shown.
type InstallMode string

const (
	// ModeBinary — a binary on disk (systemd, bare process). filex can swap it.
	ModeBinary InstallMode = "binary"
	// ModeDocker — running inside a container. filex CANNOT upgrade itself: the
	// image layer is immutable, so a replaced binary vanishes at the next
	// `docker compose up` and the version silently reverts. Container installs
	// get instructions (or an external updater), never a self-apply.
	ModeDocker InstallMode = "docker"
	// ModePackage — a package manager (Homebrew, winget, Snap) owns the
	// binary. filex does not replace it either: the manager's record would
	// still name the old version, its next upgrade would write over whatever
	// filex put there, and a snap's squashfs is read-only to begin with. The
	// manager's own upgrade command is the instruction.
	ModePackage InstallMode = "package"
)

// DetectInstallMode inspects the runtime (see DetectInstall).
// FILEX_INSTALL_MODE overrides it for setups the heuristics cannot see (e.g. a
// binary inside a container image that is intentionally managed as a binary,
// or a distribution package whose unit file sets `package`).
func DetectInstallMode() InstallMode { return DetectInstall().Mode }

// CanSelfApply reports whether this install may replace its own binary.
func (m InstallMode) CanSelfApply() bool { return m == ModeBinary }

// Behavior is what an install does about new releases by itself: its saved
// policy, as far as this install can carry it out. It is what the admin page's
// policy badge says, so it is worked out HERE, once, from the same rules
// Decide applies — a client renders it and never re-derives it from the mode
// and the policy.
type Behavior string

const (
	// BehaviorOff — nothing is checked, so nothing is announced.
	BehaviorOff Behavior = "off"
	// BehaviorAnnounce — new releases are checked for and announced; nothing
	// is applied by itself.
	BehaviorAnnounce Behavior = "announce"
	// BehaviorPatch — patch releases are applied by themselves.
	BehaviorPatch Behavior = "patch"
	// BehaviorMinor — patch and minor releases are applied by themselves.
	BehaviorMinor Behavior = "minor"
)

// Limit is why an install does less than its saved policy asks for. The
// policy itself is kept as the operator set it: it takes effect again when the
// reason goes (the install becomes a plain binary, checking is switched back
// on, filex reaches 1.0), so the page says it is inert here instead of
// pretending it was never set.
type Limit string

const (
	// LimitNone — the saved policy is what the install does.
	LimitNone Limit = ""
	// LimitDisabled — checking is switched off (FILEX_UPDATE_CHECK=0).
	LimitDisabled Limit = "disabled"
	// LimitContainer — the image owns the binary (ModeDocker).
	LimitContainer Limit = "container"
	// LimitPackage — a package manager owns the binary (ModePackage).
	LimitPackage Limit = "package"
	// LimitZeroMajor — policy minor on a 0.x version, where a minor release
	// is never automatic (Decide rule 6): patches only.
	LimitZeroMajor Limit = "zero_major"
)

// Effective is a saved policy as one install carries it out.
type Effective struct {
	// Policy is the saved policy, unchanged.
	Policy   Policy
	Behavior Behavior
	// Limit is why Behavior is less than Policy; LimitNone when it is not.
	Limit Limit
}

// InForce reports whether the install does what its saved policy says.
func (e Effective) InForce() bool { return e.Limit == LimitNone }

// EffectiveOf is what an install does by itself, from its saved policy,
// whether checking is on, who owns the binary and the running version. The
// rules are Decide's, read without a release in hand:
//
//   - policy off is off, and that is the policy in force;
//   - with checking switched off nothing happens, whatever the policy says;
//   - a policy that would apply something, on an install that cannot replace
//     its own binary (a container, a package manager's), only announces;
//   - policy minor on 0.x applies patches only.
func EffectiveOf(p Policy, checking bool, mode InstallMode, current Version) Effective {
	e := Effective{Policy: p}
	e.Behavior, e.Limit = reach(p, current)
	switch {
	case e.Behavior == BehaviorOff:
	case !checking:
		e.Behavior, e.Limit = BehaviorOff, LimitDisabled
	case e.Behavior != BehaviorAnnounce && !mode.CanSelfApply():
		e.Behavior, e.Limit = BehaviorAnnounce, LimitContainer
		if mode == ModePackage {
			e.Limit = LimitPackage
		}
	}
	return e
}

// reach is how far a policy lets releases in by themselves on this version,
// before the install's shape is considered. Decide asks it too (autoAllowed),
// so the badge and the decision cannot drift apart. An unknown policy value
// reaches no further than announcing: ParsePolicy never produces one, and an
// unreadable setting must not grant more than was asked for.
func reach(p Policy, current Version) (Behavior, Limit) {
	switch p {
	case PolicyOff:
		return BehaviorOff, LimitNone
	case PolicyPatch:
		return BehaviorPatch, LimitNone
	case PolicyMinor:
		// While a project is on 0.x, semver gives a minor release no
		// compatibility promise.
		if current.Major == 0 {
			return BehaviorPatch, LimitZeroMajor
		}
		return BehaviorMinor, LimitNone
	}
	return BehaviorAnnounce, LimitNone
}

// Action is what the install should do about an available release.
type Action string

const (
	// ActionNone — already current.
	ActionNone Action = "none"
	// ActionAuto — apply without asking (patch under an allowing policy).
	ActionAuto Action = "auto"
	// ActionConfirm — offer a one-click upgrade; the operator decides.
	ActionConfirm Action = "confirm"
	// ActionInstruct — show upgrade instructions; filex cannot do it itself.
	ActionInstruct Action = "instruct"
)

// Decision is the full answer, including WHY — the reason is shown in the UI
// and logged, because "there is an update but I am not taking it" is exactly
// the state an operator needs explained.
type Decision struct {
	Action Action
	Step   Step
	Target Release
	// Reason is the decision in English, for the log and the webhook.
	Reason string
	// ReasonKey + ReasonVars are the same sentence as a key of the server
	// catalogue (srvtext, `server.update.reason.*`): the admin page says it
	// in the reader's language. ⚠ It printed Reason, so the Turkish panel read
	// "policy is manual — updates are announced, not applied"
	// (release-candidate sweep, 2026-09-21).
	ReasonKey  string
	ReasonVars map[string]string
	Skipped    []Release // releases between current and target (informational)
}

// why is one reason: the catalogue key (under server.update.reason.), its
// placeholders and the English the log keeps.
type why struct {
	key  string
	vars map[string]string
	en   string
}

func (d *Decision) because(w why) {
	d.Reason, d.ReasonKey, d.ReasonVars = w.en, "server.update.reason."+w.key, w.vars
}

func decided(a Action, st Step, target Release, w why) Decision {
	d := Decision{Action: a, Step: st, Target: target}
	d.because(w)
	return d
}

// Input is everything Decide needs. It takes no globals so the whole policy is
// testable as a pure function.
type Input struct {
	Current  Version
	Manifest *Manifest
	Policy   Policy
	Mode     InstallMode
	// Manager is the package manager of a ModePackage install, named in the
	// reason; empty when it is not known.
	Manager PackageManager
	// Now and Window gate automatic application to a maintenance window. A zero
	// Window means "any time".
	Now    time.Time
	Window Window
}

// Decide resolves what to do. The rules, in order:
//
//  1. Nothing newer → none.
//  2. Below a release's MinVersion → instruct (must step through).
//  3. Major move → instruct, always. A major is a decision, not an event.
//  4. Cannot self-apply (docker, package manager) → instruct, for anything it
//     would otherwise have applied as well as for what it would have offered.
//  5. Patch: auto when the policy allows AND the release is auto_ok AND no
//     migration is involved; otherwise confirm.
//  6. Minor: auto only under PolicyMinor and only when Current.Major > 0 —
//     while a project is on 0.x, semver gives minor no compatibility promise.
//     Otherwise confirm.
//  7. Outside the maintenance window, an auto becomes a deferred auto (still
//     ActionAuto, but Ready reports false — see Window.Allows).
func Decide(in Input) Decision {
	latest, ok := in.Manifest.Latest()
	if !ok {
		return decided(ActionNone, StepNone, Release{}, why{key: "no_releases", en: "no releases in manifest"})
	}
	target, err := ParseVersion(latest.Version)
	if err != nil {
		return decided(ActionNone, StepNone, Release{}, why{key: "unparsable", en: "unparsable release version"})
	}
	step := in.Current.StepTo(target)
	if step == StepNone {
		return decided(ActionNone, StepNone, latest, why{key: "up_to_date", en: "up to date"})
	}

	skipped := in.Manifest.Between(in.Current, target)
	d := Decision{Step: step, Target: latest, Skipped: skipped}

	if latest.MinVersion != "" {
		if min, err := ParseVersion(latest.MinVersion); err == nil && in.Current.Compare(min) < 0 {
			d.Action = ActionInstruct
			d.because(why{key: "below_minimum", vars: map[string]string{"version": min.String()},
				en: "install is older than this release's minimum (" + min.String() + "); upgrade in steps"})
			return d
		}
	}

	if step == StepMajor {
		d.Action = ActionInstruct
		d.because(why{key: "major", en: "major release - read the upgrade notes first"})
		return d
	}

	// Would this be automatic if the install could apply it?
	auto, reason := autoAllowed(in, step, latest, skipped)
	switch {
	case auto && !in.Mode.CanSelfApply():
		d.Action = ActionInstruct
		d.because(cannotApply(in))
	case auto:
		d.Action = ActionAuto
		d.because(reason)
	case !in.Mode.CanSelfApply():
		d.Action = ActionInstruct
		d.because(reason)
	default:
		d.Action = ActionConfirm
		d.because(reason)
	}
	return d
}

// cannotApply is why an install that would take this release by itself does
// not: the image, or the package manager, owns the binary.
func cannotApply(in Input) why {
	if in.Mode == ModePackage {
		if name := in.Manager.Label(); name != "" {
			return why{key: "package", vars: map[string]string{"manager": name},
				en: "installed with " + name + " - upgrade it with " + name + ", which keeps track of the installed version"}
		}
		return why{key: "package_unknown",
			en: "installed by a package manager - upgrade it there, so the package manager keeps track of the installed version"}
	}
	return why{key: "container", en: "container install cannot replace its own image - use an external updater or upgrade manually"}
}

// autoAllowed answers "may this move happen without asking?" plus the reason,
// which is phrased for the operator either way.
func autoAllowed(in Input, step Step, target Release, skipped []Release) (bool, why) {
	pol := map[string]string{"policy": string(in.Policy)}
	upTo, limit := reach(in.Policy, in.Current)
	if upTo == BehaviorOff || upTo == BehaviorAnnounce {
		return false, why{key: "announced_only", vars: pol, en: "policy is " + string(in.Policy) + " - updates are announced, not applied"}
	}
	if !target.AutoOK {
		return false, why{key: "not_auto_ok", en: "release is not marked auto_ok - apply it deliberately"}
	}
	// A release that changes the schema is never applied unasked, a patch
	// included: a patch may carry a migration that only adds (docs/UPDATES.md),
	// and a person still confirms it so that a backup is taken first.
	for _, r := range append(append([]Release{}, skipped...), target) {
		if r.Migrations {
			return false, why{key: "migrations", en: "release changes the database schema - confirm so a backup is taken first"}
		}
	}
	switch step {
	case StepPatch:
		return true, why{key: "patch_auto", vars: pol, en: "patch release under policy " + string(in.Policy)}
	case StepMinor:
		switch {
		case upTo == BehaviorMinor:
			return true, why{key: "minor_auto", en: "minor release under policy minor"}
		case limit == LimitZeroMajor:
			return false, why{key: "zero_minor", en: "0.x minor releases may break compatibility - confirm required"}
		}
		return false, why{key: "minor_needs_policy", vars: pol, en: "minor release - policy " + string(in.Policy) + " applies patches only"}
	}
	return false, why{key: "unhandled", en: "unhandled step"}
}

// Window is a daily maintenance window, e.g. 03:00–05:00 local time. The zero
// value allows any time.
type Window struct {
	FromMin, ToMin int // minutes since midnight; equal values = always
	Set            bool
}

// ParseWindow reads "03:00-05:00". An unparsable value yields an unset window
// (always allowed) rather than an error: a typo in a schedule must not stop
// security patches from landing.
func ParseWindow(s string) Window {
	s = strings.TrimSpace(s)
	if s == "" {
		return Window{}
	}
	parts := strings.Split(s, "-")
	if len(parts) != 2 {
		return Window{}
	}
	from, ok1 := parseHHMM(parts[0])
	to, ok2 := parseHHMM(parts[1])
	if !ok1 || !ok2 {
		return Window{}
	}
	return Window{FromMin: from, ToMin: to, Set: true}
}

// Allows reports whether an automatic apply may run at t. Windows that cross
// midnight (22:00-04:00) are supported.
func (w Window) Allows(t time.Time) bool {
	if !w.Set || w.FromMin == w.ToMin {
		return true
	}
	cur := t.Hour()*60 + t.Minute()
	if w.FromMin < w.ToMin {
		return cur >= w.FromMin && cur < w.ToMin
	}
	return cur >= w.FromMin || cur < w.ToMin
}

func parseHHMM(s string) (int, bool) {
	s = strings.TrimSpace(s)
	parts := strings.Split(s, ":")
	if len(parts) != 2 {
		return 0, false
	}
	h, err1 := strconv.Atoi(parts[0])
	m, err2 := strconv.Atoi(parts[1])
	if err1 != nil || err2 != nil || h < 0 || h > 23 || m < 0 || m > 59 {
		return 0, false
	}
	return h*60 + m, true
}
