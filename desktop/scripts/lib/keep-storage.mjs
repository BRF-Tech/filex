// The storage keep-e2e works in, on a fresh `filex serve`: a local one named
// docs, made by the administrator the server was started with. Its per-item
// access control is left at the default (on): the run's own-folder phase
// signs up an account with a folder of its own, which the server makes only
// on such a storage (lesson #2389: `rbac_enabled: false` turns that phase red).
// One script for every runner of keep-e2e against a server of its own: the
// Linux one (scripts/chain/job/desktop.sh) and the Windows lab's keep.ps1,
// which gets a copy beside it (packaging/windows-lab/assemble.sh).
//
//   SERVER=... EMAIL=... PASSWORD=... STORE=<dir> node keep-storage.mjs
const { SERVER, EMAIL, PASSWORD, STORE } = process.env;
if (!SERVER || !EMAIL || !PASSWORD || !STORE) {
  console.error('SERVER, EMAIL, PASSWORD and STORE are needed');
  process.exit(2);
}
const json = { 'content-type': 'application/json' };
const login = await fetch(`${SERVER}/api/auth/login`, { method: 'POST', headers: json, body: JSON.stringify({ email: EMAIL, password: PASSWORD }) });
if (!login.ok) {
  console.error(`login: ${login.status}`);
  process.exit(1);
}
const cookie = (login.headers.getSetCookie?.() ?? []).map((c) => c.split(';')[0]).join('; ');
const res = await fetch(`${SERVER}/api/admin/storages`, {
  method: 'POST',
  headers: { ...json, cookie },
  body: JSON.stringify({ name: 'docs', driver: 'local', mount_path: STORE, enabled: true, sync_mode: 'poll', config: { path: STORE } }),
});
const body = await res.json().catch(() => ({}));
if (!res.ok) {
  console.error(`storage: ${res.status} ${JSON.stringify(body).slice(0, 200)}`);
  process.exit(1);
}
const st = body.storage ?? body;
console.log(`storage ${st.id} ${st.name}, enabled ${st.enabled}`);
if (st.enabled === false && st.id) {
  const p = await fetch(`${SERVER}/api/admin/storages/${st.id}`, { method: 'PATCH', headers: { ...json, cookie }, body: JSON.stringify({ enabled: true }) });
  console.log(`enabled: ${p.status}`);
  if (!p.ok) process.exit(1);
}
