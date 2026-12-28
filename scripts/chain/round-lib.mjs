// What a test round decides: which steps still have to run, which arm runs
// them, and what the list may be called at the end. Pure, no process and no
// file: scripts/chain/round.mjs does the running, and
// web/tests/deploy/chainRound.test.ts holds these.
//
// The model:
//   - The steps are the jobs of the chain's plan at the commit under test
//     (run.mjs --plan-json), in the plan's order. There is no second list.
//   - A CYCLE is one pass over the list, from its first round to the green one.
//     The ledger keeps every step's result with the commit it ran on; only the
//     running cycle's results count, so last week's green is not this one's.
//   - After a red: fix it, commit, and `--resume` runs what has no green yet
//     in the cycle, on whatever commit. What passed is not run again.
//   - Once every step has a green, `--final` runs on the last commit every
//     step whose green is on an earlier one: with one arm that is the list
//     from its start to the step it was last stuck on, once.
//   - The list is GREEN only when every step is green on the one commit. A step
//     that was skipped, stopped or never started is named, and keeps it from
//     being green.

export const MODES = ['all', 'resume', 'final', 'only'];

/** Exit codes of a round (run.mjs's own: 2 a setup error, 130 stopped; run.sh's: 3 no lock). */
export const EXIT = { green: 0, red: 1, incomplete: 4 };

/** The kinds that only prepare what other steps run on: every arm that needs one runs its own. */
export const PREPARE_KINDS = ['build', 'race-build'];

/** Outcomes that say something about the step; `skipped` and `stopped` say it did not run. */
const SETTLED = ['passed', 'failed'];

/** The ledger's lines (JSON, one an entry). One a crash cut short is dropped when it is the last, refused elsewhere. */
export function parseLedger(text) {
  const rows = text.split('\n').filter((l) => l.trim());
  return rows.flatMap((l, i) => {
    try {
      return [JSON.parse(l)];
    } catch {
      if (i === rows.length - 1) return [];
      throw new Error(`the ledger's line ${i + 1} is not JSON`);
    }
  });
}

/** The running cycle: its rounds and its results, or null when the ledger has none. */
export function currentCycle(entries) {
  let at = -1;
  entries.forEach((e, i) => {
    if (e.type === 'round' && e.mode === 'all') at = i;
  });
  if (at < 0) return null;
  const mine = entries.slice(at);
  return { id: mine[0].id, rounds: mine.filter((e) => e.type === 'round'), results: mine.filter((e) => e.type === 'step') };
}

/**
 * Where each step stands in the cycle: its last settled result (a skipped or
 * stopped attempt does not take an earlier green away, and does not give one),
 * and what its last attempt was. Several arms may run one preparing step in a
 * round: it is red when it was red in any of them.
 *
 * state: green (on `sha`), older (green on an earlier commit), changed (its
 * green was for other tests: `def` differs), red, never.
 */
export function standings({ steps, cycle, sha }) {
  const out = new Map();
  for (const s of steps) {
    const mine = (cycle?.results ?? []).filter((r) => r.step === s.name);
    const attempt = mine.at(-1) ?? null;
    const settled = mine.filter((r) => SETTLED.includes(r.status));
    let last = settled.at(-1) ?? null;
    if (last) last = settled.find((r) => r.round === last.round && r.status === 'failed') ?? last;
    let state = 'never';
    if (last?.status === 'failed') state = 'red';
    else if (last && last.def !== s.def) state = 'changed';
    else if (last) state = last.sha === sha ? 'green' : 'older';
    out.set(s.name, { state, last, attempt });
  }
  return out;
}

/** `--only`: a regular expression the whole step name has to match; commas separate several. */
export function matcher(pattern) {
  const parts = pattern.split(',').map((p) => p.trim()).filter(Boolean);
  if (parts.length === 0) throw new Error('--only names no step');
  const res = parts.map((p) => {
    try {
      return new RegExp(`^(?:${p})$`);
    } catch (e) {
      throw new Error(`--only ${p}: ${e.message}`);
    }
  });
  return (name) => res.some((r) => r.test(name));
}

/**
 * The steps a round runs, by name (the steps they need come on top, in every
 * arm: assignArms).
 *
 *   all     every step; a new cycle
 *   resume  what has no green in the cycle
 *   final   what is not green on this commit; refused while a step has no
 *           green at all, because the final pass comes after the list is through
 *   only    what the pattern matches, green or not
 *
 * With a pattern, resume and final take only the steps it matches too.
 */
