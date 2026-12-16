#!/usr/bin/env bash
# The YAML gate of `pnpm release`, honest in both directions.
#
#   bash scripts/release/gates/yaml-helm.sh [repo]
#
#   1. every tracked YAML file parses — EXCEPT the Helm chart's templates,
#      which are Go templates (`{{- if … }}`) and are not YAML until Helm
#      renders them. Parsing them raw failed 9 of 27 files on the v0.43.0
#      release run: a red gate with a clean tree (lesson #430).
#   2. the chart itself is checked the way it is USED: `helm lint`, then
#      `helm template` twice — with the defaults, and with EVERY optional part
#      switched on — and each render must parse and produce documents.
#
# ⚠ The "every part on" switches are READ from values.yaml, never typed here.
# The first hand-typed version said `postgres.enabled`; the key is
# `postgresql.enabled`, so PostgreSQL was never rendered and the gate said
# nothing about it (lesson #432).
#
# ⚠ A missing helm or python is a FAILURE, not a skipped step: a gate that
# announces its own absence and passes is not a gate (lesson #75).
set -uo pipefail
REPO="${1:-.}"
CHART=deploy/helm/filex
cd "$REPO" || exit 2
command -v helm >/dev/null 2>&1 || { echo "helm is not installed: the chart cannot be checked, and unchecked is not green"; exit 1; }
PY=python3
command -v "$PY" >/dev/null 2>&1 || PY=python
"$PY" -c "import yaml" 2>/dev/null || { echo "$PY has no PyYAML (pip install pyyaml)"; exit 1; }
OUT="$(mktemp -d)"
fail=0

echo "== 1. tracked YAML (Helm templates excluded)"
git ls-files '*.yml' '*.yaml' | grep -v "^$CHART/templates/" | "$PY" -c "
import sys, yaml
n = bad = 0
for p in sys.stdin.read().split():
    n += 1
    try:
        list(yaml.safe_load_all(open(p, encoding='utf-8')))
    except Exception as e:
        bad += 1
        print('  YAML FAIL', p, str(e).splitlines()[0])
print(f'  {n} files, {bad} failed')
sys.exit(1 if bad or n == 0 else 0)
" || fail=1

echo "== 2. helm lint"
if helm lint "$CHART" > "$OUT/lint.txt" 2>&1; then
  tail -1 "$OUT/lint.txt" | sed 's/^/  /'
else
  cat "$OUT/lint.txt"; fail=1
fi

SWITCHES="$("$PY" -c "
import yaml
v = yaml.safe_load(open('$CHART/values.yaml', encoding='utf-8'))
out = []
def walk(o, p=''):
    if isinstance(o, dict):
        for k, x in o.items():
            q = f'{p}.{k}' if p else k
            if k == 'enabled' and isinstance(x, bool):
                out.append(q)
            walk(x, q)
walk(v)
print(' '.join(f'--set {q}=true' for q in out))
")"
echo "   every part on: $SWITCHES"
[ -n "$SWITCHES" ] || { echo "  values.yaml has no enabled switches to turn on"; fail=1; }

render() {
  local name="$1"; shift
  if ! helm template t "$CHART" "$@" > "$OUT/$name.yaml" 2> "$OUT/$name.err"; then
    echo "  [$name] helm template FAILED"; cat "$OUT/$name.err"; fail=1; return
  fi
  "$PY" - "$OUT/$name.yaml" "$name" <<'PY' || fail=1
import sys, yaml
path, name = sys.argv[1], sys.argv[2]
docs = [d for d in yaml.safe_load_all(open(path, encoding='utf-8')) if d]
kinds = sorted({d.get('kind', '?') for d in docs})
print(f'  [{name}] {len(docs)} documents: {", ".join(kinds)}')
sys.exit(0 if docs else 1)
PY
}
echo "== 3. helm template"
render defaults
# shellcheck disable=SC2086
render all-on $SWITCHES
# grep -c prints 0 AND exits 1 on no match, so `|| echo 0` made it "0<newline>0"
# and the -le below died with "integer expected" (the v0.48.0 run).
DEFAULTS_N="$(grep -c '^kind:' "$OUT/defaults.yaml" 2>/dev/null || true)"
ALL_N="$(grep -c '^kind:' "$OUT/all-on.yaml" 2>/dev/null || true)"
DEFAULTS_N="${DEFAULTS_N:-0}"
ALL_N="${ALL_N:-0}"
if [ "$ALL_N" -le "$DEFAULTS_N" ]; then
  echo "  every part on rendered $ALL_N documents, the defaults $DEFAULTS_N — the switches changed nothing"
  fail=1
