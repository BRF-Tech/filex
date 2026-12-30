#!/bin/bash
# The desktop app end to end on the real Electron (#483): the app, driven by
# Playwright, keeps folders and files of a fresh `filex serve` of the binary
# the build made - desktop/scripts/keep-e2e.mjs, every phase of it: Keep on
# this computer, a kept parent taking in a kept child, the root moved, "Sync
# this folder..." and "Sync this file...", unkeeping, and an account's own
# folder kept by itself (named after its owner on the disk, taken over again
# after "Keep online only", nothing downloaded twice). Once per answer to the
# unkeep question (DESKTOP_UNKEEP, "1 0": leave the local copy, then move it
# to the Trash), each against a server of its own. Then dragging files out
# (dragout-e2e.mjs), the window without a server (offline-e2e.mjs,
# offline-lang-e2e.mjs in a language pack's language, and
# offline-kill-e2e.mjs: the app killed with work the server has not seen) and
# "Send to filex" (send-e2e.mjs), each against one more (DESKTOP_SUITES: which
# suites follow, empty for none). Playwright image: it has Electron's libraries
# and xvfb-run.
#
# One script, three callers:
#   - ci.yml's `Desktop keep-e2e (Linux x64)` part (#514), the release's
#     gate: as the runner's user, after a step that installed the packages
#     below; DESKTOP_SRC, JOB_OUT and DESKTOP_WORK name the runner's paths;
#   - the chain's `desktop` job (plan.mjs: the full and nightly profiles, a
#     targeted run with CHAIN_DESKTOP=1), as root in the job's container:
#     the tree at /w/src, its bin/filex, what it keeps in /w/run/out/desktop;
#     the quick answer before a release;
#   - a `full` release on Linux (scripts/release/gates/desktop-keep.mjs), which
#     starts this image itself with the release checkout at its own path and
#     sets DESKTOP_SRC, DESKTOP_BIN, JOB_OUT and DESKTOP_USER (uid:gid): the
#     packages are installed as root, everything else runs as that user, so
#     nothing in the checkout is left to root.
#
# What Linux needs that Windows does not (ci.yml's Windows parts run
# packaging/windows-lab/keep.ps1):
#   - a Secret Service: dbus and gnome-keyring, unlocked with a throwaway
#     password that is NOT empty. With an empty one no login keyring is made,
#     the app's safeStorage waits on a prompt nobody sees, and the run ends
#     on "firstWindow: Timeout" (lesson #2388);
#   - Playwright's Electron loader appends --password-store=basic and
#     --use-mock-keychain, which make safeStorage plain text, and the app
#     (rightly) refuses to sign in on that. The run drives the app with a
#     COPY of playwright-core whose loader leaves those two out
#     (FILEX_E2E_PLAYWRIGHT_CORE, desktop/scripts/lib/harness.mjs); the
#     tree's own package is never edited (lesson #2266);
#   - `gio` (libglib2.0-bin): Electron's shell.trashItem calls `gio trash`,
#     and without it the Trash answer fails in silence (lesson #2389);
#   - ELECTRON_DISABLE_SANDBOX=1: Chromium's sandbox needs namespaces a
#     container does not give.
# The storage is made the way every runner of keep-e2e makes it
# (desktop/scripts/lib/keep-storage.mjs): item-level access control on, as
# the own-folder phase needs (lesson #2389).
. "$(dirname "${BASH_SOURCE[0]}")/common.sh"
SRC="${DESKTOP_SRC:-/w/src}"
BIN="${DESKTOP_BIN:-$SRC/bin/filex}"
PORT="${DESKTOP_PORT:-5290}"
ANSWERS="${DESKTOP_UNKEEP-1 0}"
SUITES="${DESKTOP_SUITES-dragout-e2e offline-e2e offline-kill-e2e offline-lang-e2e send-e2e}"
WORK="${DESKTOP_WORK:-/tmp/desktop-$JOB}"

if [ "$(id -u)" = 0 ] && [ "${DESKTOP_DROPPED:-}" != 1 ]; then
  # One name at a time: `command -v a b c` answers for the last name alone.
  apt=0
  for t in dbus-launch gnome-keyring-daemon gio unzip; do command -v "$t" > /dev/null || apt=1; done
  if [ "$apt" = 1 ]; then
    echo "apt: dbus-x11 gnome-keyring libsecret-1-0 libglib2.0-bin unzip"
    (export DEBIAN_FRONTEND=noninteractive; apt-get update -qq && apt-get install -y -qq --no-install-recommends dbus-x11 gnome-keyring libsecret-1-0 libglib2.0-bin unzip) > "$OUT/apt.out" 2>&1 || {
      tail -20 "$OUT/apt.out"
      summary "apt=1"
      exit 1
    }
  fi
  if [ -n "${DESKTOP_USER:-}" ] && [ "${DESKTOP_USER%%:*}" != 0 ]; then
    chown "$DESKTOP_USER" "$OUT"
    exec setpriv --reuid="${DESKTOP_USER%%:*}" --regid="${DESKTOP_USER##*:}" --clear-groups \
      env DESKTOP_DROPPED=1 bash "${BASH_SOURCE[0]}"
  fi
