import { afterEach, expect, it, vi } from 'vitest';
import {
  AuthClientError, apiClient, authErrorMessage, clearAuthSession, getAuthSession, login,
  register, setAuthSession,
} from './client';

afterEach(() => {
  clearAuthSession();
  vi.unstubAllGlobals();
});

const credentials = { username: 'qa_login', password: 'synthetic-passphrase' };

it.each([
  [429, '<html>gateway rate limit</html>', 'rate_limited', '请求过于频繁，请稍后再试'],
  [456, 'cc challenge required', 'edge_blocked', '请求触发安全防护拦截，请刷新页面或切换网络后重试'],
  [403, '<html>challenge page</html>', 'edge_blocked', '请求触发安全防护拦截，请刷新页面或切换网络后重试'],
  [403, '{"error":"edge challenge"}', 'edge_blocked', '请求触发安全防护拦截，请刷新页面或切换网络后重试'],
  [403, '{"success":false,"message":"invalid credentials"}', 'invalid_credentials', '账号或密码错误'],
  [503, '{"success":false,"message":"invalid credentials"}', 'unknown', '服务暂不可用，请稍后重试'],
] as const)('classifies login HTTP %i without leaking the response', async (status, body, kind, copy) => {
  const fetch = vi.fn().mockResolvedValue(new Response(body, { status }));
  vi.stubGlobal('fetch', fetch);
  const result = login(credentials);
  await expect(result).rejects.toMatchObject({ kind, status });
  expect(authErrorMessage(await result.catch((error: unknown) => error))).toBe(copy);
  expect(fetch).toHaveBeenCalledTimes(1);
});

it('reports a rejected fetch as a network failure', async () => {
  vi.stubGlobal('fetch', vi.fn().mockRejectedValue(new TypeError('proxy connection failed')));
  const result = login(credentials);
  await expect(result).rejects.toMatchObject({ kind: 'network', status: undefined });
  expect(authErrorMessage(await result.catch((error: unknown) => error)))
    .toBe('网络连接异常，请检查网络或代理设置后重试');
});

it('does not clear the session or replay when refresh is rate limited', async () => {
  setAuthSession({
    access_token: 'fixture-token', expires_in: 900,
    user: { id: 1, username: 'fixture', role: 1, group: 'default' },
  });
  const fetch = vi.fn()
    .mockResolvedValueOnce(new Response('{"success":false,"message":"unauthorized"}', { status: 401 }))
    .mockResolvedValueOnce(new Response('rate limited', { status: 429 }));
  vi.stubGlobal('fetch', fetch);
  await expect(apiClient.get('/fixture')).rejects.toMatchObject({ kind: 'rate_limited', status: 429 });
  expect(getAuthSession()?.access_token).toBe('fixture-token');
  expect(fetch).toHaveBeenCalledTimes(2);
});

it('classifies only the documented captcha rejection as invalid captcha', async () => {
  vi.stubGlobal('fetch', vi.fn().mockResolvedValue(new Response(
    JSON.stringify({ success: false, message: 'invalid captcha' }),
    { status: 400, headers: { 'Content-Type': 'application/json' } },
  )));
  await expect(register({ username: 'qa_captcha', password: 'synthetic-passphrase', captcha_id: 'one', captcha_code: 'bad' }))
    .rejects.toMatchObject({ kind: 'invalid_captcha' });
});

it('provides actionable captcha copy instead of a server outage message', () => {
  expect(authErrorMessage(new AuthClientError('invalid_captcha')))
    .toBe('验证码错误或已过期，请输入新的验证码');
});

it.each([
  [503, 'invalid captcha'],
  [400, 'invalid captcha: internal password=private-value'],
  [500, 'database failure: internal-secret'],
])('keeps unrecognized server failures private (%s)', async (status, message) => {
  vi.stubGlobal('fetch', vi.fn().mockResolvedValue(new Response(
    JSON.stringify({ success: false, message }),
    { status, headers: { 'Content-Type': 'application/json' } },
  )));
  try {
    await register({ username: 'qa_captcha', password: 'synthetic-passphrase' });
    throw new Error('registration unexpectedly succeeded');
  } catch (error) {
    expect(error).toBeInstanceOf(AuthClientError);
    expect(authErrorMessage(error)).toBe('服务暂不可用，请稍后重试');
  }
});
