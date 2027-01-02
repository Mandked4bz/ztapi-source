import { act, cleanup, fireEvent, render, screen } from '@testing-library/react';
import { RouterProvider } from 'react-router-dom';
import { afterEach, vi } from 'vitest';
import { clearAuthSession } from '../api/client';
import { AppProviders } from './providers';
import { createZTAPIRouter, legacyWorkbenchRedirect } from './router';

const NativeRequest = globalThis.Request;

beforeEach(() => {
  vi.spyOn(window.navigator, 'language', 'get').mockReturnValue('zh-CN');
});

beforeAll(() => {
  globalThis.Request = class TestRequest extends NativeRequest {
    constructor(input: RequestInfo | URL, init?: RequestInit) {
      super(input, init === undefined ? init : { ...init, signal: undefined });
    }
  };
});

afterAll(() => {
  globalThis.Request = NativeRequest;
});

afterEach(() => {
  cleanup();
  clearAuthSession();
  localStorage.clear();
  document.documentElement.lang = '';
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

function jsonResponse(body: unknown, status = 200) {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  });
}

async function renderWithProviders(path: string, authenticated: boolean) {
  vi.stubGlobal('fetch', vi.fn(async (input: RequestInfo | URL) => {
    if (input === '/api/auth/refresh') {
      return authenticated
        ? jsonResponse({ success: true, data: {
          access_token: 'memory-token', expires_in: 900,
          user: { id: 1, username: 'alice', role: 1, group: 'default' },
        } })
        : jsonResponse({ success: false, message: 'unauthorized' }, 401);
    }
    if (input === '/api/user/models' && authenticated) {
      return jsonResponse({ success: true, data: [], catalog: [] });
    }
    return jsonResponse({ success: false, message: 'not configured in route fixture' }, 404);
  }));

  const router = createZTAPIRouter([path]);
  // Commit the refresh and effect-driven redirects before querying the destination DOM.
  await act(async () => {
    render(<AppProviders><RouterProvider router={router} /></AppProviders>);
  });
  return router;
}

it('renders the ZTAPI home route', async () => {
  render(<RouterProvider router={createZTAPIRouter(['/'])} />);

  expect(
    await screen.findByRole(
      'heading',
      {
        name: '面向 Claude Code、Cursor 与 Codex 的多协议直连 AI 网关',
      },
      { timeout: 10_000 },
    ),
  ).toBeInTheDocument();
}, 10_000);

it('renders the models route', async () => {
  render(<RouterProvider router={createZTAPIRouter(['/models'])} />);

  expect(
    await screen.findByRole('heading', { name: '模型与价格' }),
  ).toBeInTheDocument();
  expect(screen.getAllByRole('main')).toHaveLength(1);
});

it('renders the public showcase route without authentication', async () => {
  await renderWithProviders('/showcase', false);
  // The lazy showcase chunk is loaded while other test workers are compiling.
  expect(await screen.findByRole('heading', { name: '精品实战案例馆' }, { timeout: 10_000 })).toBeInTheDocument();
  expect(screen.getAllByRole('button', { name: /^查看案例/ })).toHaveLength(7);
});

it('renders a friendly 404 with home and console links', async () => {
  render(<RouterProvider router={createZTAPIRouter(['/unrecognized/page'])} />);
  expect(await screen.findByRole('heading', { name: '找不到此页面' })).toBeVisible();
  expect(screen.getByRole('link', { name: '返回首页' })).toHaveAttribute('href', '/');
  expect(screen.getByRole('link', { name: '返回控制台' })).toHaveAttribute('href', '/console');
});

it('keeps the legacy workbench URL as a document redirect with the model query', () => {
  const redirect = legacyWorkbenchRedirect('https://ztapi.vip/console/test?model=route-fixture');
  expect(redirect.headers.get('Location')).toBe('/console/workbench/text?model=route-fixture');
  expect(redirect.headers.get('X-Remix-Reload-Document')).toBe('true');
});

