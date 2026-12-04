// How much of the machine `pnpm release` and what it starts may take.
//
// The release workspace shares its host with other work. On 2026-12-02
// 0.63.0's pretag ran there with nothing to hold it back: `go vet` and the
// builds took all 20 cores for four minutes, the load went past 80, and the
// other sessions' ssh and memory watchers on that host dropped (lesson #2074).
// The release train's settings (~/.config/filex-train.env, or the process
// environment) can now say how much it may take:
//
//   FILEX_RELEASE_CPUS=4    GOMAXPROCS=4, GOFLAGS gains -p=2 (half, at least
//                           1) and UV_THREADPOOL_SIZE=4, for every command
//                           the release starts; a variable already set in the
//                           environment is kept as it is.
//   FILEX_RELEASE_NICE=10   the release's own niceness, which every command it
//                           starts inherits (0-19: lower priority only).
//
// Unset, nothing changes: a maintainer's machine runs as it always did.

/** The variables and niceness the settings ask for; throws on a value that is no whole number in range. */
export function cpuLimits(settings = {}, env = process.env) {
  const vars = {};
  const cpus = whole(settings.FILEX_RELEASE_CPUS, 'FILEX_RELEASE_CPUS', 1, 1024);
  if (cpus) {
    if (!env.GOMAXPROCS) vars.GOMAXPROCS = String(cpus);
    const flags = String(env.GOFLAGS ?? '').trim();
    if (!/(^|\s)-p[=\s]/.test(flags)) vars.GOFLAGS = [flags, `-p=${Math.max(1, Math.floor(cpus / 2))}`].filter(Boolean).join(' ');
    if (!env.UV_THREADPOOL_SIZE) vars.UV_THREADPOOL_SIZE = String(cpus);
  }
  const nice = whole(settings.FILEX_RELEASE_NICE, 'FILEX_RELEASE_NICE', 0, 19);
  return { vars, nice };
}

/** A line for the release's header: what it holds itself to, or '' when nothing. */
export function cpuLimitsWords({ vars, nice }, env = process.env) {
  const parts = [];
  const limited = Object.keys(vars).length > 0;
  for (const k of ['GOMAXPROCS', 'GOFLAGS', 'UV_THREADPOOL_SIZE']) {
    if (vars[k]) parts.push(`${k}=${vars[k]}`);
    else if (limited && env[k]) parts.push(`${k}=${env[k]} (kept)`);
  }
  if (nice) parts.push(`nice ${nice}`);
  return parts.join(', ');
}

function whole(value, name, min, max) {
  const v = String(value ?? '').trim();
  if (!v) return 0;
  if (!/^\d+$/.test(v) || Number(v) < min || Number(v) > max) throw new Error(`${name}=${v}: a whole number from ${min} to ${max}`);
  return Number(v);
}
