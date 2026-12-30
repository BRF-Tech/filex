#!/bin/bash
# Does the password of an encrypted folder stay out of sight when the drive is a
# systemd service, as docs/CLI.md ("As a service") says?
#
#   sudo scripts/check-mount-credential.sh /path/to/filex
#
# Needs root, systemd 250 or later and fusermount3, so it runs on a throwaway
# machine and not in a container. It makes a server, an encrypted folder with a
# made-up password and a unit of its own, and takes them away again.
#
# A search that finds nothing proves nothing by itself: a canary goes the ways a
# password must not, and has to be found in each of them.
set -euo pipefail

filex=${1:?usage: check-mount-credential.sh /path/to/filex}
[ "$(id -u)" = 0 ] || { echo "run it as root"; exit 77; }
command -v fusermount3 >/dev/null || { echo "fusermount3 is not here"; exit 77; }
command -v systemd-creds >/dev/null || { echo "systemd-creds is not here"; exit 77; }

# Literal paths: they are deleted at the end.
if [ -e /var/tmp/filex-credential-test ] || [ -e /run/systemd/system/filex-credential-test.service ]; then
  echo "/var/tmp/filex-credential-test or its unit is there already; look at it and delete it"
  exit 1
fi
server=
cleanup() {
  systemctl stop filex-credential-test.service 2>/dev/null || true
  systemctl reset-failed filex-credential-test.service 2>/dev/null || true
  rm -f /run/systemd/system/filex-credential-test.service
  systemctl daemon-reload || true
  if [ -n "$server" ]; then
    kill "$server" 2>/dev/null || true
    wait "$server" 2>/dev/null || true
  fi
  if grep -q ' /var/tmp/filex-credential-test/drive ' /proc/self/mountinfo; then
    fusermount3 -uz /var/tmp/filex-credential-test/drive || true
  fi
  if grep -q ' /var/tmp/filex-credential-test/drive ' /proc/self/mountinfo; then
    echo "the drive is still attached; /var/tmp/filex-credential-test stays"
  else
    rm -rf /var/tmp/filex-credential-test
  fi
}
trap cleanup EXIT

mkdir -m 755 /var/tmp/filex-credential-test
cd /var/tmp/filex-credential-test
install -m 755 "$filex" ./filex
mkdir data docs plain
install -d -o nobody -m 700 home drive
random() { od -An -N16 -tx1 /dev/urandom | tr -d ' \n'; }
umask 077
random > password
random > canary
random > admin
echo "it is open" > plain/note.txt

./filex encrypt plain -o docs/Accounts --password-stdin --recovery-key-file recovery -q < password

export FILEX_LISTEN=127.0.0.1:18631 FILEX_DATA_DIR=/var/tmp/filex-credential-test/data
export FILEX_CONFIG=/var/tmp/filex-credential-test/data/config.yaml
./filex migrate up > /dev/null
./filex storage add --name docs --driver local --mount / --config '{"root":"/var/tmp/filex-credential-test/docs"}' > /dev/null
FILEX_ADMIN_EMAIL=admin@example.com FILEX_ADMIN_PASSWORD=$(cat admin) ./filex serve > server.log 2>&1 &
server=$!
up=
for _ in $(seq 120); do
  if curl -fs -o /dev/null http://127.0.0.1:18631/api/capabilities; then up=1; break; fi
  sleep 0.5
done
[ -n "$up" ] || { echo "the server did not start"; tail -20 server.log; exit 1; }
FILEX_CLI_CONFIG=/var/tmp/filex-credential-test/home/cli.yaml ./filex client login --url http://127.0.0.1:18631 --email admin@example.com < admin
listed=
for _ in $(seq 60); do
  if FILEX_CLI_CONFIG=/var/tmp/filex-credential-test/home/cli.yaml ./filex client ls docs://Accounts 2>/dev/null | grep -q note.txt; then listed=1; break; fi
  sleep 0.5
done
[ -n "$listed" ] || { echo "the server does not list the folder"; tail -20 server.log; exit 1; }
chown -R nobody home

unit() { # ExecStart as in docs/CLI.md; the canary is a folder's name there
  cat > /run/systemd/system/filex-credential-test.service <<UNIT
[Service]
User=nobody
Environment=FILEX_CLI_CONFIG=/var/tmp/filex-credential-test/home/cli.yaml HOME=/var/tmp/filex-credential-test/home CANARY=$(cat canary)
LoadCredentialEncrypted=accounts:/var/tmp/filex-credential-test/$1
ExecStartPre=/bin/echo $(cat canary)
ExecStart=/bin/sh -c 'exec /var/tmp/filex-credential-test/filex mount --via fuse --spool-dir /var/tmp/filex-credential-test/home/$(cat canary) --unlock docs://Accounts --password-stdin /var/tmp/filex-credential-test/drive < %d/accounts'
Restart=on-failure
RestartPreventExitStatus=5
UNIT
  systemctl daemon-reload
}
install -d -o nobody -m 700 "home/$(cat canary)"
systemd-creds encrypt --name=accounts password good.cred
random > wrong
systemd-creds encrypt --name=accounts wrong bad.cred

since=$(date '+%Y-%m-%d %H:%M:%S')
unit good.cred
systemctl start filex-credential-test.service
open=
for _ in $(seq 120); do
  if [ "$(runuser -u nobody -- cat drive/docs/Accounts/note.txt 2>/dev/null)" = "it is open" ]; then open=1; break; fi
  sleep 0.5
done
if [ -z "$open" ]; then
  echo "the drive did not come up unlocked"
  journalctl -u filex-credential-test.service --since "$since" --no-pager | tail -30
  exit 1
fi

mkdir seen
systemctl show filex-credential-test.service > seen/show
systemctl cat filex-credential-test.service > seen/unit
systemctl status --no-pager --full filex-credential-test.service > seen/status
journalctl --sync
journalctl -u filex-credential-test.service --since "$since" --no-pager -o export > seen/journal
group=$(systemctl show -P ControlGroup filex-credential-test.service)
[ -n "$group" ]
: > seen/environ
: > seen/cmdline
for pid in $(cat "/sys/fs/cgroup$group/cgroup.procs"); do
  cat "/proc/$pid/environ" >> seen/environ
  cat "/proc/$pid/cmdline" >> seen/cmdline
done

failed=
for at in show unit status journal environ cmdline; do
  if ! grep -aqFf canary "seen/$at"; then echo "FAILED  $at: the canary is not found, so this looks in the wrong place"; failed=1
  elif grep -aqFf password "seen/$at"; then echo "FAILED  $at: the password is there"; failed=1
  else echo "ok      $at"; fi
done

# A wrong password ends it with 5, once.
systemctl stop filex-credential-test.service
unit bad.cred
systemctl start filex-credential-test.service || true
for _ in $(seq 60); do
  [ "$(systemctl show -P ActiveState filex-credential-test.service)" = failed ] && break
  sleep 0.5
done
# Asked one by one: together they come in an order of systemd's own.
state=
for what in ActiveState ExecMainStatus NRestarts; do
  state="$state$(systemctl show -P "$what" filex-credential-test.service) "
done
if [ "$state" = "failed 5 0 " ]; then echo "ok      a wrong password: exit code 5, not tried again"
else echo "FAILED  a wrong password: $state"; failed=1; fi

[ -z "$failed" ]