fi

# 0.50: the bundled MinIO became versitygw. Its data must never be deleted by
# an upgrade: the new PVC carries resource-policy keep, and a values file that
# still turns MinIO on stops the render (an upgrade that merely dropped the
# old PVC from the manifest would make Helm delete it).
echo "== 4. the bundled S3 server keeps its data; the retired MinIO is refused"
if helm template t "$CHART" --set versitygw.enabled=true --set storage.type=s3 > "$OUT/s3.yaml" 2> "$OUT/s3.err"; then
  "$PY" - "$OUT/s3.yaml" <<'PY' || fail=1
import sys, yaml
docs = [d for d in yaml.safe_load_all(open(sys.argv[1], encoding='utf-8')) if d]
pvc = [d for d in docs if d.get('kind') == 'PersistentVolumeClaim' and d['metadata']['name'].endswith('-versitygw-data')]
keep = [d for d in pvc if (d['metadata'].get('annotations') or {}).get('helm.sh/resource-policy') == 'keep']
env = {}
for d in docs:
    if d.get('kind') == 'Secret':
        env.update(d.get('stringData') or {})
problems = []
if not pvc:
    problems.append('no versitygw PVC rendered')
elif not keep:
    problems.append('the versitygw PVC has no helm.sh/resource-policy: keep')
if not str(env.get('FILEX_DEFAULT_STORAGE_S3_ENDPOINT', '')).endswith('-versitygw:7070'):
    problems.append(f"the seeded endpoint is {env.get('FILEX_DEFAULT_STORAGE_S3_ENDPOINT')!r}, not the bundled server")
if env.get('FILEX_DEFAULT_STORAGE_S3_REGION') != 'us-east-1':
    problems.append(f"the seeded region is {env.get('FILEX_DEFAULT_STORAGE_S3_REGION')!r}; the gateway signs us-east-1 only")
for p in problems:
    print('  ' + p)
print('  versitygw: PVC kept, storage seeded at the bundled server' if not problems else '  versitygw: RED')
sys.exit(1 if problems else 0)
PY
else
  echo "  helm template with versitygw.enabled FAILED"; cat "$OUT/s3.err"; fail=1
fi
if helm template t "$CHART" --set minio.enabled=true > /dev/null 2> "$OUT/minio.err"; then
  echo "  minio.enabled=true still renders: an upgrade would drop the old MinIO PVC without a word"; fail=1
elif grep -q 'helm.sh/resource-policy=keep' "$OUT/minio.err" && grep -q 'versitygw.enabled=true' "$OUT/minio.err"; then
  echo "  minio.enabled=true is refused, with the steps that keep its data"
else
  echo "  minio.enabled=true failed, but not with the steps that keep its data:"; cat "$OUT/minio.err"; fail=1
fi
rm -f "$OUT/s3.yaml" "$OUT/s3.err" "$OUT/minio.err"

# 0.66 (task #420): the bundled PostgreSQL's password went into filex's DSN
# raw, so a '/', '?', '#' or '%' in it (openssl rand -base64 gives '/' and
# '+') left filex unable to parse the DSN while PostgreSQL took the password.
# The chart percent-encodes it now; render one password that holds every such
# character and read the DSN back the way a URL parser does. The values go in
# on stdin as JSON: --set would read the ',' and the backslash itself.
# web/tests/deploy/helmPostgresDsn.test.ts reads it the way pgx does.
echo "== 5. the bundled PostgreSQL's password reaches filex's DSN whole"
"$PY" - "$CHART" <<'PY' || fail=1
import json, subprocess, sys, yaml
from urllib.parse import unquote, urlsplit
chart = sys.argv[1]
pw = 'a/b?c#d%e@f:g h' + chr(39) + 'i' + chr(92) + 'j"k+l' + chr(0x15F)
r = subprocess.run(
    ['helm', 'template', 't', chart, '-f', '-', '--show-only', 'templates/secret.yaml', '--show-only', 'templates/postgres.yaml'],
    input=json.dumps({'postgresql': {'enabled': True, 'password': pw}}), capture_output=True, text=True, encoding='utf-8',
)
if r.returncode != 0:
    print('  helm template with such a password FAILED')
    print(r.stderr)
    sys.exit(1)
env = {}
for d in yaml.safe_load_all(r.stdout):
    if d and d.get('kind') == 'Secret':
        env.update(d.get('stringData') or {})
dsn = str(env.get('FILEX_DB_DSN', ''))
problems = []
try:
    u = urlsplit(dsn)
    got = (u.username, unquote(u.password or ''), u.hostname, u.port, u.path)
