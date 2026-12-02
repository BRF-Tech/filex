#!/bin/sh
# filex container entrypoint — decides which user the server runs as.
#
# ⚠⚠ Until v0.36.0 there was no entrypoint at all: the image ran `filex` as
# root, and it did so while ALSO installing `su-exec` and creating a `filex`
# account it never used — the pieces for dropping privilege were in the image
# and nothing called them. What a reader saw was that `/data` came back
# root-owned on the host, so deleting one's own data directory needed `sudo`,
# and none of the eleven deploy manifests said a word about it.
#
# The rule here, and the reason for its shape:
#
#   1. Already unprivileged (`docker run --user`, compose `user:`, Kubernetes
#      `runAsUser`) — run as we are. We cannot chown anything anyway, and a
#      failed chown must not stop the server.
#   2. Root, and no PUID/PGID — run as root, exactly as every earlier image
#      did. ⚠ This is the important one: an existing install whose `/data` is
#      full of root-owned files keeps working, untouched, on upgrade. Dropping
#      privilege by default would leave every one of them unable to open its
#      own database.
#   3. Root, with PUID/PGID — take ownership of the data directory (once) and
#      drop to that uid/gid. Opting in is the operator's decision.
#      ⚠ Dropping keeps two kinds of supplementary group (keep_groups below):
#      the group of each GPU render node in /dev/dri, and the groups the
#      container was started with (`--group-add`, compose `group_add`,
#      Kubernetes `supplementalGroups`/`fsGroup`). `su-exec uid:gid` sets the
#      one group and nothing else, so `-e PUID=1000 --group-add <render gid>`
#      used to start filex without the render group, every hardware transcode
#      failed with "Permission denied" and the app fell back to the processor
#      (measured on 0.62.1, Intel UHD 770: groups=1000). With groups to keep,
#      filex starts under a name (`filex-puid`, written into /etc/passwd and
#      /etc/group at every start) so su-exec's initgroups keeps them; with
#      none, nothing in /etc is touched and the drop is the same as before.
#
# ⚠ Only the DATA directory is chowned. The folders holding the operator's
# files are not ours to re-own: a storage may be a network mount, may be shared
# with other software, and may be enormous. If filex cannot write there after
# you set PUID, fix the permissions on that folder — that is a deliberate line.
#
# ⚠ This script runs as tini's child (the Dockerfiles' ENTRYPOINT), and every
# branch ends in `exec`, so filex REPLACES it: tini forwards SIGTERM to its
# child, and that child has to be filex, not a shell waiting on it.
set -eu

BIN=/usr/local/bin/filex
DATA="${FILEX_DATA_DIR:-/data}"

if [ "$(id -u)" != "0" ]; then
  # Case 1. PUID here would be a lie — we have no way to become anyone else —
  # so say so rather than appearing to honour it.
  if [ -n "${PUID:-}${PGID:-}" ]; then
    echo "filex: PUID/PGID ignored — the container is already running as uid $(id -u)." >&2
  fi
  exec "$BIN" "$@"
fi

if [ -z "${PUID:-}" ] && [ -z "${PGID:-}" ]; then
  exec "$BIN" "$@"                       # Case 2: unchanged, root.
fi

# Case 3.
uid="${PUID:-1000}"
gid="${PGID:-$uid}"

case "$uid$gid" in
  *[!0-9]*)
    echo "filex: PUID/PGID must be numeric (got PUID='${PUID:-}' PGID='${PGID:-}')." >&2
    exit 1
    ;;
