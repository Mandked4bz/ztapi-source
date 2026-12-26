import { afterEach, expect, it, vi } from 'vitest';
import { clearAuthSession, initializeAuthSession, login, logoutSession, refreshSession, register } from './client';

const hint = 'ztapi.auth.has_session';
const session = { access_token: 'fixture', expires_in: 900, user: { id: 7, username: 'a', role: 1, group: 'default' } };
const reply = (data: unknown) => new Response(JSON.stringify({ success: true, data }));

afterEach(() => {
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
  clearAuthSession();
  sessionStorage.clear();
  localStorage.clear();
});

it.each([login, register])('persists just the ordinary hint and clears it on explicit logout', async submit => {
  vi.stubGlobal('fetch', vi.fn(async () => reply(session)));
  await submit({ username: 'a', password: 'fixture' });
  expect(Object.entries(localStorage)).toEqual([[hint, '1']]);
  await logoutSession();
  expect(localStorage.getItem(hint)).toBeNull();
});

it.each([401, 429, 456, 503, 0])('only explicit unauthorized refresh removes the hint: %i', async status => {
  localStorage.setItem(hint, '1');
  vi.stubGlobal('fetch', vi.fn(async () => {
    if (!status) throw new TypeError('offline');
    return new Response(JSON.stringify({ success: false, message: 'unauthorized' }), { status });
  }));
  await expect(initializeAuthSession()).rejects.toThrow();
  expect(localStorage.getItem(hint)).toBe(status === 401 ? null : '1');
});

it('does not touch a regular account hint on portal refresh or portal logout', async () => {
  vi.resetModules();
  const portal = await import('./client');
  localStorage.setItem(hint, '1');
  sessionStorage.setItem('ztapi.portal.session', JSON.stringify({ ...session, ephemeral: true }));
  vi.stubGlobal('fetch', vi.fn(async () => reply({ ...session, ephemeral: true })));
  const writes = vi.spyOn(Storage.prototype, 'setItem');
  const deletes = vi.spyOn(Storage.prototype, 'removeItem');
  await portal.initializeAuthSession();
  await portal.logoutSession();
  await expect(portal.initializeAuthSession()).rejects.toMatchObject({ status: 401 });
  expect([...writes.mock.calls, ...deletes.mock.calls].some(([key]) => key === hint)).toBe(false);
  expect(localStorage.getItem(hint)).toBe('1');
});

it('does not require writable persistent storage for protected restoration', async () => {
  vi.spyOn(window, 'localStorage', 'get').mockImplementation(() => { throw new Error('disabled'); });
  const fetcher = vi.fn(async () => reply(session));
  vi.stubGlobal('fetch', fetcher);
  expect(await initializeAuthSession()).toBeNull();
  expect(fetcher).not.toHaveBeenCalled();
  expect(await refreshSession()).toEqual(session);
});
