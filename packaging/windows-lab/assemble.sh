#!/bin/sh
# Assembles the public lab repository (BRF-Tech/filex-windows-lab) from this
# tree: the cloudfiles package with its import paths rewritten, the harness
# files beside this script, and a go.mod with the versions backend/go.mod
# uses. Run it on the build machine (it runs `go mod tidy`), never on a
# desktop:
#
#   sh packaging/windows-lab/assemble.sh <filex checkout> <empty output dir> [backend file list]
#
# With a backend file list (`git ls-files -z backend`, NUL-separated), the
# whole backend goes to backend/ as well, for e2e.yml, mount.yml and webdav.yml: the
# tracked files only, rewritten the way scripts/export-public.sh (section 3, convert())
# rewrites the public repository's, so it builds as github.com/brf-tech/filex.
# Before pushing, `scripts/export-public.sh --scan-only <lab checkout>`
# must pass: the same refusals as a release export.
#
# Which filex commit a lab copy came from is recorded in the filex task, not
# in the public repository (a private commit id means nothing there).
set -eu
SRC="$1"
OUT="$2"
BACKEND_LIST="${3:-}"
[ -n "$SRC" ] && [ -n "$OUT" ] && [ "$OUT" != "/" ] || { echo "usage: assemble.sh <filex checkout> <empty output dir>" >&2; exit 2; }
[ -f "$SRC/backend/go.mod" ] || { echo "$SRC is not a filex checkout" >&2; exit 2; }
mkdir -p "$OUT"
[ -z "$(ls -A "$OUT")" ] || { echo "$OUT is not empty" >&2; exit 2; }

