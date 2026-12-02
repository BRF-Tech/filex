#!/usr/bin/env bash
# docker/test-entrypoint.sh - runs docker/entrypoint.sh in throwaway
# containers and checks which user and groups it starts filex with.
#
#   bash docker/test-entrypoint.sh
#   ENTRYPOINT_UNDER_TEST=/path/to/old/entrypoint.sh bash docker/test-entrypoint.sh
#
# Needs a Linux docker host. One preparation image, FILEX_TEST_PREFIX + "base"
# (default filex-entrytest-base), is built from alpine:3.24 (or
# ENTRYPOINT_TEST_IMAGE, e.g. ghcr.io/brf-tech/filex:<tag>) with su-exec and a
# stand-in for filex that prints the user it was started as; that build is
# the only step that uses the network (the default bridge, for apk). Every
# case then runs in a container named FILEX_TEST_PREFIX + "case<N>" with
# `--network none`, 512 MB and one CPU; render nodes are made with mknod, so
# no GPU is needed. At the end it removes its own containers and its image,
# by the prefix, and nothing else. No network or volume is created.
#
# Why it exists: `su-exec uid:gid` sets that one group and drops every other,
# so `-e PUID=1000 --group-add <render gid>` started filex without the render
# group and every hardware transcode failed with "Permission denied"
# (measured on 0.62.1, Intel UHD 770). The entrypoint keeps the render node's
# group and the container's own groups; these cases hold it to that, to
# touching nothing in /etc when there is nothing to keep, to keeping no group
# of a FILEX_MEDIA_RENDER_DEVICE outside /dev/dri, and to reading PUID=00 as
# root.
set -euo pipefail

HERE=$(cd "$(dirname "$0")" && pwd)
IMAGE=${ENTRYPOINT_TEST_IMAGE:-alpine:3.24}
UNDER_TEST=${ENTRYPOINT_UNDER_TEST:-$HERE/entrypoint.sh}
PREFIX=${FILEX_TEST_PREFIX:-filex-entrytest-}
case "$PREFIX" in
  "" | *[!a-z0-9_.-]*) echo "FILEX_TEST_PREFIX must be lower case letters, digits, '.', '_' or '-'" >&2; exit 2 ;;
esac
BASE="${PREFIX}base"
tmp=$(mktemp -d)
echo 0 > "$tmp/n"

# next_name prints a fresh container name; the counter lives in a file, so it
# also counts in the $(...) subshells the cases run in.
next_name() {
  local n
  n=$(( $(cat "$tmp/n") + 1 ))
  echo "$n" > "$tmp/n"
  echo "${PREFIX}case${n}"
}

cleanup() {
  local c
  for c in $(docker ps -a --format '{{.Names}}' | grep "^${PREFIX}" || true); do
    case "$c" in "$PREFIX"*) docker rm -f "$c" >/dev/null 2>&1 || true ;; esac
  done
  docker image rm "$BASE" >/dev/null 2>&1 || true
  rm -rf "$tmp"
}
trap cleanup EXIT

cat > "$tmp/Dockerfile" <<EOF
FROM $IMAGE
RUN (command -v su-exec >/dev/null 2>&1 || apk add --no-cache -q su-exec) \\
 && printf '%s\n' '#!/bin/sh' 'echo "RUN uid=\$(id -u) gid=\$(id -g) groups=\$(id -G | tr " " ",") home=\$HOME"' > /usr/local/bin/filex \\
 && chmod +x /usr/local/bin/filex
COPY in.sh /in.sh
EOF

cat > "$tmp/in.sh" <<'EOF'
#!/bin/sh
set -eu
cp /entrypoint.sh /usr/local/bin/docker-entrypoint.sh
chmod +x /usr/local/bin/docker-entrypoint.sh
if [ -n "${NODE_GID:-}" ]; then
  mkdir -p /dev/dri
  mknod /dev/dri/renderD128 c 226 128
  chgrp "$NODE_GID" /dev/dri/renderD128
  chmod 660 /dev/dri/renderD128
fi
for s in ${SETUP:-}; do
  case "$s" in
    kmem)
      mkdir -p /dev/dri
      mknod /dev/fake-kmem c 240 2
      chgrp 15 /dev/fake-kmem
      chmod 640 /dev/fake-kmem
      ;;
    sneaky)
      mkdir -p /dev/dri
      ln -s /dev/fake-kmem /dev/dri/sneaky
      ;;
    bypath)
      mkdir -p /dev/dri/by-path
      mknod /dev/dri/gpu-node c 226 200
      chgrp 992 /dev/dri/gpu-node
      chmod 660 /dev/dri/gpu-node
      ln -s ../gpu-node /dev/dri/by-path/pci-0000:00:02.0-render
      ;;
  esac
done
before=$(cat /etc/passwd /etc/group | md5sum)
/usr/local/bin/docker-entrypoint.sh serve
if [ "${TWICE:-}" = 1 ]; then
  /usr/local/bin/docker-entrypoint.sh serve
fi
if [ "$(cat /etc/passwd /etc/group | md5sum)" = "$before" ]; then echo "ETC same"; else echo "ETC changed"; fi
echo "PUIDLINES $(grep -c '^filex-puid:' /etc/passwd || true)"
echo "PUIDLINE $(grep '^filex-puid:' /etc/passwd || true)"
echo "GIDLINES $(grep -c '^filex-gid' /etc/group || true)"
echo "VIDEO $(grep '^video:' /etc/group || true)"
EOF

docker build -q -t "$BASE" "$tmp" >/dev/null