esac
# ⚠ Leading zeros off: `PUID=00` is root, and compared as text it was not
# "0", so it went on to chown and to write an account with uid "00" that
# su-exec then ran as root anyway.
while [ -n "${uid#0}" ] && [ "${uid#0}" != "$uid" ]; do uid=${uid#0}; done
while [ -n "${gid#0}" ] && [ "${gid#0}" != "$gid" ]; do gid=${gid#0}; done
if [ "$uid" = "0" ]; then
  exec "$BIN" "$@"                       # PUID=0 is "stay root", not an error.
fi
if [ "$gid" = "0" ]; then
  # Allowed, as it always was (refusing would stop installs that run so):
  # said, because group 0 opens what root's group may.
  echo "filex: PGID=0 runs filex in root's group (gid 0) and gives it what that group may open; set PGID to a group of its own." >&2
fi

mkdir -p "$DATA"

# ⚠ Guarded, not unconditional: `chown -R` over a data directory carrying a
# large thumbnail cache costs real time on every single boot, and after the
# first one the answer never changes.
#
# ⚠⚠ The guard is a MARKER FILE and not the directory's own owner, and that is
# not fussiness — the obvious `stat -c %u "$DATA"` check is wrong for the most
# common layout there is. `-v ./data:/data` after the operator ran `mkdir data`
# gives a directory owned by the host user with root-owned files inside it: the
# owner check passes, the chown is skipped, and filex cannot open its database.
# Measured on the published image before this file existed. The marker records
# what the tree was actually last chowned TO, which is the question being asked.
MARK="$DATA/.filex-uid"
if [ "$(cat "$MARK" 2>/dev/null || echo none)" != "${uid}:${gid}" ]; then
  echo "filex: taking ownership of $DATA for ${uid}:${gid} (once)…" >&2
  chown -R "${uid}:${gid}" "$DATA"
  printf '%s' "${uid}:${gid}" > "$MARK"
  chown "${uid}:${gid}" "$MARK"
fi

# keep_groups GID prints, one a line, the supplementary groups filex keeps
# when it drops to PUID/PGID (GID itself and 0 left out):
#   - the group of every render node in /dev/dri, and of the node
#     FILEX_MEDIA_RENDER_DEVICE names: the one a hardware transcode opens.
#     So `--device /dev/dri` alone is enough, no `--group-add`. ⚠ Only a
#     character device under /dev/dri/ once links are followed (`by-path`
#     links are fine): FILEX_MEDIA_RENDER_DEVICE=/dev/kmem, a tty, a disk or
#     /dev/dri/../sda would otherwise hand filex that device's group;
#   - the groups this container was started with beyond root's own. root's
#     own are 0 and its memberships in the image's /etc/group (bin, daemon,
#     sys, adm, disk, wheel, floppy, dialout, tape, video on Alpine): `disk`
#     reads raw block devices, so those stay behind, even when a
#     `--group-add` names one of them.
keep_groups() {
  own=" 0 $(awk -F: '{ n = split($4, m, ","); for (i = 1; i <= n; i++) if (m[i] == "root") printf "%s ", $3 }' /etc/group)"
  {
    for node in /dev/dri/renderD* "${FILEX_MEDIA_RENDER_DEVICE:-}"; do
      real=$(readlink -f "$node" 2>/dev/null || true)
      case "$real" in
        /dev/dri/*) if [ -c "$real" ]; then stat -L -c %g "$real"; fi ;;
        *)
          if [ "$node" = "${FILEX_MEDIA_RENDER_DEVICE:-}" ] && [ -e "$node" ]; then
            echo "filex: FILEX_MEDIA_RENDER_DEVICE=$node is not a device under /dev/dri/, so its group is not kept." >&2
          fi
          ;;
      esac
    done
    for g in $(id -G); do
      case "$own " in
        *" $g "*) ;;
        *) echo "$g" ;;
      esac
    done
  } | awk -v skip="$1" '$1 != skip && $1 != 0 && !seen[$1]++'
}

# keep_user UID GID GROUPS writes the account `filex-puid` (UID, primary
# group GID, the home of the account UID already has, else /) and lists it
# in each group of GROUPS, adding `filex-gid<N>` for a number /etc/group has
# no line for. Written afresh at every start: a restarted container keeps its
# /etc, and PUID, PGID or the devices may differ from the last start. Fails
# when /etc cannot be written (a read-only root file system).
keep_user() {
  home=$(awk -F: -v u="$1" '$3 == u && $1 != "filex-puid" { print $6; exit }' /etc/passwd)
  awk -F: '$1 != "filex-puid"' /etc/passwd > /etc/passwd.filex-new &&
    echo "filex-puid:x:$1:$2::${home:-/}:/sbin/nologin" >> /etc/passwd.filex-new &&
    awk -F: -v OFS=: -v keep=" $(echo $3) " '
      $1 ~ /^filex-gid[0-9]+$/ { next }
      {
        n = split($4, m, ","); out = ""
        for (i = 1; i <= n; i++) if (m[i] != "" && m[i] != "filex-puid") out = out (out == "" ? "" : ",") m[i]
        if (index(keep, " " $3 " ")) { out = out (out == "" ? "" : ",") "filex-puid"; have[$3] = 1 }
        $4 = out
        print
      }
      END {
        n = split(keep, k, " ")
        for (i = 1; i <= n; i++) if (!(k[i] in have)) print "filex-gid" k[i], "x", k[i], "filex-puid"
      }' /etc/group > /etc/group.filex-new &&
    cat /etc/passwd.filex-new > /etc/passwd &&
    cat /etc/group.filex-new > /etc/group
  ok=$?
  rm -f /etc/passwd.filex-new /etc/group.filex-new
  return $ok
}

groups=$(keep_groups "$gid")
if [ -z "$groups" ]; then
  exec su-exec "${uid}:${gid}" "$BIN" "$@"       # Nothing to keep: as before, /etc untouched.
fi
if keep_user "$uid" "$gid" "$groups" 2>/dev/null; then
  exec su-exec filex-puid "$BIN" "$@"            # By name: initgroups keeps the groups.
fi
echo "filex: /etc/passwd cannot be written, so filex runs as ${uid}:${gid} without the groups $(echo $groups) (a GPU render node needing one cannot be opened); start the container as ${uid}:${gid} with those groups instead (docker --user and --group-add, Kubernetes runAsUser and supplementalGroups)." >&2
exec su-exec "${uid}:${gid}" "$BIN" "$@"