it.each([
  ['/docs/api', 'API 手册'],
  ['/docs/integration', '集成指南'],
  ['/docs/user-guide', '用户指南'],
  ['/docs/faq', '常见问题'],
])('renders the public documentation route %s', async (path, heading) => {
  render(<RouterProvider router={createZTAPIRouter([path])} />);

  expect(await screen.findByRole('heading', { name: heading }, { timeout: 10_000 })).toBeInTheDocument();
  expect(screen.getByRole('navigation', { name: '文档分类' })).toBeVisible();
  expect(screen.getAllByText('https://ztapi.vip/v1').length).toBeGreaterThan(0);
}, 15_000);

it.each([
  ['/login', '登录 ZTAPI'],
  ['/register', '创建 ZTAPI 账号'],
  ['/forgot-password', '找回密码'],
  ['/reset-password?email=alice%40example.com&token=one-time-token', '设置新密码'],
])('renders the unauthenticated %s route', async (path, heading) => {
  await renderWithProviders(path, false);

  expect(await screen.findByRole('heading', { name: heading })).toBeInTheDocument();
});

it.each([
  ['/console', '看板'],
  ['/console/keys', 'API 密钥'],
  ['/console/models', '模型支持'],
  ['/console/workbench/text', '文本工作台'],
  ['/console/workbench/image', '图像工作台'],
  ['/console/workbench/video', '视频工作台'],
  ['/console/guide', '使用说明'],
  ['/console/logs', '使用日志'],
  ['/console/spending', '消费预警'],
  ['/console/support', '平台客服'],
  ['/console/wallet', '余额充值'],
])('renders the authenticated %s route', async (path, heading) => {
  await renderWithProviders(path, true);

  expect(await screen.findByRole('heading', { name: heading })).toBeInTheDocument();
});

it('protects the standalone support route from unauthenticated access', async () => {
  await renderWithProviders('/console/support', false);
  expect(await screen.findByRole('heading', { name: '登录 ZTAPI' })).toBeVisible();
  expect(screen.queryByLabelText('客服聊天')).toBeNull();
});

it.each(['/console/support', '/console/support%E3%80%82?redirect=https://example.invalid'])(
  'returns first-time Telegram users to binding after login from %s',
  async (path) => {
    const router = await renderWithProviders(path, false);
    expect(router.state.location.pathname).toBe('/login');
    expect(new URLSearchParams(router.state.location.search).get('redirect')).toBe('/console/support');
    const api = vi.fn(async (input: RequestInfo | URL) => {
      if (input === '/api/auth/login') return jsonResponse({ success: true, data: {
        access_token: 'memory-token', expires_in: 900,
        user: { id: 1, username: 'alice', role: 1, group: 'default' },
      } });
      if (input === '/api/support/config') return jsonResponse({ success: true, data: { telegram_binding_enabled: true } });
      if (input === '/api/support/telegram-binding') return jsonResponse({ success: true, data: { enabled: true, bound: false } });
      return jsonResponse({ success: true, data: { items: [] } });
    });
    vi.stubGlobal('fetch', api);
    fireEvent.change(screen.getByLabelText('账号'), { target: { value: 'alice' } });
    fireEvent.change(screen.getByLabelText('密码'), { target: { value: 'fixture-password' } });
    fireEvent.click(screen.getByRole('button', { name: '登录' }));
    expect(await screen.findByRole('button', { name: '绑定 Telegram' })).toBeEnabled();
    expect(router.state.location.pathname).toBe('/console/support');
    expect(api).toHaveBeenCalledWith('/api/support/telegram-binding', expect.objectContaining({ method: 'GET' }));
  },
);

it('normalizes only the old Telegram support link for signed-in users', async () => {
  const router = await renderWithProviders('/console/support。', true);
  expect(router.state.location.pathname).toBe('/console/support');
  expect(await screen.findByRole('heading', { name: '平台客服' })).toBeVisible();
  await act(async () => { await router.navigate('/console/support。extra'); });
  expect(await screen.findByRole('heading', { name: '找不到此页面' })).toBeVisible();
});

