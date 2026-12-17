// The sign-in hand-off (lib/desktopHandoff): the desktop app's pairing, kept as
// it was, and its redirect delivery mode for an application connecting (#370) -
// stashed from the sign-in address under either name, asked of the server
// before anything is shown, and completed only with the person's "Allow".
import { beforeEach, describe, expect, it, vi } from 'vitest';

const api = vi.hoisted(() => ({ post: vi.fn() }));
vi.mock('@/api/client', () => ({ api }));

import {
  allowConnect,
  checkConnect,
  clearHandoff,
  completeDesktopHandoff,
  connectBodyKey,
  hasPendingHandoff,
  navigableUrl,
  pendingHandoff,
  stashDesktopHandoff,
  stashHandoffFromQuery,
} from '@/lib/desktopHandoff';

const KEY = 'filex.desktopHandoff';

beforeEach(() => {
  sessionStorage.clear();
  api.post.mockReset();
});

describe('stashing from the sign-in address', () => {
  it('keeps a desktop pairing as it always did', () => {
    stashDesktopHandoff('s1', 'c1');
    expect(pendingHandoff()).toEqual({ mode: 'desktop', state: 's1', challenge: 'c1' });
    expect(hasPendingHandoff()).toBe(true);
  });

  it('reads a stash written before redirect mode as the desktop pairing', () => {
    sessionStorage.setItem(KEY, JSON.stringify({ state: 'old', challenge: 'cc' }));
    expect(pendingHandoff()).toEqual({ mode: 'desktop', state: 'old', challenge: 'cc' });
  });

  it('takes the neutral names and the redirect parameters: redirect mode', () => {
    stashHandoffFromQuery({
      connect_state: 'st',
      connect_challenge: 'ch',
      redirect_uri: 'https://mail.example.com/oauth/callback',
      name: 'Bulwark Mail',
      scope: 'read,write',
    });
    expect(pendingHandoff()).toEqual({
      mode: 'connect',
      state: 'st',
      challenge: 'ch',
      redirectUri: 'https://mail.example.com/oauth/callback',
      name: 'Bulwark Mail',
      scope: 'read,write',
    });
  });

  it('takes the desktop names with a redirect too', () => {
    stashHandoffFromQuery({ desktop_state: 'st', desktop_challenge: 'ch', redirect_uri: 'https://a.example/cb' });
    expect(pendingHandoff()).toMatchObject({ mode: 'connect', state: 'st', challenge: 'ch', name: '', scope: '' });
  });

  it('stashes nothing for an ordinary visit, and does not drop a waiting one', () => {
    stashDesktopHandoff('keep', 'me');
    stashHandoffFromQuery({ redirect: '/explore' });
    stashHandoffFromQuery({ connect_state: 'only-a-state' });
    expect(pendingHandoff()).toEqual({ mode: 'desktop', state: 'keep', challenge: 'me' });
  });

  it('a redirect address that is not one string stashes nothing (not a desktop pairing either)', () => {
    stashHandoffFromQuery({ connect_state: 's', connect_challenge: 'c', redirect_uri: '' });
    expect(pendingHandoff()).toBeNull();
    stashHandoffFromQuery({ connect_state: 's', connect_challenge: 'c', redirect_uri: { x: 1 } });
    expect(pendingHandoff()).toBeNull();
  });

  it('refuses values no request would carry', () => {
    stashHandoffFromQuery({ connect_state: 'x'.repeat(600), connect_challenge: 'c' });
    expect(pendingHandoff()).toBeNull();
    sessionStorage.setItem(KEY, '{not json');
    expect(pendingHandoff()).toBeNull();
  });
});