export function selectSteps({ mode, steps, standing, only = '' }) {
  if (!MODES.includes(mode)) throw new Error(`mode ${mode}: one of ${MODES.join(', ')}`);
  let pool = steps;
  if (only) {
    const m = matcher(only);
    pool = steps.filter((s) => m(s.name));
    if (pool.length === 0) throw new Error(`--only ${only} matches no step of the plan`);
  }
  const state = (s) => standing.get(s.name).state;
  const open = steps.filter((s) => ['red', 'never', 'changed'].includes(state(s)));
  if (mode === 'resume') return pool.filter((s) => open.includes(s)).map((s) => s.name);
  if (mode === 'final') {
    if (open.length) throw new Error(`--final comes after every step has passed once; still open: ${open.map((s) => s.name).join(', ')} (run --resume)`);
    return pool.filter((s) => state(s) !== 'green').map((s) => s.name);
  }
  return pool.map((s) => s.name);
}

/**
 * The chosen steps shared out over `count` arms: the longest first, each to
 * the arm that would then be done first, counting the build (and a -race
 * binary) an arm does not have yet. The browser lines of an arm run one at a
 * time beside its other steps, so the two are balanced apart. An arm that
 * gets nothing is left out. A preparing step is an arm's own when another
 * step of that arm needs it; one chosen on its own goes to the first arm.
 */
export function assignArms({ steps, chosen, count }) {
  const byName = new Map(steps.map((s) => [s.name, s]));
  const order = new Map(steps.map((s, i) => [s.name, i]));
  const arms = Array.from({ length: Math.max(1, count) }, () => ({ steps: new Set(), has: new Set(), pool: 0, track: 0 }));
  const missing = (arm, s) => {
    const out = [];
    const walk = (n) => {
      if (arm.has.has(n) || out.includes(n)) return;
      out.push(n);
      byName.get(n).needs.forEach(walk);
    };
    s.needs.forEach(walk);
    return out;
  };
  const work = chosen.map((n) => byName.get(n)).filter((s) => !PREPARE_KINDS.includes(s.kind));
  for (const s of [...work].sort((a, b) => b.expect - a.expect || order.get(a.name) - order.get(b.name))) {
    let best = null;
    for (const arm of arms) {
      const extra = missing(arm, s);
      const cost = arm[s.lane] + s.expect + extra.reduce((m, n) => m + byName.get(n).expect, 0);
      if (!best || cost < best.cost) best = { arm, extra, cost };
    }
    best.arm[s.lane] = best.cost;
    best.arm.steps.add(s.name);
    for (const n of [s.name, ...best.extra]) best.arm.has.add(n);
  }
  for (const n of chosen) {
    if (!PREPARE_KINDS.includes(byName.get(n).kind) || arms.some((a) => a.has.has(n))) continue;
    for (const m of [n, ...missing(arms[0], byName.get(n))]) arms[0].has.add(m);
    arms[0].steps.add(n);
  }
  return arms
    .filter((a) => a.has.size)
    .map((a, i) => ({ arm: i + 1, steps: [...a.has].sort((x, y) => order.get(x) - order.get(y)) }));
}

/**
 * What each arm may use: an equal share of the processors (a range of its
 * own) and of the memory. Every arm builds, all at the same time, so an arm
 * below the build's weight is refused rather than left to swap.
 */
export function armShares({ count, cpus, memGb, buildGb }) {
  if (cpus < count) throw new Error(`${count} arms on ${cpus} processors: at most one arm a processor`);
  const mem = Math.floor((memGb / count) * 4) / 4;
  if (count > 1 && mem < buildGb) {
    throw new Error(`${count} arms on ${memGb} GiB leave ${mem} GiB each, and each arm's build holds ${buildGb}: at most ${Math.max(1, Math.floor(memGb / buildGb))}`);
  }
  return Array.from({ length: count }, (_, i) => {
    const from = Math.floor((i * cpus) / count);
    const to = Math.floor(((i + 1) * cpus) / count) - 1;
    return { cpuset: from === to ? `${from}` : `${from}-${to}`, cpus: to - from + 1, memGb: mem };
  });
}

/** How many arms without --arms: one per 4 processors and 10 GiB, at most 4. */
export function defaultArms({ cpus, memGb }) {
  return Math.max(1, Math.min(4, Math.floor(cpus / 4), Math.floor(memGb / 10)));
}

/**
 * An arm's result.json as ledger entries. A step still running or pending
 * gives none. One the stop of the run ended is `stopped`, not red: its exit
 * code says nothing about the code under test. A result for another commit, or
 * for a tree with changes, gives nothing but an error.
 */