except ValueError as e:
    got = None
    problems.append(f'the DSN does not parse: {e}')
if got is not None and got != ('filex', pw, 't-filex-postgres', 5432, '/filex'):
    problems.append('the DSN does not carry the password whole (user, password, host, port, path differ)')
if env.get('POSTGRES_PASSWORD') != pw:
    problems.append("PostgreSQL's own Secret does not carry the password whole")
for p in problems:
    print('  ' + p)
print('  postgresql.password: escaped into the DSN, the same in both Secrets' if not problems else '  postgresql.password: RED')
sys.exit(1 if problems else 0)
PY

# 0.66 (GitHub #160, task #427): config.go reads 41 FILEX_OIDC_*,
# FILEX_LDAP_* and FILEX_HEADER_* variables and the chart passed 22; a value
# written for the others never reached the pod. Every key of values.yaml's
# auth.oidc, auth.ldap and auth.headerProxy is READ from values.yaml (never
# typed here, lesson #432) and rendered given: the variables written must be
# exactly the ones config.go reads, one per key; a switch (null in
# values.yaml) given false must be written "false"; with nothing but what
# turns each block on, no switch is written and no value is null (a Secret's
# stringData refuses one). web/tests/deploy/helmAuthEnvParity.test.ts holds
# the same against its table and skips these renders without helm, which the
# chain's web gate has none of (lesson #2159): this is where they always run.
# A variable the chart leaves out on purpose goes into that test's EXEMPT and
# here, with its reason.
echo "== 6. every sign-in setting reaches the pod; a switch's false is written, one not given is not"
"$PY" - "$CHART" <<'PY' || fail=1
import json, re, subprocess, sys, yaml
chart = sys.argv[1]
EXEMPT = set()
values = yaml.safe_load(open(f'{chart}/values.yaml', encoding='utf-8'))
blocks = {b: values['auth'][b] for b in ('oidc', 'ldap', 'headerProxy')}
with open('backend/internal/config/config.go', encoding='utf-8') as f:
    reads = set(re.findall(r'"(FILEX_(?:LDAP|OIDC|HEADER)_[A-Z0-9_]+)"', f.read())) - EXEMPT
auth_var = re.compile(r'^FILEX_(?:LDAP|OIDC|HEADER)_')
problems = []

def render(name, auth):
    r = subprocess.run(
        ['helm', 'template', 't', chart, '-f', '-', '--show-only', 'templates/secret.yaml'],
        input=json.dumps({'auth': dict(auth, drivers='local,oidc,ldap,proxy_header')}),
        capture_output=True, text=True, encoding='utf-8',
    )
    if r.returncode != 0:
        problems.append(f'[{name}] helm template FAILED: {r.stderr.strip()}')
        return {}
    env = {}
    for d in yaml.safe_load_all(r.stdout):
        if d and d.get('kind') == 'Secret':
            env.update(d.get('stringData') or {})
    for k, v in env.items():
        if not isinstance(v, str):
            problems.append(f'[{name}] {k} is {v!r}, not a string')
    return env

def given(switch):
    return {b: {k: (switch if v is None else f'{b}-{k}-placeholder') for k, v in keys.items()} for b, keys in blocks.items()}

keys_n = sum(len(keys) for keys in blocks.values())
switches = sum(1 for keys in blocks.values() for v in keys.values() if v is None)
on = render('every value given, switches true', given(True))
names = {k for k in on if auth_var.match(k)}
if names != reads:
    problems.append(f'not written: {sorted(reads - names)}; written but not read by config.go: {sorted(names - reads)}')
if len(names) != keys_n:
    problems.append(f'{keys_n} keys in auth.oidc/ldap/headerProxy write {len(names)} variables: one per key')
off = render('every value given, switches false', given(False))
flipped = sorted(k for k in names if on.get(k) == 'true' and off.get(k) == 'false')
if len(flipped) != switches:
    problems.append(f'{switches} switches (null in values.yaml), but {len(flipped)} variables go from "true" to "false" with them: {flipped}')
bare = render('only what turns each block on', {
    'oidc': {'issuer': 'https://id.example.test/realms/main'},
    'ldap': {'url': 'ldaps://ldap.example.test', 'baseDN': 'dc=example,dc=test'},
    'headerProxy': {'trustedIPs': '10.0.0.0/8'},
})
written = sorted(k for k in flipped if k in bare)
if written:
    problems.append(f'switches not given are written anyway: {written}')
