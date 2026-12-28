import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { RouterProvider } from 'react-router-dom';
import { afterAll, afterEach, beforeAll, expect, it, vi } from 'vitest';
import { AppProviders } from '../../app/providers';
import { createZTAPIRouter } from '../../app/router';
import { getAuthSession } from '../../api/client';

const NativeRequest = globalThis.Request;
beforeAll(() => {
  globalThis.Request = class TestRequest extends NativeRequest {
    constructor(input: RequestInfo | URL, init?: RequestInit) {
      super(input, init && { ...init, signal: undefined });
    }
  };
});
afterAll(() => { globalThis.Request = NativeRequest; });

function response(body: unknown, status = 200) {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  });
}

function urlOf(input: RequestInfo | URL) {
  return typeof input === 'string' ? input : input instanceof URL ? input.href : input.url;
}

it('requires confirmation and sends the dedicated one-time trial username claim', async () => {
  const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = urlOf(input);
    if (url.endsWith('/auth/refresh')) return response({ success:true, data:{ access_token:'access-token', expires_in:900, user:{id:7, username:'zt_trial_023_test', role:1, group:'default'} } });
    if (url.endsWith('/user/self') && (!init?.method || init.method === 'GET')) return response({success:true,data:{ username:'zt_trial_023_test', username_changes_remaining:1, username_changed_at:0, has_password:true, trial_identity:{slot:23,state:'waiting'} }});
    return response({success:true,data:null});
  });
  vi.stubGlobal('fetch', fetchMock);
  render(<AppProviders><RouterProvider router={createZTAPIRouter(['/console/account'])} /></AppProviders>);
  expect(await screen.findByText(/当前为体验账号/)).toBeInTheDocument();
  const button = screen.getByRole('button',{name:'确认修改用户名（仅限 1 次）'});
  expect(button).toBeDisabled();
  fireEvent.change(screen.getByLabelText('新用户名'),{target:{value:'my-name'}});
  fireEvent.change(screen.getByLabelText('当前登录密码'),{target:{value:'current-password'}});
  fireEvent.click(screen.getByLabelText('我确认用户名仅可修改一次'));
  fireEvent.click(button);
  await waitFor(() => {
    const call = fetchMock.mock.calls.find(([input]) => urlOf(input).endsWith('/user/self/username'));
    expect(call).toBeDefined();
    expect(JSON.parse(String(call?.[1]?.body))).toEqual({username:'my-name',original_password:'current-password'});
  });
});

afterEach(async () => {
  cleanup();
  vi.unstubAllGlobals();
  const { clearAuthSession } = await import('../../api/client');
  clearAuthSession();
});

it('lets a signed-in user add and verify an email later', async () => {
  const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = urlOf(input);
    if (url.endsWith('/auth/refresh')) {
      return response({
        success: true,
        data: {
          access_token: 'access-token',
          expires_in: 900,
          user: { id: 7, username: 'alice', role: 1, group: 'default' },
        },
      });
    }
    if (url.endsWith('/user/self') && (!init?.method || init.method === 'GET')) {
      return response({
        success: true,
        data: { email: '', pending_email: '', email_verified: false },
      });
    }
    return response({ success: true, data: null });
  });
  vi.stubGlobal('fetch', fetchMock);

  render(
    <AppProviders>
      <RouterProvider router={createZTAPIRouter(['/console/account'])} />
    </AppProviders>,
  );

  expect(await screen.findByRole('heading', { name: '账号设置' })).toBeInTheDocument();
  fireEvent.change(await screen.findByLabelText('邮箱地址'), {
    target: { value: ' Owner@Example.com ' },
  });
  fireEvent.click(screen.getByRole('button', { name: '发送验证码' }));

  await waitFor(() => {
    expect(fetchMock.mock.calls.some(([input]) => urlOf(input).endsWith('/user/self/email/verification'))).toBe(true);
  });
  fireEvent.change(screen.getByLabelText('邮箱验证码'), {
    target: { value: 'abc123' },
  });
  fireEvent.click(screen.getByRole('button', { name: '确认绑定' }));

  await waitFor(() => {
    const call = fetchMock.mock.calls.find(([input]) => urlOf(input).endsWith('/user/self/email'));
    expect(call).toBeDefined();
    expect(JSON.parse(String((call?.[1] as RequestInit)?.body))).toEqual({
      email: 'owner@example.com',
      verification_code: 'abc123',
    });
  });
  expect(await screen.findByText('邮箱已验证，可用于找回密码。')).toBeInTheDocument();
});