fi
for t in dbus-launch gnome-keyring-daemon gio unzip xvfb-run node corepack; do
  command -v "$t" > /dev/null || { echo "no $t in this image"; summary "tools=1"; exit 1; }
done
[ -x "$BIN" ] || { echo "no server binary $BIN: the build did not make it"; summary "bin=1"; exit 1; }

mkdir -p "$WORK/home" "$WORK/shim"
export HOME="$WORK/home"
export XDG_CONFIG_HOME="$WORK/home/.config"
export COREPACK_HOME="${COREPACK_HOME:-$WORK/home/corepack}"
export COREPACK_ENABLE_DOWNLOAD_PROMPT=0
export ELECTRON_DISABLE_SANDBOX=1
export CI=1
# pnpm as package.json pins it, through corepack, for a user who may not
# enable it (corepack enable writes beside node).
printf '#!/bin/sh\nexec corepack pnpm "$@"\n' > "$WORK/shim/pnpm"
chmod +x "$WORK/shim/pnpm"
export PATH="$WORK/shim:$PATH"
cd "$SRC" || exit 1
echo "node $(node --version), pnpm $(pnpm --version), $(id -un 2>/dev/null || id -u)"

EDIR=$(cd desktop && node -p 'require("path").dirname(require.resolve("electron/package.json"))') || { summary "electron=1"; exit 1; }
if [ ! -f "$EDIR/path.txt" ] || [ ! -e "$EDIR/dist/$(cat "$EDIR/path.txt" 2>/dev/null)" ]; then
  node "$EDIR/install.js" > "$OUT/electron-install.out" 2>&1 || { tail -20 "$OUT/electron-install.out"; summary "electron=1"; exit 1; }
fi
ELECTRON="$(cat "$EDIR/dist/version" 2>/dev/null || node -p "require('$EDIR/package.json').version")"
echo "electron $ELECTRON"

