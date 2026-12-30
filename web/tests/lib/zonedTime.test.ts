// A date and a time in a zone, and the instant they stand for (lib/zonedTime):
// the moment a rewind goes back to. The two nights a year the clocks change
// are where a guess is an hour of somebody's work.
import { describe, expect, it } from 'vitest';
import { formatInZone, instantToWall, wallToInstant, zonedPeriods } from '@/lib/zonedTime';

const iso = (date: string, time: string, zone: string) => {
  const r = wallToInstant(date, time, zone);
  return r && [r.at.toISOString(), r.note];
};

describe('a wall-clock time in a zone', () => {
  it('is that zone’s, not the machine’s', () => {
    expect(iso('2026-12-24', '14:00', 'Europe/Istanbul')).toEqual(['2026-12-24T11:00:00.000Z', undefined]);
    expect(iso('2026-12-24', '14:00', 'UTC')).toEqual(['2026-12-24T14:00:00.000Z', undefined]);
    expect(iso('2026-07-01', '00:30', 'Asia/Kolkata')).toEqual(['2026-06-30T19:00:00.000Z', undefined]);
    expect(iso('2026-07-01', '09:00', 'America/New_York')).toEqual(['2026-07-01T13:00:00.000Z', undefined]);
  });

  it('that the clocks jumped over is the first moment after the jump, and says so', () => {
    // Berlin, 2026-03-29: 02:00 became 03:00.
    expect(iso('2026-03-29', '02:30', 'Europe/Berlin')).toEqual(['2026-03-29T01:30:00.000Z', 'skipped']);
    expect(iso('2026-03-29', '01:59', 'Europe/Berlin')).toEqual(['2026-03-29T00:59:00.000Z', undefined]);
    expect(iso('2026-03-29', '03:00', 'Europe/Berlin')).toEqual(['2026-03-29T01:00:00.000Z', undefined]);
  });

  it('that happened twice is the first of the two, and says so', () => {
    // Berlin, 2026-10-25: 03:00 became 02:00.
    expect(iso('2026-10-25', '02:30', 'Europe/Berlin')).toEqual(['2026-10-25T00:30:00.000Z', 'twice']);
    expect(iso('2026-10-25', '03:00', 'Europe/Berlin')).toEqual(['2026-10-25T02:00:00.000Z', undefined]);
  });

  it('that is no date or time is nothing', () => {
    for (const [d, h] of [['', '10:00'], ['2026-12-24', ''], ['2026-02-30', '10:00'], ['2026-12-24', '25:00']]) {
      expect(wallToInstant(d!, h!, 'UTC'), `${d} ${h}`).toBeNull();
    }
  });

  it('goes back to the same boxes', () => {
    const at = new Date('2026-12-24T22:15:00Z');
    expect(instantToWall(at, 'Europe/Istanbul')).toEqual({ date: '2026-12-25', time: '01:15' });
    expect(instantToWall(at, 'America/New_York')).toEqual({ date: '2026-12-24', time: '17:15' });
  });

  it('is written in the reader’s language on that zone’s clock', () => {
    expect(formatInZone('2026-12-24T11:00:00Z', 'tr', 'Europe/Istanbul')).toBe('24 Ara 2026, 14:00');
    expect(formatInZone('2026-12-24T11:00:00Z', 'en', 'UTC')).toMatch(/Dec 24, 2026, 11:00/);
    expect(formatInZone('', 'en', 'UTC')).toBe('-');
  });
});

describe('the periods of the chart', () => {
  const hours = (from: string, to: string, step: 1 | 6 | 24, zone: string) =>
    zonedPeriods(new Date(from), new Date(to), step, zone).map((d) => d.toISOString().slice(5, 16));

  it('begin on the zone’s own hours and midnights', () => {
    expect(hours('2026-12-24T10:20:00Z', '2026-12-24T12:40:00Z', 1, 'UTC')).toEqual(['12-24T10:00', '12-24T11:00', '12-24T12:00']);
    expect(hours('2026-12-24T10:20:00Z', '2026-12-24T12:40:00Z', 1, 'Asia/Kolkata')).toEqual(['12-24T09:30', '12-24T10:30', '12-24T11:30', '12-24T12:30']);
    expect(hours('2026-12-24T10:00:00Z', '2026-12-26T10:00:00Z', 24, 'Europe/Istanbul')).toEqual(['12-23T21:00', '12-24T21:00', '12-25T21:00']);
  });

  it('keep their midnights over a change of the clocks, and no hour is drawn twice', () => {
    expect(hours('2026-03-28T12:00:00Z', '2026-03-30T12:00:00Z', 24, 'Europe/Berlin')).toEqual(['03-27T23:00', '03-28T23:00', '03-29T22:00']);
    const spring = hours('2026-03-28T23:30:00Z', '2026-03-29T03:30:00Z', 1, 'Europe/Berlin');
    expect(new Set(spring).size).toBe(spring.length);
  });
});