# The filex Go module is read from backend/go.mod, never written here. In
# this repository it names the private forge, which must not reach the public
# repository (the export's pre-push gate refuses this file when it does: the
# nightly of 2026-12-10, task #467); in the public repository the export has
# already made it the public module. Read, it is right in both trees.
MOD=$(awk '$1 == "module" { print $2; exit }' "$SRC/backend/go.mod")
REPO=${MOD%/backend}
case "$REPO" in
  */*/*) ;;
  *) REPO="" ;;
esac
[ -n "$REPO" ] && [ "$REPO/backend" = "$MOD" ] || { echo "$SRC/backend/go.mod: module '$MOD' is not <host>/<owner>/<project>/backend" >&2; exit 2; }
FORGE=${REPO%/*}
HOST=${REPO%%/*}
PUBLIC=github.com/brf-tech/filex

OLD=$MOD/internal/cloudfiles
NEW=github.com/BRF-Tech/filex-windows-lab/cloudfiles

cp -R "$SRC/backend/internal/cloudfiles" "$OUT/cloudfiles"
find "$OUT/cloudfiles" -name '*.go' -exec sed -i "s#$OLD#$NEW#g" {} +
if grep -rq -e "$FORGE" "$OUT/cloudfiles"; then
  echo "a filex import is left in the copy:" >&2
  grep -rn -e "$FORGE" "$OUT/cloudfiles" >&2
  exit 1
fi

mkdir -p "$OUT/.github/workflows"
cp "$SRC/packaging/windows-lab/spike.yml" "$OUT/.github/workflows/spike.yml"
cp "$SRC/packaging/windows-lab/spike.ps1" "$SRC/packaging/windows-lab/verb.ps1" "$SRC/packaging/windows-lab/README.md" "$OUT/"
# The desktop app's keep-e2e (keep.yml) checks filex out from its public
# repository at the ref it is given: only its runner goes here.
cp "$SRC/packaging/windows-lab/keep.yml" "$OUT/.github/workflows/keep.yml"
cp "$SRC/packaging/windows-lab/keep.ps1" "$SRC/desktop/scripts/lib/keep-storage.mjs" "$OUT/"
# "Send to filex" (sendto.yml): filex's own installer, from a public commit or a release.
cp "$SRC/packaging/windows-lab/sendto.yml" "$OUT/.github/workflows/sendto.yml"
cp "$SRC/packaging/windows-lab/sendto.ps1" "$SRC/packaging/windows-lab/senddrop.ps1" "$OUT/"

if [ -n "$BACKEND_LIST" ]; then
  [ -f "$BACKEND_LIST" ] || { echo "no backend file list $BACKEND_LIST" >&2; exit 2; }
  if tr '\0' '\n' < "$BACKEND_LIST" | grep -v '^backend/' | grep -q .; then
    echo "the backend file list names files outside backend/" >&2
    exit 2
  fi
  (cd "$SRC" && tar --null -cf - -T "$BACKEND_LIST") | tar -xf - -C "$OUT"
  # export-public.sh convert(), in its order: the addresses people must
  # reach kept, the GitLab routes translated, the module renamed, the
  # project's own host names replaced. The forge's names are backend/go.mod's
  # (dots escaped for sed). In the public repository the export has done all
  # of it already, and nothing of the private forge is left to look for.
  if [ "$REPO" != "$PUBLIC" ]; then
    R=$(printf '%s\n' "$REPO" | sed 's/[.]/\\./g')
    RH=$(printf '%s\n' "$HOST" | sed 's/[.]/\\./g')
    RP=$(printf '%s\n' "${REPO#*/}" | sed 's/[.]/\\./g')
    grep -rlI -e "$HOST" -e 'example.com' "$OUT/backend" | while IFS= read -r f; do
      sed -i \
        -e 's#security@brf\.sh#@@FXKEEP1@@#g' -e 's#hello@brf\.sh#@@FXKEEP2@@#g' -e 's#helm\.brf\.sh#@@FXKEEP3@@#g' \
        -e "s#git@$RH:$RP\\.git#https://github.com/brf-tech/filex.git#g" \
        -e "s#registry\\.$R#ghcr.io/brf-tech/filex#g" \
        -e "s#$R/-/merge_requests#github.com/BRF-Tech/filex/pulls#g" \
        -e "s#$R/-/pipelines#github.com/BRF-Tech/filex/actions#g" \
        -e "s#$R/-/#github.com/BRF-Tech/filex/#g" \
        -e "s#$R#github.com/brf-tech/filex#g" \
        -e 's#brf\.sh#example.com#g' \
        -e 's#@@FXKEEP1@@#security@brf.sh#g' -e 's#@@FXKEEP2@@#hello@brf.sh#g' -e 's#@@FXKEEP3@@#helm.brf.sh#g' \
        "$f"
    done
    if grep -rIl -e "$FORGE" "$OUT/backend"; then
      echo "a private module path is left in backend/ (above)" >&2
      exit 1
    fi
  fi
  mkdir -p "$OUT/backend/embed/admin" "$OUT/backend/embed/web"
  : > "$OUT/backend/embed/admin/.keep"
  : > "$OUT/backend/embed/web/.keep"
  (cd "$OUT/backend" && env CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go vet ./cmd/filex/ ./internal/ondemand/ ./internal/cloudfiles/... && env CGO_ENABLED=0 GOOS=windows GOARCH=arm64 go build -o /dev/null ./cmd/filex/)
  cp "$SRC/packaging/windows-lab/e2e.yml" "$OUT/.github/workflows/e2e.yml"
  cp "$SRC/packaging/windows-lab/mount.yml" "$OUT/.github/workflows/mount.yml"
  cp "$SRC/packaging/windows-lab/webdav.yml" "$OUT/.github/workflows/webdav.yml"
  cp "$SRC/packaging/windows-lab/e2e.ps1" "$SRC/packaging/windows-lab/msix.ps1" "$SRC/packaging/windows-lab/mount.ps1" "$OUT/"
  cp "$SRC/packaging/windows-lab/webdav.ps1" "$SRC/packaging/windows-lab/savedialog.ps1" "$OUT/"
  cp -R "$SRC/packaging/windows-lab/davlog" "$OUT/davlog"
fi
cp "$SRC/LICENSE" "$OUT/LICENSE"

ver() { awk -v m="$1" '$1 == m { print $2; exit }' "$SRC/backend/go.mod"; }
GOVER=$(awk '$1 == "go" { print $2; exit }' "$SRC/backend/go.mod")
cat > "$OUT/go.mod" <<MOD
module github.com/BRF-Tech/filex-windows-lab

go $GOVER

require (
	github.com/go-ole/go-ole $(ver github.com/go-ole/go-ole)
	github.com/saltosystems/winrt-go $(ver github.com/saltosystems/winrt-go)
	golang.org/x/sys $(ver golang.org/x/sys)
)
MOD
(cd "$OUT" && go mod tidy && env CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go vet ./... && env CGO_ENABLED=0 GOOS=windows GOARCH=arm64 go build ./... && go test ./...)
echo "assembled $OUT"
