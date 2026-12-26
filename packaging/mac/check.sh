#!/bin/bash
# What only a Mac can answer about the desktop app, in one sitting (~30 min).
#
#   bash packaging/mac/check.sh [--skip-build]
#
# Builds the Mac App Store package without an Apple account (ad-hoc sealed,
# with the real entitlements), checks everything that can be checked without a
# person, then asks for the few things a person has to do. Answers go to
# packaging/mac/check-<date>.txt; nothing leaves the Mac, nothing is uploaded.
#
# Needs: macOS 13+, Xcode command line tools, Node 22, pnpm (corepack), Go, and
# a filex server to sign in to. Written for the system's bash 3.2.
set -u
cd "$(dirname "$0")/../.." || exit 1
ROOT=$(pwd)
OUT="$ROOT/packaging/mac/check-$(date +%Y%m%d-%H%M).txt"
FAILED=0

say() { printf '%s\n' "$*" | tee -a "$OUT"; }
ok() { say "ok    $*"; }
bad() { say "FAIL  $*"; FAILED=$((FAILED + 1)); }
check() { # check "what" command...
  what="$1"
  shift
  if "$@" >/dev/null 2>&1; then ok "$what"; else bad "$what"; fi
}
LAST= # the answer to the last question: y, n or s
ask() { # ask "what to do and what to expect"
  printf '\n%s\n  [y] as expected  [n] not  [s] skip: ' "$1"
  read -r a
  case "$a" in
    y*) LAST=y; ok "by hand: $1" ;;
    s*) LAST=s; say "skip  by hand: $1" ;;
    *)
      LAST=n
      printf '  what happened: '
      read -r why
      bad "by hand: $1 -> $why"
      ;;
  esac
}

[ "$(uname)" = Darwin ] || { echo "this needs a Mac"; exit 1; }
say "macOS $(sw_vers -productVersion) $(uname -m), $(git rev-parse --short HEAD)"

if [ "${1:-}" != --skip-build ]; then
  corepack enable >/dev/null 2>&1
  pnpm install --frozen-lockfile || exit 1
  (cd desktop && pnpm run dist:mas:adhoc) || { bad "dist:mas:adhoc"; exit 1; }
fi

APP=$(ls -d "$ROOT"/desktop/release/mas-dev*/filex.app 2>/dev/null | head -1)
[ -d "$APP" ] || { bad "no filex.app under desktop/release/mas-dev*"; exit 1; }
say "app: $APP"

# ── the package ──
check "the seal holds" codesign --verify --deep --strict "$APP"
ENGINE="$APP/Contents/Resources/bin/filex"
for f in "$APP/Contents/MacOS/filex" "$ENGINE"; do
  archs=$(lipo -archs "$f" 2>/dev/null)
  case "$archs" in
    *x86_64*arm64* | *arm64*x86_64*) ok "both CPUs: $(basename "$f") ($archs)" ;;
    *) bad "both CPUs: $f ($archs)" ;;
  esac
done
ent() { codesign -d --entitlements - --xml "$1" 2>/dev/null; }
ent "$APP" | grep -q com.apple.security.app-sandbox && ok "the app is sandboxed" || bad "the app is sandboxed"
# Every other executable: sandboxed and inheriting, or the store refuses it.
find "$APP/Contents" -type f -perm -u+x -print0 | while IFS= read -r -d '' f; do
  file "$f" | grep -q 'Mach-O.*executable' || continue
  [ "$f" = "$APP/Contents/MacOS/filex" ] && continue
  ent "$f" | grep -q com.apple.security.inherit || echo "$f"
done >/tmp/filex-mas-noinherit.txt
if [ -s /tmp/filex-mas-noinherit.txt ]; then
  bad "helpers without the inherit entitlement:"
  tee -a "$OUT" </tmp/filex-mas-noinherit.txt