export function resultEntries({ result, round, arm, sha, defs }) {
  if (result.sha !== sha || result.dirty_files > 0) {
    throw new Error(`arm ${arm} ran on ${String(result.sha).slice(0, 9)}${result.dirty_files ? ` with ${result.dirty_files} changed file(s)` : ''}, not on ${sha.slice(0, 9)}: its results do not count`);
  }
  return result.jobs
    .filter((j) => ['passed', 'failed', 'skipped'].includes(j.status))
    .map((j) => ({
      type: 'step',
      time: j.end ?? result.finished ?? null,
      round,
      arm,
      step: j.name,
      sha,
      def: defs[j.name] ?? null,
      status: j.status === 'failed' && j.summary === 'stopped' ? 'stopped' : j.status,
      exit: j.exit ?? null,
      secs: j.secs ?? null,
      summary: j.summary ?? '',
      ...(j.warnings?.length ? { warnings: j.warnings } : {}),
      ...(j.log ? { log: j.log } : {}),
    }));
}

const short = (sha) => (sha ? sha.slice(0, 9) : '-');

/**
 * The end of a round: a row per step of the plan, what is missing, and the
 * verdict. `gaps` are reasons outside the steps that keep the list from being
 * green (a setting that lets specs skip themselves).
 */
export function report({ steps, cycle, sha, gaps = [] }) {
  const standing = standings({ steps, cycle, sha });
  const round = cycle?.rounds.at(-1) ?? null;
  const asked = new Set((round?.arms ?? []).flatMap((a) => a.steps));
  const rows = steps.map((s) => {
    const { state, last, attempt } = standing.get(s.name);
    const inRound = attempt && attempt.round === round?.id ? attempt : null;
    let now = '';
    if (asked.has(s.name)) now = inRound ? inRound.status : 'did not run';
    return { step: s.name, state, sha: last?.sha ?? null, secs: last?.secs ?? null, now, summary: inRound?.summary ?? '', warnings: last?.warnings ?? [], log: last?.log ?? null };
  });
  const by = (st) => rows.filter((r) => r.state === st);
  const notRun = rows.filter((r) => ['did not run', 'skipped', 'stopped'].includes(r.now));
  const red = by('red');
  const open = [...by('never'), ...by('changed')];
  const older = by('older');
  let verdict = 'green';
  if (red.length) verdict = 'red';
  else if (open.length || older.length || notRun.length || gaps.length || rows.length === 0) verdict = 'incomplete';
  let next = '';
  if (red.length) next = 'fix the red, commit, then --resume on the new commit: what passed is not run again';
  else if (open.length) next = '--resume: these steps have not passed yet';
  else if (older.length) next = '--final: these steps passed on another commit and run once more on this one';
  return { sha, round: round?.id ?? null, cycle: cycle?.id ?? null, verdict, rows, red, open, older, notRun, gaps, next };
}

const STATE_WORDS = { green: 'green', older: 'green, other commit', changed: 'its tests changed', red: 'RED', never: 'NEVER PASSED' };

/** `report` as a person reads it. */
export function reportText(r, { profile }) {
  const w = Math.max(4, ...r.rows.map((x) => x.step.length));
  const out = [`test round ${r.round ?? '-'} · profile ${profile} · commit ${short(r.sha)}`, ''];
  out.push(`${'step'.padEnd(w)}  ${'standing'.padEnd(21)}  ${'commit'.padEnd(9)}  ${'secs'.padStart(5)}  this round`);
  for (const x of r.rows) {
    const now = x.now === 'failed' ? 'RED' : x.now === 'skipped' || x.now === 'stopped' ? x.now.toUpperCase() : x.now === 'did not run' ? 'DID NOT RUN' : x.now || '-';
    out.push(`${x.step.padEnd(w)}  ${STATE_WORDS[x.state].padEnd(21)}  ${short(x.sha).padEnd(9)}  ${String(x.secs ?? '-').padStart(5)}  ${now}${x.summary && x.now ? `  ${x.summary}` : ''}`);
  }
  const list = (words, rows) => {
    if (rows.length) out.push(`${words}: ${rows.map((x) => x.step).join(', ')}`);
  };
  out.push('');
  list('RED', r.red);
  for (const x of r.red) if (x.log) out.push(`  ${x.step}: ${x.log}`);
  list('not passed in this cycle', r.open);
  list('asked for in this round, and did not run to an end', r.notRun);
  list('green only on another commit', r.older);
  for (const x of r.rows) for (const m of x.warnings) out.push(`WARNING ${x.step}: ${m}`);
  for (const g of r.gaps) out.push(`NOT COVERED: ${g}`);
  const green = r.rows.filter((x) => x.state === 'green').length;
  out.push(`${r.verdict === 'green' ? 'GREEN' : r.verdict === 'red' ? 'RED' : 'NOT GREEN YET'}: ${green} of ${r.rows.length} steps green on ${short(r.sha)}`);
  if (r.next) out.push(`next: ${r.next}`);
  return out.join('\n');
}