# An unquoted `groupAttr: off` is the bool false to Helm (YAML 1.1): dropped,
# filex would read memberOf, the opposite of what was written.
for attr in ('off', False):
    got = render(f'groupAttr {attr!r}', {'ldap': {'url': 'ldaps://ldap.example.test', 'baseDN': 'dc=example,dc=test', 'groupAttr': attr}}).get('FILEX_LDAP_GROUP_ATTR')
    if got != 'off':
        problems.append(f'groupAttr {attr!r} is written {got!r}, not "off"')
for p in problems:
    print('  ' + p)
print(f'  auth: {len(names)} variables, the ones config.go reads; {switches} switches written "false" when false and left out when not given' if not problems else '  auth: RED')
sys.exit(1 if problems else 0)
PY

# 0.66 (task #427): auth.ldap.protocolLogin and startTLS were written with an
# `if`, so an unquoted `protocolLogin: false` was dropped and directory
# passwords stayed open on WebDAV, SFTP and FTPS. And a variable the chart
# writes that extraEnv also sets was written twice (only gpu.renderDevice was
# guarded). Every bool value of values.yaml - default true, false or null,
# except an `enabled` toggle that switches a part of the chart on - is READ
# from values.yaml and rendered true, then false: each must reach one
# variable, written "false" when false. Then every variable the chart writes
# is set again in extraEnv: each must be named once, with extraEnv's value.
# web/tests/deploy/helmEnvOnce.test.ts holds the same.
echo "== 7. every bool value written as given; each variable named once, extraEnv winning"
"$PY" - "$CHART" <<'PY' || fail=1
import json, subprocess, sys, yaml
chart = sys.argv[1]
values = yaml.safe_load(open(f'{chart}/values.yaml', encoding='utf-8'))
problems = []
switches = []

def walk(o, p=''):
    for k, v in o.items():
        q = f'{p}.{k}' if p else k
        if isinstance(v, dict):
            walk(v, q)
        elif v is None or (isinstance(v, bool) and k != 'enabled'):
            switches.append(q)

walk(values)

def setp(d, path, v):
    keys = path.split('.')
    for k in keys[:-1]:
        d = d.setdefault(k, {})
    d[keys[-1]] = v

def base():
    return {
        'auth': {
            'drivers': 'local,oidc,ldap,proxy_header',
            'oidc': {'issuer': 'https://id.example.test/realms/main'},
            'ldap': {'url': 'ldaps://ldap.example.test', 'baseDN': 'dc=example,dc=test'},
            'headerProxy': {'trustedIPs': '10.0.0.0/8'},
        },
        'storage': {'type': 's3', 's3': {'endpoint': 'https://s3.example.test'}},
        'gpu': {'enabled': True, 'renderDevice': '/dev/dri/renderD129'},
    }

def render(name, v):
    r = subprocess.run(
        ['helm', 'template', 't', chart, '-f', '-', '--show-only', 'templates/secret.yaml'],
        input=json.dumps(v), capture_output=True, text=True, encoding='utf-8',
    )
    if r.returncode != 0:
        problems.append(f'[{name}] helm template FAILED: {r.stderr.strip()}')
        return [], {}
    out = r.stdout.split('\n')
    lines = [l for l in out[out.index('stringData:') + 1:] if l.startswith('  ') and not l.startswith('   ')]
    env = {}
    for l in lines:
        key, _, raw = l.strip().partition(': ')
        try:
            env[key] = json.loads(raw)
        except ValueError:
            problems.append(f'[{name}] {key} is not a quoted string: {raw!r}')
    return lines, env

on, off = base(), base()
for p in switches:
    setp(on, p, True)
    setp(off, p, False)
_, t = render('every bool true', on)
_, f = render('every bool false', off)
flipped = sorted(k for k, v in t.items() if v == 'true' and f.get(k) != 'true')
for k in flipped:
    if f.get(k) != 'false':
        problems.append(f'{k} is "true" when true and {f.get(k)!r} when false, not "false"')
if len(flipped) != len(switches):
    problems.append(f'{len(switches)} bool values ({", ".join(switches)}) but {len(flipped)} variables follow them: {flipped}')

lines, env = render('without extraEnv', base())
names = [l.strip().partition(':')[0] for l in lines]
twice = sorted({n for n in names if names.count(n) > 1})
if twice:
    problems.append(f'named twice without extraEnv: {twice}')
again = dict(base(), extraEnv={k: f'extra-{k}' for k in env})
lines, both = render('every variable in extraEnv too', again)
names = [l.strip().partition(':')[0] for l in lines]
twice = sorted({n for n in names if names.count(n) > 1})
if twice:
    problems.append(f'named twice when extraEnv sets them too: {twice}')