else ok "every helper inherits the sandbox"; fi
PLIST="$APP/Contents/Info.plist"
if /usr/libexec/PlistBuddy -c 'Print :CFBundleDocumentTypes' "$PLIST" >/dev/null 2>&1; then
  bad "Info.plist still declares document types"
else ok "Info.plist declares no document types"; fi
check "Info.plist declares filex://" /usr/libexec/PlistBuddy -c 'Print :CFBundleURLTypes:0:CFBundleURLSchemes' "$PLIST"

# ── does it open in the sandbox? ──
# ⚠ Electron's helpers find the app through a name the sandbox allows only for
# the team's application group. Sealed ad hoc there is no team: if the app ends
# at once here, sign with a free "Apple Development" certificate (Xcode →
# Settings → Accounts) and run `electron-builder --mac mas-dev --universal`
# before calling it a defect.
BOX="$HOME/Library/Containers/sh.brf.filex.desktop"
open -n "$APP"
sleep 12
PIDS=$(pgrep -f "$APP/Contents/MacOS/filex")
if [ -n "$PIDS" ]; then ok "it stays open"; else
  bad "it ended at once; the system's last words:"
  log show --last 2m --style compact --predicate 'process == "filex" OR eventMessage CONTAINS "sh.brf.filex.desktop"' 2>/dev/null | tail -40 >>"$OUT"
fi
# One instance: a refused lock ends the app at start without a word, so an app
# that "ended at once" above may be this too.
if [ -n "$PIDS" ]; then
  open -n "$APP"
  sleep 8
  NOW=$(pgrep -f "$APP/Contents/MacOS/filex")
  if [ "$NOW" = "$PIDS" ]; then ok "a second start ends and leaves the first running (requestSingleInstanceLock)"
  else bad "a second start: before [$PIDS], after [$NOW] (requestSingleInstanceLock in the sandbox)"; fi
fi
if [ -d "$BOX/Data" ]; then ok "it lives in its container"; else bad "no container at $BOX"; fi

