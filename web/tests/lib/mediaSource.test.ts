// Task #494: when the viewer fetches a picture, a PDF, a sound or a film
// itself instead of handing the element the preview address.
//
// Red before: there was no such case. An `<img>` under a bearer sign-in (the
// filex phone app, the fishapp PWA) went out without the header and showed a
// broken picture - measured on a phone, 2026-12-16. The viewer's wiring is
// measured in tests/components/viewerMediaFetch.test.ts.
import { describe, expect, it } from 'vitest';
import {
  MEDIA_FETCH_MAX_BYTES,
  inlinePdfViewer,
  mediaBlobType,
  mediaFetchWanted,
  mediaNeedsFetch,
} from '@brftech/filex-core/src/lib/mediaSource';

describe('mediaNeedsFetch: does the sign-in stay off an element’s request?', () => {
  it('is yes for a key in a header, in either shape of the config', () => {
    expect(mediaNeedsFetch({ kind: 'bearer', token: 't' })).toBe(true);
    expect(mediaNeedsFetch({ kind: 'basic', user: 'u', pass: 'p' })).toBe(true);
    expect(mediaNeedsFetch({ type: 'bearer', token: 't' })).toBe(true);
  });

  it('is no where the browser signs it: a cookie session, no auth, nothing said', () => {
    expect(mediaNeedsFetch({ kind: 'csrf', csrf: 'x' })).toBe(false);
    expect(mediaNeedsFetch({ kind: 'none' })).toBe(false);
    expect(mediaNeedsFetch(undefined)).toBe(false);
  });

  it('is no when the host signs the elements’ requests itself (the desktop app)', () => {
    expect(mediaNeedsFetch({ kind: 'bearer', token: 't' }, true)).toBe(false);
    expect(mediaNeedsFetch({ kind: 'bearer', token: 't' }, false)).toBe(true);
  });
});

describe('mediaFetchWanted: which files are fetched', () => {
  const ask = (over: Partial<Parameters<typeof mediaFetchWanted>[0]> = {}) =>
    mediaFetchWanted({ fetchMedia: true, kind: 'image', url: '/preview?path=a', size: 1024, inlinePdf: true, ...over });

  it('fetches a picture, whatever its size', () => {
    expect(ask()).toBe(true);
    expect(ask({ size: undefined })).toBe(true);
    expect(ask({ size: MEDIA_FETCH_MAX_BYTES * 4 })).toBe(true);
  });

  it('fetches nothing when the elements can carry the sign-in', () => {
    expect(ask({ fetchMedia: false })).toBe(false);
  });

  it('never fetches a source already in memory (an encrypted folder’s copy)', () => {
    expect(ask({ url: 'blob:https://x/1' })).toBe(false);
    expect(ask({ url: 'data:image/png;base64,AA' })).toBe(false);
    expect(ask({ url: '' })).toBe(false);
  });

  it('fetches a PDF only where the page can draw one', () => {
    expect(ask({ kind: 'pdf' })).toBe(true);
    expect(ask({ kind: 'pdf', inlinePdf: false })).toBe(false);
  });

  it('fetches a sound or a film up to the limit, and only of a known size', () => {
    for (const kind of ['audio', 'video']) {
      expect(ask({ kind, size: MEDIA_FETCH_MAX_BYTES })).toBe(true);
      expect(ask({ kind, size: MEDIA_FETCH_MAX_BYTES + 1 })).toBe(false);
      expect(ask({ kind, size: undefined })).toBe(false);
      expect(ask({ kind, size: null })).toBe(false);
    }
  });

  it('leaves every other kind alone: those viewers fetch with the headers already', () => {
    for (const kind of ['code', 'text', 'markdown', 'viewer', 'office', 'app', 'other']) {
      expect(ask({ kind })).toBe(false);
    }
  });
});

describe('inlinePdfViewer', () => {
  it('believes only a browser that says it has none', () => {
    expect(inlinePdfViewer({ pdfViewerEnabled: false })).toBe(false);
    expect(inlinePdfViewer({ pdfViewerEnabled: true })).toBe(true);
    expect(inlinePdfViewer({})).toBe(true);
    expect(inlinePdfViewer(undefined)).toBe(true);
  });
});

describe('mediaBlobType', () => {
  it('keeps the answer’s own type, without its parameters', () => {
    expect(mediaBlobType('image/png', 'image/jpeg', 'jpg')).toBe('image/png');
    expect(mediaBlobType('Application/PDF; charset=binary', null, 'pdf')).toBe('application/pdf');
  });

  it('takes the listing’s, then the name’s, for an answer that names none', () => {
    expect(mediaBlobType('application/octet-stream', 'application/pdf', 'pdf')).toBe('application/pdf');
    expect(mediaBlobType('', 'application/octet-stream', 'svg')).toBe('image/svg+xml');
    expect(mediaBlobType(null, undefined, 'mp3')).toBe('audio/mpeg');
    expect(mediaBlobType('', '', 'xyz')).toBe('application/octet-stream');
  });
});