lost = sorted(k for k in env if both.get(k) != f'extra-{k}')
if lost:
    problems.append(f'extraEnv does not win for: {lost}')
for p in problems:
    print('  ' + p)
print(f'  {len(switches)} bool values written "false" when false; {len(env)} variables named once, extraEnv winning' if not problems else '  bools and extraEnv: RED')
sys.exit(1 if problems else 0)
PY

# 0.69 (GitHub #178/#179, #181): the filex Deployment is Recreate unless
# updateStrategy asks for RollingUpdate where two pods can run side by side,
# and a combination where they cannot (SQLite, a ReadWriteOnce /data) stops the
# render. clamav.enabled runs clamd and seeds daemon mode at its Service.
# web/tests/deploy/helmUpdateStrategy.test.ts holds the same, in more cases.
echo "== 8. Recreate by default; RollingUpdate only where two pods can run; the bundled ClamAV"
"$PY" - "$CHART" <<'PY' || fail=1
import json, subprocess, sys, yaml
chart = sys.argv[1]
problems = []

def render(name, v):
    r = subprocess.run(['helm', 'template', 't', chart, '-f', '-'], input=json.dumps(v),
                       capture_output=True, text=True, encoding='utf-8')
    if r.returncode != 0:
        return None, r.stderr
    return [d for d in yaml.safe_load_all(r.stdout) if d], ''

def strategy(docs):
    for d in docs:
        if d.get('kind') == 'Deployment' and d['metadata']['name'] == 't-filex':
            return d['spec'].get('strategy')
    return None

ok = {'updateStrategy': {'type': 'RollingUpdate'}, 'postgresql': {'enabled': True},
      'persistence': {'enabled': False}, 'storage': {'type': 's3'}}
docs, err = render('defaults', {})
if docs is None or strategy(docs) != {'type': 'Recreate'}:
    problems.append(f'defaults: strategy is {strategy(docs) if docs else err.strip()}, not Recreate')
docs, err = render('rolling', ok)
want = {'type': 'RollingUpdate', 'rollingUpdate': {'maxUnavailable': 0, 'maxSurge': 1}}
if docs is None or strategy(docs) != want:
    problems.append(f'PostgreSQL + own /data: strategy is {strategy(docs) if docs else err.strip()}, not {want}')
for name, v, needle in [
    ('sqlite', dict(ok, postgresql={'enabled': False}), 'needs PostgreSQL or MySQL'),
    ('rwo', dict(ok, persistence={'enabled': True, 'accessMode': 'ReadWriteOnce'}), 'ReadWriteMany'),
    ('rwx-search', dict(ok, persistence={'enabled': True, 'accessMode': 'ReadWriteMany'}), 'search index off'),
]:
    docs, err = render(name, v)
    if docs is not None:
        problems.append(f'{name}: RollingUpdate rendered, and must be refused')
    elif needle not in err:
        problems.append(f'{name}: refused without saying why ({err.strip()[:160]})')
docs, err = render('clamav', {'clamav': {'enabled': True}})
if docs is None:
    problems.append(f'clamav.enabled: helm template FAILED: {err.strip()}')
else:
    names = {(d['kind'], d['metadata']['name']) for d in docs}
    for k in [('Service', 't-filex-clamav'), ('Deployment', 't-filex-clamav')]:
        if k not in names:
            problems.append(f'clamav.enabled: no {k[0]} {k[1]}')
    env = {}
    for d in docs:
        if d.get('kind') == 'Secret' and d['metadata']['name'] == 't-filex-env':
            env = d.get('stringData') or {}
    if env.get('FILEX_CLAMAV_MODE') != 'daemon' or env.get('FILEX_CLAMAV_ADDR') != 't-filex-clamav:3310':
        problems.append('clamav.enabled: filex is not seeded with daemon mode at t-filex-clamav:3310')
for p in problems:
    print('  ' + p)
print('  update strategy: Recreate by default, RollingUpdate taken and refused where it should be; the bundled ClamAV wired' if not problems else '  update strategy / ClamAV: RED')
sys.exit(1 if problems else 0)
PY

rm -f "$OUT/lint.txt" "$OUT/defaults.yaml" "$OUT/defaults.err" "$OUT/all-on.yaml" "$OUT/all-on.err"
rmdir "$OUT" 2>/dev/null
if [ "$fail" = 0 ]; then echo "YAML GATE GREEN"; exit 0; else echo "YAML GATE RED"; exit 1; fi