describe('the desktop pairing completes on its own', () => {
  it('mints, clears the stash first and goes to the deep link', async () => {
    stashDesktopHandoff('s1', 'c1');
    api.post.mockResolvedValue({ data: { code: 'abc', email: 'me@example.com' } });
    const code = await completeDesktopHandoff();
    expect(code).toBe('abc');
    expect(api.post).toHaveBeenCalledWith('/auth/desktop/complete', expect.objectContaining({ state: 's1', challenge: 'c1' }));
    expect(api.post.mock.calls[0]![1]).not.toHaveProperty('allow');
    expect(pendingHandoff()).toBeNull();
  });

  it('lists the key under the name the app gave itself (client, #454)', async () => {
    stashHandoffFromQuery({ desktop_state: 's2', desktop_challenge: 'c2', client: 'filex Android - Google Pixel 8' });
    expect(pendingHandoff()).toEqual({ mode: 'desktop', state: 's2', challenge: 'c2', client: 'filex Android - Google Pixel 8' });
    api.post.mockResolvedValue({ data: { code: 'xyz' } });
    await completeDesktopHandoff();
    expect(api.post).toHaveBeenCalledWith('/auth/desktop/complete', {
      state: 's2',
      challenge: 'c2',
      label: 'filex Android - Google Pixel 8',
    });
  });

  it('an app that names nothing is listed as before', async () => {
    stashDesktopHandoff('s3', 'c3');
    api.post.mockResolvedValue({ data: { code: 'q' } });
    await completeDesktopHandoff();
    expect(String(api.post.mock.calls[0]![1].label)).toMatch(/^filex desktop - /);
  });

  it('a client name is the deep link\'s only: a redirect request keeps its own name', () => {
    stashHandoffFromQuery({ connect_state: 's', connect_challenge: 'c', redirect_uri: 'https://a.example/cb', name: 'Mail', client: 'x' });
    expect(pendingHandoff()).not.toHaveProperty('client');
    stashHandoffFromQuery({ desktop_state: 's', desktop_challenge: 'c', client: 'y'.repeat(201) });
    expect(pendingHandoff()).toEqual({ mode: 'desktop', state: 's', challenge: 'c' });
  });

  it('never completes a connect request', async () => {
    stashHandoffFromQuery({ connect_state: 's', connect_challenge: 'c', redirect_uri: 'https://a.example/cb' });
    expect(await completeDesktopHandoff()).toBeNull();
    expect(api.post).not.toHaveBeenCalled();
    expect(pendingHandoff()?.mode).toBe('connect');
  });
});

describe('a connect request is asked, then completed with Allow', () => {
  const req = {
    mode: 'connect' as const,
    state: 'st',
    challenge: 'ch',
    redirectUri: 'https://mail.example.com/cb',
    name: 'Bulwark Mail',
    scope: 'read,write',
  };

  it('asks the server with the request, and reads its answer', async () => {
    api.post.mockResolvedValue({
      data: {
        host: 'mail.example.com',
        origin: 'https://mail.example.com',
        name: 'Bulwark Mail',
        scope: 'read,write',
        verbs: ['read', 'write'],
        comments: false,
        email: 'me@example.com',
        deny_url: 'https://mail.example.com/cb?error=access_denied&state=st',
      },
    });
    const ask = await checkConnect(req);
    expect(api.post).toHaveBeenCalledWith('/auth/connect/check', {
      state: 'st',
      redirect_uri: 'https://mail.example.com/cb',
      scope: 'read,write',
      name: 'Bulwark Mail',
    });
    expect(ask).toMatchObject({ host: 'mail.example.com', verbs: ['read', 'write'], email: 'me@example.com' });
  });

  it('Allow sends allow: true and answers where to go', async () => {
    api.post.mockResolvedValue({ data: { code: 'k', email: 'me@example.com', redirect: 'https://mail.example.com/cb?code=k&state=st' } });
    const out = await allowConnect(req);
    expect(api.post).toHaveBeenCalledWith('/auth/connect/complete', {
      state: 'st',
      challenge: 'ch',
      redirect_uri: 'https://mail.example.com/cb',
      name: 'Bulwark Mail',
      scope: 'read,write',
      allow: true,
    });
    expect(out.redirect).toBe('https://mail.example.com/cb?code=k&state=st');
  });

  it('the body never claims more or less than the verbs', () => {
    expect(connectBodyKey(['read'])).toBe('bodyRead');
    expect(connectBodyKey(['read', 'write'])).toBe('bodyWrite');
    expect(connectBodyKey(['read', 'write', 'delete'])).toBe('bodyDelete');
    expect(connectBodyKey([])).toBe('bodyRead');
  });

  it('only an absolute http(s) address is navigated to', () => {
    expect(navigableUrl('https://a.example/cb?code=1')).toBe('https://a.example/cb?code=1');
    expect(navigableUrl('http://127.0.0.1:8080/cb')).toBe('http://127.0.0.1:8080/cb');
    expect(navigableUrl('javascript:alert(1)')).toBeNull();
    expect(navigableUrl('/relative')).toBeNull();
    expect(navigableUrl('')).toBeNull();
  });

  it('clearHandoff forgets it', () => {
    stashHandoffFromQuery({ connect_state: 's', connect_challenge: 'c', redirect_uri: 'https://a.example/cb' });
    clearHandoff();
    expect(hasPendingHandoff()).toBe(false);
  });
});