PWSRC=$(node -e '
const fs = require("fs"), path = require("path");
const pnpm = path.join(process.argv[1], "node_modules/.pnpm");
const d = fs.readdirSync(pnpm).find((x) => x.startsWith("playwright-core@"));
if (!d) process.exit(1);
console.log(path.join(pnpm, d, "node_modules/playwright-core"));
' "$SRC") || { echo "no playwright-core in $SRC/node_modules/.pnpm"; summary "playwright=1"; exit 1; }
rm -rf "$WORK/pwcore"
mkdir -p "$WORK/pwcore"
cp -rL "$PWSRC" "$WORK/pwcore/playwright-core"
node -e '
const fs = require("fs");
const p = process.argv[1];
const s = fs.readFileSync(p, "utf8");
const a = "for (const arg of chromiumSwitches()) {";
const b = "for (const arg of chromiumSwitches().filter((x) => !/^--(password-store|use-mock-keychain)/.test(x))) {";
if (!s.includes(a)) { console.error("the Electron loader no longer has the loop this run filters: " + p); process.exit(3); }
fs.writeFileSync(p, s.replace(a, b));
' "$WORK/pwcore/playwright-core/lib/server/electron/loader.js" || { summary "loader=1"; exit 1; }
# Playwright finds Electron with require("electron/index.js") from where the
# copy lies, and adds its loader only when it does (an executablePath launches
# the app bare: no loader, and the app reads its own directory as a file to
# open). The app's own Electron, linked beside the copy.
mkdir -p "$WORK/pwcore/node_modules"
ln -sfn "$EDIR" "$WORK/pwcore/node_modules/electron"
export FILEX_E2E_PLAYWRIGHT_CORE="$WORK/pwcore/playwright-core"

(cd desktop && pnpm run build) > "$OUT/desktop-build.out" 2>&1 || { tail -30 "$OUT/desktop-build.out"; summary "desktop-build=1"; exit 1; }
(cd desktop && FILEX_CLI_BIN="$BIN" node scripts/fetch-cli.mjs) > "$OUT/fetch-cli.out" 2>&1 || { tail -20 "$OUT/fetch-cli.out"; summary "fetch-cli=1"; exit 1; }

cat > "$WORK/session.sh" <<'EOS'
#!/bin/bash
set -u
export XDG_CURRENT_DESKTOP=GNOME
eval "$(dbus-launch --sh-syntax)"
export $(printf '%s' desktop-throwaway-keyring | gnome-keyring-daemon --unlock --components=secrets 2> /dev/null | xargs) > /dev/null 2>&1 || true
sleep 1
echo "keyrings: $(ls "$HOME/.local/share/keyrings" 2> /dev/null | xargs)"
cd "$SRC/desktop" && timeout 1500 node --experimental-strip-types "scripts/$SUITE.mjs"
rc=$?
kill "$DBUS_SESSION_BUS_PID" 2> /dev/null
exit $rc
EOS

# one <suite> <name of the run> [answer to the unkeep question]
one() {
  local suite="$1" name="$2" answer="${3:-}" run="$WORK/run-$2" pid rc i pw
  rm -rf "$run"
  mkdir -p "$run/data" "$run/storage-docs"
  pw="kp-$(head -c 12 /dev/urandom | od -An -tx1 | tr -d ' \n')-9z"
  FILEX_DATA_DIR="$run/data" FILEX_LISTEN="127.0.0.1:$PORT" FILEX_PUBLIC_URL="http://127.0.0.1:$PORT" \
    FILEX_ADMIN_EMAIL=admin@example.com FILEX_ADMIN_PASSWORD="$pw" FILEX_E2E_VAULT=1 \
    FILEX_SECRET_KEY="desktop-e2e-$(head -c 16 /dev/urandom | od -An -tx1 | tr -d ' \n')" \
    "$BIN" serve > "$OUT/server-$name.log" 2>&1 &
  pid=$!
  for i in $(seq 1 90); do
    curl -sf "http://127.0.0.1:$PORT/healthz" > /dev/null 2>&1 && break
    kill -0 "$pid" 2> /dev/null || break
    sleep 1
  done
  if ! curl -sf "http://127.0.0.1:$PORT/healthz" > /dev/null 2>&1; then
    echo "filex serve did not come up on :$PORT"
    tail -30 "$OUT/server-$name.log"
    kill "$pid" 2> /dev/null
    return 2
  fi
  if ! SERVER="http://127.0.0.1:$PORT" EMAIL=admin@example.com PASSWORD="$pw" STORE="$run/storage-docs" \
    node desktop/scripts/lib/keep-storage.mjs; then
    kill "$pid" 2> /dev/null
    return 2
  fi
  FILEX_SERVER="http://127.0.0.1:$PORT" FILEX_EMAIL=admin@example.com FILEX_PASSWORD="$pw" FILEX_STORAGE=docs FILEX_STORE_DIR="$run/storage-docs" \
    FILEX_TEST_DIALOG_CHOICE="$answer" SRC="$SRC" SUITE="$suite" \
    xvfb-run -a bash "$WORK/session.sh" > "$OUT/$suite${answer:+-$answer}.out" 2>&1
  rc=$?
  kill "$pid" 2> /dev/null
  wait "$pid" 2> /dev/null
  return $rc
}

OWN="own folder|nothing is made under its uid|its files land in the folder of that name|keeping it again while kept|leaving the local copy ends the pair|kept again, it takes over|the new pair syncs into that folder|what the first Keep brought"
all=0
line="electron=$ELECTRON"
for answer in $ANSWERS; do
  case "$answer" in 0|1) ;; *) echo "DESKTOP_UNKEEP: \"$answer\" is not 0 or 1"; summary "unkeep=2"; exit 2 ;; esac
  echo "keep-e2e, unkeep answer $answer"
  one keep-e2e "$answer" "$answer"
  rc=$?
  f="$OUT/keep-e2e-$answer.out"
  grep -E '^(PASS|FAIL)  |^==== ' "$f" 2> /dev/null || tail -40 "$f"
  pass=$(grep -c '^PASS  ' "$f" 2> /dev/null)
  fail=$(grep -c '^FAIL  ' "$f" 2> /dev/null)
  ownp=$(grep -E "^PASS  .*($OWN)" "$f" 2> /dev/null | wc -l)
  ownf=$(grep -E "^FAIL  .*($OWN)" "$f" 2> /dev/null | wc -l)
  [ "$rc" = 0 ] && [ "${fail:-0}" = 0 ] && [ "${pass:-0}" -gt 0 ] && [ "$ownp" -gt 0 ] || all=1
  line="$line unkeep$answer=rc$rc,pass${pass:-0},fail${fail:-0},own${ownp}/$((ownp + ownf))"
done
# The other suites of the app that hold a release: each against a server of
# its own, signed in as the platform administrator.
for suite in $SUITES; do
  echo "$suite"
  one "$suite" "$suite"
  rc=$?
  f="$OUT/$suite.out"
  grep -E '^(PASS|FAIL)  |^==== ' "$f" 2> /dev/null || tail -40 "$f"
  pass=$(grep -c '^PASS  ' "$f" 2> /dev/null)
  fail=$(grep -c '^FAIL  ' "$f" 2> /dev/null)
  [ "$rc" = 0 ] && [ "${fail:-0}" = 0 ] && [ "${pass:-0}" -gt 0 ] || all=1
  line="$line $suite=rc$rc,pass${pass:-0},fail${fail:-0}"
done
summary "$line"
exit $all
