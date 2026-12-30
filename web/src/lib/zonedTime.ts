/**
 * A wall-clock time in a time zone, and the instant it stands for - both ways.
 *
 * Every other page only DRAWS an instant in the viewer's zone (lib/format).
 * Rewind asks for one: "Thursday 14:00 in Istanbul" has to become the UTC
 * instant the server compares with, on any machine, in any zone picked, on
 * the two nights a year when the clocks change.
 */
import { localeTag } from '@brftech/filex-core';

const HOUR = 3_600_000;
const DAY = 24 * HOUR;

/** What a date box and a time box hold: `2026-12-24` and `14:00`. */
export interface Wall {
  date: string;
  time: string;
}

export interface WallInstant {
  at: Date;
  /** `skipped`: the clocks jumped over this time, so the instant after the
   *  jump is meant. `twice`: the clocks went back over it, so the first of
   *  the two is meant. */
  note?: 'skipped' | 'twice';
}

const clocks = new Map<string, Intl.DateTimeFormat>();

function clock(zone: string): Intl.DateTimeFormat {
  let f = clocks.get(zone);
  if (!f) {
    f = new Intl.DateTimeFormat('en-US', {
      timeZone: zone,
      hourCycle: 'h23',
      year: 'numeric',
      month: '2-digit',
      day: '2-digit',
      hour: '2-digit',
      minute: '2-digit',
      second: '2-digit',
    });
    clocks.set(zone, f);
  }
  return f;
}

/** The zone's clock at `ms`, written as if it were UTC (whole seconds). */
function wallMs(ms: number, zone: string): number {
  const p: Record<string, number> = {};
  for (const part of clock(zone).formatToParts(ms)) if (part.type !== 'literal') p[part.type] = Number(part.value);
  return Date.UTC(p.year!, p.month! - 1, p.day!, p.hour!, p.minute!, p.second!);
}

function offsetAt(ms: number, zone: string): number {
  return wallMs(ms, zone) - Math.floor(ms / 1000) * 1000;
}

function instantOfWall(wall: number, zone: string): { ms: number; note?: WallInstant['note'] } {
  // The offsets a day before and a day after: across a change they differ,
  // and each gives one candidate.
  const before = offsetAt(wall - DAY, zone);
  const after = offsetAt(wall + DAY, zone);
  const fits = [...new Set([wall - before, wall - after])].filter((ms) => wallMs(ms, zone) === wall).sort((a, b) => a - b);
  if (fits.length === 0) return { ms: wall - before, note: 'skipped' };
  return fits.length > 1 ? { ms: fits[0]!, note: 'twice' } : { ms: fits[0]! };
}

/** The instant a date and a time stand for in `zone`; null when they are not
 *  a date and a time. */
export function wallToInstant(date: string, time: string, zone: string): WallInstant | null {
  const d = /^(\d{4})-(\d{2})-(\d{2})$/.exec(date);
  const h = /^(\d{2}):(\d{2})/.exec(time);
  if (!d || !h) return null;
  const wall = Date.UTC(+d[1]!, +d[2]! - 1, +d[3]!, +h[1]!, +h[2]!);
  if (Number.isNaN(wall) || new Date(wall).toISOString().slice(0, 16) !== `${date}T${h[1]}:${h[2]}`) return null;
  const { ms, note } = instantOfWall(wall, zone);
  return note ? { at: new Date(ms), note } : { at: new Date(ms) };
}

/** What the boxes say for an instant in `zone`. */
export function instantToWall(at: Date, zone: string): Wall {
  const iso = new Date(wallMs(at.getTime(), zone)).toISOString();
  return { date: iso.slice(0, 10), time: iso.slice(11, 16) };
}

/**
 * The starts of the periods from `from` to `to`, `step` hours long and lined
 * up with the zone's own clock (a six-hour period starts at 00, 06, 12, 18
 * there; a day at its midnight). The first one holds `from`.
 */
export function zonedPeriods(from: Date, to: Date, step: 1 | 6 | 24, zone: string): Date[] {
  const out: Date[] = [];
  let wall = Math.floor(wallMs(from.getTime(), zone) / (step * HOUR)) * step * HOUR;
  for (;;) {
    const ms = instantOfWall(wall, zone).ms;
    if (ms > to.getTime()) return out;
    if (!out.length || ms > out[out.length - 1]!.getTime()) out.push(new Date(ms));
    wall += step * HOUR;
  }
}

/** An instant on `zone`'s clock, in the viewer's language. */
export function formatInZone(at: Date | string, locale: string, zone: string): string {
  const d = new Date(at);
  if (Number.isNaN(d.getTime())) return '-';
  const part = (opts: Intl.DateTimeFormatOptions) => new Intl.DateTimeFormat(localeTag(locale), { ...opts, timeZone: zone }).format(d);
  return `${part({ dateStyle: 'medium' })}, ${part({ timeStyle: 'short' })}`;
}