# ── by hand: the App Store copy ──
ask "Sign in through the browser; the browser hands the link back and the files show. (If another filex is installed, it may take the link: remove it first.)"
ask "App settings: no 'Mount as a drive', no 'Open documents with filex'; Updates says the App Store updates it."
# THE question: the sync engine is a child process. Apple says that it inherits
# the sandbox, and not that it inherits the folders the person picked.
#   A  the engine reaches what the app has open (nothing more to do)
#   B  the engine opens the app's bookmarks itself (backend/internal/macfolders)
REACH=y
folders() { # folders "A or B": sync, then again after a restart
  ask "[$1] App settings > Sync a folder: make a new folder in the dialog, pick it, pair a small server folder. The files arrive in Finder."
  [ "$LAST" = y ] || { REACH=$LAST; return; }
  ask "[$1] Add a second synced folder: both keep syncing (a file made in either reaches the server)."
  [ "$LAST" = y ] || REACH=$LAST
  ask "[$1] Quit filex from its menu, open it again: no dialog, and both folders still sync."
  # A no stays a no; one that was skipped leaves the answer open.
  [ "$LAST" = y ] || [ "$REACH" = n ] || REACH=$LAST
}
folders A
if [ "$REACH" = n ]; then
  say "A does not work here; building the engine that opens the folders itself (B)"
  printf 'Remove the synced folders in filex, quit it from its menu, then press Enter: '
  read -r _
  if (cd desktop && FILEX_CLI_BOOKMARKS=1 pnpm run dist:mas:adhoc); then
    check "[B] the seal holds" codesign --verify --deep --strict "$APP"
    # The engine says on its standard error which folder it could not open.
    LOGS="$BOX/Data/Library/Application Support/@brftech/filex-desktop/logs"
    open -n "$APP"
    sleep 12
    REACH=y
    folders B
    grep -h 'is not open to the sync engine' "$LOGS"/*.log 2>/dev/null | tail -10 | tee -a "$OUT"
    if [ "$REACH" = y ]; then
      say "RESULT: B. Add --bookmarks to fetch-cli in the dist:mas scripts of desktop/package.json."
    elif [ "$REACH" = s ]; then say "RESULT: not A; B not measured."
    else
      say "RESULT: neither A nor B. The bookmark has to be one without a scope, made by the app (a small native module), or the store copy syncs in its own container only."
    fi
  else bad "[B] the build"; fi
elif [ "$REACH" = y ]; then say "RESULT: A. The engine reaches the picked folders; B is not needed."
else say "RESULT: not measured."; fi
ask "Explorer > Keep on this computer on a folder: the dialog opens in your home folder, the folder arrives."
ask "Remove one synced folder, choosing the Trash where asked: the copy is in the Trash."
ask "Download a file: it is in Downloads. Print a PDF: the dialog comes."
ask "Drag a small file onto the desktop: whole file. Drag a large one: nothing is left behind there, and it can be dragged once it is prepared."
ask "Start at sign-in: turn it on, sign out of macOS and in again: filex is in the menu bar with no window."
if pgrep -f "$ENGINE" >/dev/null; then ok "the sync engine is running"; else bad "the sync engine is not running"; fi
log show --last 30m --style compact --predicate 'sender == "Sandbox" AND eventMessage CONTAINS "filex"' 2>/dev/null | grep -i deny | sort | uniq -c | sort -rn | head -40 >/tmp/filex-mas-deny.txt
say "what the sandbox refused (each line is something to hide or to ask for):"
tee -a "$OUT" </tmp/filex-mas-deny.txt

# ── by hand: the ordinary (dmg) copy ──
if [ -f desktop/src/send-menu.ts ]; then
  printf '\nNow the ordinary build: cd desktop && pnpm run dist:mac, open the dmg, drag filex to Applications, sign in.\n'
  ask "App settings: turn on 'Send to filex' in Finder. Finder > select three files > right click > Quick Actions (or Services) > Send to filex: ONE window with the folder chooser; the files are uploaded."
  ask "The same with filex quit, and with a folder."
  ask "Turn it off again: the menu item is gone."
  # A long selection reaches the running app through its second start: whole?
  # (Linux hands over 15,000 files, 1.7 MB; macOS has never been measured.)
  DMG=/Applications/filex.app/Contents/MacOS/filex
  LOG="$HOME/Library/Application Support/@brftech/filex-desktop/logs/filex-desktop.log"
  if [ -x "$DMG" ] && pgrep -f "$DMG" >/dev/null; then
    MANY=$(mktemp -d /tmp/filex-many.XXXXXX)
    LONG=$(printf 'n%.0s' $(seq 1 90))
    for n in 200 1000 3000; do
      rm -f "$MANY"/*.txt
      i=0
      while [ $i -lt $n ]; do i=$((i + 1)); : >"$MANY/$LONG-$i.txt"; done
      "$DMG" --send "$MANY"/*.txt >/dev/null 2>&1 &
      sleep 8
      got=$(grep 'files handed over by the system' "$LOG" 2>/dev/null | tail -1 | sed -n 's/.*"items": *\([0-9]*\).*/\1/p')
      if [ "$got" = "$n" ]; then ok "$n long names in one selection all arrive"; else bad "$n long names in one selection: ${got:-none} arrived"; fi
      printf '  cancel the question in filex, then press Enter: '
      read -r _
    done
    say "the test files are in $MANY"
  else say "skip  a long selection: /Applications/filex.app is not running"; fi
fi
ask "Ordinary build: drag a server folder onto the desktop: it arrives as a whole ZIP and opens."
ask "Ordinary build: drag a file over 25 MB onto the desktop: a stand-in, then the whole file, with progress in filex."
ask "Ordinary build: drag a small picture into Mail or Notes: the picture itself arrives."

say ""
say "$FAILED not as expected. Written to $OUT"
echo "Close filex and, to clean up, delete $BOX and desktop/release yourself."
[ "$FAILED" = 0 ]
