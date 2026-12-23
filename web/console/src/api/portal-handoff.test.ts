import { afterEach, describe, expect, it, vi } from 'vitest';

const code = 'A'.repeat(43);
const responseSession = {
  access_token: 'synthetic-portal-jwt', expires_in: 900, ephemeral: true, page: 'billing',
  user: { id: 202, username: 'new-account', role: 1, group: 'default' },
};
const answer = (data: unknown, status = 200) => new Response(JSON.stringify(
  status === 200 ? { success: true, data } : { success: false, message: 'invalid portal handoff' },
), { status });

afterEach(() => {
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
  sessionStorage.clear();
  localStorage.clear();
  window.history.replaceState(null, '', '/');
  vi.resetModules();
});

describe('desktop portal handoff bootstrap', () => {
  it('scrubs before any fetch and consumes once even with an existing different user', async () => {
    const client = await import('./client');
    client.setAuthSession({ ...responseSession, ephemeral: false, page: undefined,
      access_token: 'old-account-jwt', user: { ...responseSession.user, id: 101 } });
    const storageSpy = vi.spyOn(Storage.prototype, 'setItem');
    window.history.replaceState(null, '', '/console/wallet#handoff='+code+'&section=topup-history-heading');
    const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      expect(window.location.hash).toBe('#topup-history-heading');
      expect(input).toBe('/api/auth/portal-handoff/exchange');
      expect(JSON.parse(String(init?.body))).toEqual({ code });
      expect(new Headers(init?.headers).has('Authorization')).toBe(false);
      return answer(responseSession);
    });
    vi.stubGlobal('fetch', fetchMock);
    client.bootstrapPortalHandoff();
    expect(window.location.hash).toBe('#topup-history-heading');
    expect(client.getAuthSession()).toBeNull();
    await Promise.all([client.initializeAuthSession(), client.initializeAuthSession()]);
    expect(fetchMock).toHaveBeenCalledTimes(1);
    expect(client.getAuthSession()?.user.id).toBe(202);
    expect(sessionStorage.getItem('ztapi.portal.session')).toContain('synthetic-portal-jwt');
    expect(localStorage.length).toBe(0);
    expect(storageSpy.mock.calls.every(([key, value]) => !String(value).includes(code) && key.startsWith('ztapi.portal.'))).toBe(true);
  });

  it('rejects expired handoff without attempting to restore the old cookie, even on reload', async () => {
    const client = await import('./client');
    window.history.replaceState(null, '', '/console/wallet#handoff='+code);
    const fetchMock = vi.fn(async () => answer(null, 401));
    vi.stubGlobal('fetch', fetchMock);
    client.bootstrapPortalHandoff();
    await expect(client.initializeAuthSession()).rejects.toMatchObject({ status: 401 });
    expect(window.location.hash).toBe('');
    expect(client.portalHandoffFailed()).toBe(true);
    expect(client.getAuthSession()).toBeNull();
    vi.resetModules();
    const reloaded = await import('./client');
    await expect(reloaded.initializeAuthSession()).rejects.toMatchObject({ status: 401 });
    expect(fetchMock).toHaveBeenCalledTimes(1);
  });

  it('revalidates the stored tab session with an explicit UID and refuses a different cookie', async () => {
    sessionStorage.setItem('ztapi.portal.session', JSON.stringify(responseSession));
    const client = await import('./client');
    const fetchMock = vi.fn(async (_input: RequestInfo | URL, init?: RequestInit) => {
      expect(new Headers(init?.headers).get('New-Api-User')).toBe('202');
      expect(new Headers(init?.headers).get('X-ZTAPI-Portal-Session')).toBe('1');
      return answer({ ...responseSession, user: { ...responseSession.user, id: 303 } });
    });
    vi.stubGlobal('fetch', fetchMock);
    await expect(client.initializeAuthSession()).rejects.toMatchObject({ status: 401 });
    expect(client.getAuthSession()).toBeNull();
    expect(sessionStorage.getItem('ztapi.portal.session')).toBeNull();
  });
});