it('keeps model support and integration guidance in the console navigation', async () => {
  await renderWithProviders('/console', true);

  await screen.findByRole('heading', { name: '看板' });
  expect(screen.getByRole('link', { name: '模型市场' })).toHaveAttribute(
    'href',
    '/console/models',
  );
  expect(screen.getByRole('link', { name: 'API 文档' })).toHaveAttribute(
    'href',
    '/console/guide',
  );
  expect(screen.getByRole('link', { name: '工作台' })).toHaveAttribute(
    'href',
    '/console/workbench/text',
  );
});

it('switches the public site to English and persists the language without changing technical values', async () => {
  vi.spyOn(window.navigator, 'language', 'get').mockReturnValue('zh-CN');
  await renderWithProviders('/', false);

  await screen.findByRole('heading', { name: '面向 Claude Code、Cursor 与 Codex 的多协议直连 AI 网关' }, { timeout: 10_000 });
  const switcher = await screen.findByRole('button', { name: '切换到英文' });
  expect(document.documentElement.lang).toBe('zh-CN');

  fireEvent.click(switcher);

  expect(await screen.findByRole('heading', { name: 'Multi-protocol direct AI gateway for Claude Code, Cursor, and Codex' })).toBeVisible();
  expect(screen.getByText('One API key natively compatible with OpenAI /v1, Anthropic /v1/messages, and Gemini /v1beta, with gateway-hosted web search, settled-usage billing, and automatic pre-inference hold refunds.')).toBeVisible();
  expect(screen.getByText('One interface for the models you need')).toBeVisible();
  expect(screen.queryByText('JavaScript')).toBeNull();
  expect(localStorage.getItem('ztapi.locale')).toBe('en');
  expect(document.documentElement.lang).toBe('en');
});

it('defaults to Chinese for a first-time visitor without a saved preference', async () => {
  vi.spyOn(window.navigator, 'language', 'get').mockReturnValue('fr-FR');

  await renderWithProviders('/register', false);

  expect(await screen.findByRole('heading', { name: '创建 ZTAPI 账号' })).toBeVisible();
  expect(screen.getByRole('navigation', { name: '公共导航' })).toBeVisible();
  expect(document.documentElement.lang).toBe('zh-CN');
  expect(localStorage.getItem('ztapi.locale')).toBeNull();
});

it('keeps a manually saved ZTAPI language ahead of navigator.language', async () => {
  localStorage.setItem('ztapi.locale', 'zh-CN');
  vi.spyOn(window.navigator, 'language', 'get').mockReturnValue('en-US');

  await renderWithProviders('/login', false);

  expect(await screen.findByRole('heading', { name: '登录 ZTAPI' })).toBeVisible();
  expect(screen.getByRole('navigation', { name: '公共导航' })).toBeVisible();
});

it('uses a compatible saved i18next language when no ZTAPI preference exists', async () => {
  localStorage.setItem('i18nextLng', 'en-US');

  await renderWithProviders('/login', false);

  expect(await screen.findByRole('heading', { name: 'Sign in to ZTAPI' })).toBeVisible();
  expect(screen.getByRole('button', { name: 'Switch to Chinese' })).toBeVisible();
});

it.each([
  ['/docs/api', false, 'API reference'],
  ['/docs/integration', false, 'Integration guide'],
  ['/docs/user-guide', false, 'User guide'],
  ['/docs/faq', false, 'Frequently asked questions'],
  ['/models', false, 'Models and pricing'],
  ['/login', false, 'Sign in to ZTAPI'],
  ['/register', false, 'Create a ZTAPI account'],
  ['/console', true, 'Dashboard'],
  ['/console/keys', true, 'API keys'],
  ['/console/models', true, 'Supported models'],
  ['/console/workbench/text', true, 'Text workbench'],
  ['/console/workbench/image', true, 'Image workbench'],
  ['/console/workbench/video', true, 'Video workbench'],
  ['/console/guide', true, 'Integration guide'],
  ['/console/logs', true, 'Usage logs'],
  ['/console/spending', true, 'Spending alerts'],
  ['/console/wallet', true, 'Add funds'],
])('renders fixed copy in English on %s', async (path, authenticated, heading) => {
  localStorage.setItem('ztapi.locale', 'en');
  await renderWithProviders(path, authenticated);

  expect(await screen.findByRole('heading', { name: heading }, { timeout: 10_000 })).toBeVisible();
}, 15_000);