it.each([false, true])('sets or changes the password using current-password requirement %s', async (hasPassword) => {
  const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = urlOf(input);
    if (url.endsWith('/auth/refresh')) return response({
      success: true,
      data: { access_token: 'current-session', expires_in: 900, user: { id: 7, username: 'alice', role: 1, group: 'default' } },
    });
    if (url.endsWith('/user/self') && init?.method !== 'PUT') return response({
      success: true, data: { has_password: hasPassword, email: '', pending_email: '', email_verified: false },
    });
    return response({ success: true, data: null });
  });
  vi.stubGlobal('fetch', fetchMock);
  render(<AppProviders><RouterProvider router={createZTAPIRouter(['/console/account'])} /></AppProviders>);
  const submit = await screen.findByRole('button', { name: hasPassword ? '修改登录密码' : '设置登录密码' });
  if (hasPassword) fireEvent.change(screen.getByLabelText('原密码'), { target: { value: 'previous-password' } });
  else expect(screen.queryByLabelText('原密码')).toBeNull();
  fireEvent.change(screen.getByLabelText('新密码', { exact: true }), { target: { value: 'another-password' } });
  fireEvent.change(screen.getByLabelText('确认新密码'), { target: { value: 'does-not-match' } });
  fireEvent.click(submit);
  expect(screen.getByRole('alert')).toHaveTextContent('两次输入的密码不一致');
  expect(fetchMock.mock.calls.some(([, init]) => init?.method === 'PUT')).toBe(false);
  fireEvent.change(screen.getByLabelText('确认新密码'), { target: { value: 'another-password' } });
  fireEvent.click(submit);
  expect(await screen.findByText('密码已保存，请使用新密码重新登录。')).toBeInTheDocument();
  const put = fetchMock.mock.calls.find(([, init]) => init?.method === 'PUT');
  expect(JSON.parse(String(put?.[1]?.body))).toEqual({
    password: 'another-password', ...(hasPassword ? { original_password: 'previous-password' } : {}),
  });
  expect(getAuthSession()).toBeNull();
});

it.each([
  ['waiting', true, undefined, '首次成功使用后开始计 14 天'],
  ['active', true, '2027-01-11T23:57:00.123Z', '体验期至'],
  ['expired', true, '2026-01-02T04:03:00Z', '体验期至'],
  ['active', true, 'malformed', '暂时无法读取体验到期时间'],
  ['promoted', true, undefined, ''],
  ['waiting', false, undefined, ''],
] as const)('uses the server expiry for %s, delivery=%s, date=%s', async (state, delivery, expiry, expected) => {
  vi.stubGlobal('fetch', vi.fn(async (input: RequestInfo | URL) => {
    const url = urlOf(input);
    if (url.endsWith('/auth/refresh')) return response({ success: true, data: {
      access_token: 'test-access', expires_in: 900, user: { id: 7, username: 'example', role: 1, group: 'default' },
    } });
    return response({ success: true, data: { username: 'example', username_changes_remaining: 1,
      trial_identity: { slot: 1, state, starts_on_delivery: delivery, expires_at: expiry } } });
  }));
  render(<AppProviders><RouterProvider router={createZTAPIRouter(['/console/account'])} /></AppProviders>);
  await screen.findByText(/当前为体验账号/);
  if (!expected) {
    expect(screen.queryByText(/体验期至|首次成功使用|暂时无法读取体验/)).toBeNull();
  } else if (expected === '体验期至') {
    const stamp = screen.getByText(/体验期至/);
    expect(stamp).toHaveAttribute('datetime', expiry);
    expect(stamp).toHaveTextContent(/体验期至 \d{4}-\d\d-\d\d \d\d:\d\d（本地时间，UTC[+-]\d\d:\d\d）/);
  } else {
    expect(screen.getByText(expected)).toBeVisible();
  }
});