fail=0
run() {
  docker run --rm --name "$(next_name)" --network none --memory=512m --memory-swap=512m --cpus=1 \
    -v "$UNDER_TEST:/entrypoint.sh:ro" "$@" "$BASE" sh /in.sh 2>&1
}
has() {
  if grep -qE -- "$3" <<<"$2"; then
    echo "ok   $1: $3"
  else
    echo "FAIL $1: wanted /$3/ in:"
    sed 's/^/       /' <<<"$2"
    fail=1
  fi
}
hasnt() {
  if grep -qE -- "$3" <<<"$2"; then
    echo "FAIL $1: did not want /$3/ in:"
    sed 's/^/       /' <<<"$2"
    fail=1
  else
    echo "ok   $1: not $3"
  fi
}

out=$(run -e NODE_GID=991)
has "root, no PUID" "$out" '^RUN uid=0 gid=0 '
has "root, no PUID" "$out" '^ETC same$'

out=$(run -e PUID=1000 -e PGID=1000)
has "PUID, nothing to keep" "$out" '^RUN uid=1000 gid=1000 groups=1000 home=/$'
has "PUID, nothing to keep" "$out" '^ETC same$'

out=$(run -e PUID=1000 -e PGID=1000 -e NODE_GID=991)
has "PUID + render node" "$out" '^RUN uid=1000 gid=1000 groups=1000,991 home=/$'
has "PUID + render node" "$out" '^PUIDLINES 1$'
has "PUID + render node" "$out" '^GIDLINES 1$'

out=$(run -e PUID=1000 -e PGID=1000 -e NODE_GID=991 -e TWICE=1)
has "PUID + render node, started twice" "$out" '^PUIDLINES 1$'
has "PUID + render node, started twice" "$out" '^GIDLINES 1$'
hasnt "PUID + render node, started twice" "$out" 'groups=1000,991,991'

out=$(run -e PUID=1000 -e PGID=1000 --group-add 1234 --group-add 6)
has "PUID + --group-add" "$out" '^RUN uid=1000 gid=1000 groups=1000,1234 home=/$'

out=$(run -e PUID=1000 -e PGID=1000 -e NODE_GID=27)
has "PUID + render node in root's own group" "$out" '^RUN uid=1000 gid=1000 groups=1000,27 home=/$'
has "PUID + render node in root's own group" "$out" '^VIDEO video:x:27:root,filex-puid$'
has "PUID + render node in root's own group" "$out" '^GIDLINES 0$'

out=$(run -e PUID=1000 -e PGID=991 -e NODE_GID=991)
has "PGID is the render group" "$out" '^RUN uid=1000 gid=991 groups=991 home=/$'
has "PGID is the render group" "$out" '^ETC same$'

out=$(run -e PUID=1000 -e PGID=1000 -e SETUP=kmem -e FILEX_MEDIA_RENDER_DEVICE=/dev/fake-kmem)
has "FILEX_MEDIA_RENDER_DEVICE outside /dev/dri" "$out" '^RUN uid=1000 gid=1000 groups=1000 home=/$'
has "FILEX_MEDIA_RENDER_DEVICE outside /dev/dri" "$out" 'is not a device under /dev/dri/'
has "FILEX_MEDIA_RENDER_DEVICE outside /dev/dri" "$out" '^ETC same$'

out=$(run -e PUID=1000 -e PGID=1000 -e SETUP=kmem -e FILEX_MEDIA_RENDER_DEVICE=/dev/dri/../fake-kmem)
has "FILEX_MEDIA_RENDER_DEVICE /dev/dri/../" "$out" '^RUN uid=1000 gid=1000 groups=1000 home=/$'

out=$(run -e PUID=1000 -e PGID=1000 -e "SETUP=kmem sneaky" -e FILEX_MEDIA_RENDER_DEVICE=/dev/dri/sneaky)
has "FILEX_MEDIA_RENDER_DEVICE a link out of /dev/dri" "$out" '^RUN uid=1000 gid=1000 groups=1000 home=/$'

out=$(run -e PUID=1000 -e PGID=1000 -e SETUP=bypath -e FILEX_MEDIA_RENDER_DEVICE=/dev/dri/by-path/pci-0000:00:02.0-render)
has "FILEX_MEDIA_RENDER_DEVICE a by-path link" "$out" '^RUN uid=1000 gid=1000 groups=1000,992 home=/$'

out=$(run -e PUID=00 -e PGID=00 -e NODE_GID=991)
has "PUID=00 is root" "$out" '^RUN uid=0 gid=0 '
has "PUID=00 is root" "$out" '^ETC same$'

out=$(run -e PUID=01000 -e PGID=01000 -e NODE_GID=991)
has "PUID=01000 is 1000" "$out" '^RUN uid=1000 gid=1000 groups=1000,991 home=/$'
has "PUID=01000 is 1000" "$out" '^PUIDLINE filex-puid:x:1000:1000:'

out=$(run -e PUID=1000 -e PGID=0)
has "PGID=0 runs, and says so" "$out" '^RUN uid=1000 gid=0 '
has "PGID=0 runs, and says so" "$out" 'PGID=0 runs filex in root'

docker run --rm --name "$(next_name)" --network none --memory=512m --memory-swap=512m --cpus=1 "$BASE" cat /etc/passwd > "$tmp/passwd"
docker run --rm --name "$(next_name)" --network none --memory=512m --memory-swap=512m --cpus=1 "$BASE" cat /etc/group > "$tmp/group"
out=$(run -e PUID=1000 -e PGID=1000 -e NODE_GID=991 -v "$tmp/passwd:/etc/passwd:ro" -v "$tmp/group:/etc/group:ro")
has "read-only /etc" "$out" '^RUN uid=1000 gid=1000 groups=1000 home=/$'
has "read-only /etc" "$out" 'cannot be written'

if [ "$fail" = 0 ]; then echo "PASS docker/test-entrypoint.sh"; else echo "FAILED docker/test-entrypoint.sh"; fi
exit "$fail"
