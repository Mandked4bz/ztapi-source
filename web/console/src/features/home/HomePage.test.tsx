import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import postcss, { type AtRule, type Declaration, type Root, type Rule } from 'postcss';
import { MemoryRouter } from 'react-router-dom';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { HomePage } from './HomePage';

declare const process: { cwd: () => string };

const homeCss = readFileSync(resolve(process.cwd(), 'src/features/home/home.css'), 'utf8');
const homeStyles = postcss.parse(homeCss);

function jsonResponse(body: unknown, status = 200) {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  });
}

function defaultFetch(input: RequestInfo | URL) {
  const url = input.toString();
  if (url.endsWith('/api/status')) {
    return Promise.resolve(jsonResponse({ success: true, data: { quota_per_unit: 250_000, usd_exchange_rate: 7, alipay_topup_cny_per_u: 7, alipay_topup_bonus_divisor: 20 } }));
  }
  if (url.endsWith('/api/pricing')) {
    return Promise.resolve(jsonResponse({
      success: true,
      data: [],
      group_ratio: { default: 1 },
      usable_group: { default: '默认分组' },
      pricing_version: 'homepage-shell-v1',
    }));
  }
  return Promise.resolve(jsonResponse({ success: false }, 500));
}

function renderHomePage(initialEntry = '/') {
  vi.stubGlobal('fetch', vi.fn(defaultFetch));
  return render(
    <MemoryRouter initialEntries={[initialEntry]}>
      <HomePage />
    </MemoryRouter>,
  );
}

function mediaRule(params: string): AtRule {
  const matches = (homeStyles.nodes ?? []).filter(
    (node): node is AtRule => node.type === 'atrule' && node.name === 'media' && node.params === params,
  );
  expect(matches.length).toBeGreaterThan(0);
  return matches[matches.length - 1];
}

function lastDeclaration(root: Root | AtRule, selector: string, property: string) {
  const rules = (root.nodes ?? []).filter(
    (node): node is Rule => node.type === 'rule' && node.selectors.includes(selector),
  );
  const values = rules.flatMap((rule) => (rule.nodes ?? [])
    .filter((node): node is Declaration => node.type === 'decl' && node.prop === property)
    .map((node) => node.value));
  return values.at(-1);
}

afterEach(() => {
  cleanup();
  Reflect.deleteProperty(navigator, 'clipboard');
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
  Object.defineProperty(window, 'scrollY', { configurable: true, value: 0 });
});

describe('ZTAPI public homepage', () => {
  it('uses the anonymous directory and never signals a successful copy before the clipboard resolves', async () => {
    let reject!: (error: Error) => void;
    const writeText = vi.fn(() => new Promise<void>((_, fail) => { reject = fail; }));
    Object.defineProperty(navigator, 'clipboard', { value: { writeText }, configurable: true });
    const { container } = renderHomePage();
    expect(fetch).toHaveBeenCalledWith('/api/pricing', { credentials: 'omit', cache: 'no-store' });
    fireEvent.click(screen.getByRole('button', { name: 'Codex' }));
    const script = container.querySelector('.gateway-terminal code')?.textContent;
    expect(script).toContain('model_provider = "ztapi"');
    fireEvent.click(screen.getByRole('button', { name: '复制 Codex 示例' }));
    expect(writeText).toHaveBeenCalledWith(script);
    expect(screen.queryByText('已复制')).toBeNull();
    reject(new Error('denied'));
    expect(await screen.findByText('复制失败，请手动复制')).toBeVisible();
    expect(screen.queryByText('已复制')).toBeNull();
  });

  it('links to the hands-on showcase from the public homepage', () => {
    renderHomePage();
    expect(screen.getByRole('link', { name: /探索七个可体验的实战案例/ })).toHaveAttribute('href', '/showcase');
  });
  it('shows the global source disclosure beside the pricing proof section after the hero with a public explanation link', () => {
    renderHomePage();
    const hero = screen.getByRole('region', { name: 'ZTAPI' });
    const notice = screen.getByRole('note', { name: '资源来源说明' });
    expect(within(notice).getByText('部分模型使用上游反代资源，并非全部为原厂 API 直连')).toBeVisible();
    expect(within(notice).getByRole('link', { name: '了解资源来源与价格说明' })).toHaveAttribute('href', '/docs/resource-disclosure');
    expect(hero.compareDocumentPosition(notice) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
  });

  it('makes the brand the hero, enables 1-click Base URL copying, and shows real setup examples', async () => {
    let copied = '';
    Object.defineProperty(navigator, 'clipboard', {
      configurable: true,
      value: { writeText: async (text: string) => { copied = text; } },
    });
    renderHomePage();

    const hero = screen.getByRole('region', { name: 'ZTAPI' });
    expect(within(hero).getByRole('heading', { level: 1, name: '面向 Claude Code、Cursor 与 Codex 的多协议直连 AI 网关' })).toBeVisible();
    const heroTitle = hero.querySelector('.gateway-hero__title') as HTMLElement;
    expect(heroTitle).toBeVisible();
    expect(heroTitle).toHaveTextContent('面向 Claude Code、Cursor 与 Codex 的多协议直连 AI 网关');
    expect(hero.querySelector('.gateway-hero__visual')).toHaveAttribute('aria-label', '网关接入示例');
    expect(within(hero).getByRole('group', { name: '路由示意' })).toBeVisible();
    expect(hero.querySelector('pre')).toHaveTextContent('claude --model zt-claude-opus-5.6');
    fireEvent.click(within(hero).getByRole('button', { name: 'Codex' }));
    expect(hero.querySelector('pre')).toHaveTextContent('env_key = "ZTAPI_API_KEY"');
    expect(hero.querySelector('pre')).toHaveTextContent('model_provider = "ztapi"');
    expect(hero.querySelector('pre')).toHaveTextContent('model = "zt-gpt-6.3-astra"');
    expect(within(hero).getByRole('link', { name: '开始使用' })).toHaveAttribute('href', '/register');
    expect(within(hero).getByRole('link', { name: '查看模型价格' })).toHaveAttribute('href', '/models');
    expect(within(hero).getByRole('link', { name: '3 分钟接入文档' })).toHaveAttribute('href', '/docs/integration');
    fireEvent.click(within(hero).getByRole('button', { name: '复制 OpenAI 兼容 Base URL' }));
    await waitFor(() => expect(copied).toBe('https://ztapi.vip/v1'));
    await waitFor(() => expect(within(hero).getByRole('status')).toHaveTextContent('已复制'));
  });

  it('keeps one main landmark and stable public section targets', async () => {
    renderHomePage();

    expect(await screen.findAllByRole('main')).toHaveLength(1);
    expect(screen.getByRole('region', { name: '网关能力' })).toHaveAttribute('id', 'capabilities');
    expect(screen.getByRole('region', { name: '快速接入' })).toHaveAttribute('id', 'quickstart');
    expect(
      screen.getByRole('heading', {
        name: '文本、图片与视频，通过一个账户统一调用',
      }),
    ).toBeVisible();
    expect(document.querySelectorAll('.card .card')).toHaveLength(0);
  });

  it('keeps repository attribution off the marketing homepage', async () => {
    renderHomePage();

    expect(screen.queryByText('Frontend design and development by New API contributors.')).toBeNull();
    expect(screen.queryByRole('link', { name: 'ZTAPI 对应源码' })).toBeNull();
  });

  it('makes the top-up promotion, domestic ticket support, and Telegram support visible before the model catalog', async () => {
    renderHomePage();

    const promotion = screen.getByRole('region', { name: '充值福利' });
    expect(await within(promotion).findByText('充值即赠 5% 使用额度')).toBeVisible();
    expect(within(promotion).getByText('支付宝扫码直充（1 U = ¥7）与 USDT 自动充值同享 5% 额外赠送额度（如充 10 U 实际到账 10.5 U），支付确认后自动入账。')).toBeVisible();
    expect(within(promotion).getByRole('link', { name: '在线工单客服（免翻墙）' })).toHaveAttribute(
      'href',
      '/console/support',
    );
    expect(within(promotion).getByRole('link', { name: '联系 Telegram 客服' })).toHaveAttribute(
      'href',
      'https://t.me/gan66',
    );
    expect(document.body.textContent ?? '').not.toMatch(/微信/);
  });

  it('links every public navigation item to a usable destination', async () => {
    renderHomePage();
    const navigation = await screen.findByRole('navigation', { name: '公共导航' });
    const expected = [
      ['模型与价格', '/models'],
      ['API 文档', '/docs/integration'],
      ['客户端', '/client'],
      ['推广返利', '/console/referrals'],
    ];
    for (const [name, href] of expected) {
      expect(within(navigation).getByRole('link', { name })).toHaveAttribute('href', href);
    }
    const support = within(screen.getByRole('region', { name: '支持与社区' }));
    expect(support.getByRole('link', { name: '工单客服' })).toHaveAttribute('href', '/console/support');
    expect(support.getByRole('link', { name: '用户交流群' })).toHaveAttribute('href', 'https://t.me/ztapivip');
  });

  it('opens the mobile menu and restores focus when Escape closes it', async () => {
    renderHomePage();
    const menu = await screen.findByRole('button', { name: '打开导航菜单' });
    const navigation = document.getElementById('public-navigation');
    menu.focus();
    fireEvent.click(menu);
    expect(navigation).toHaveAttribute('data-open', 'true');
    fireEvent.keyDown(window, { key: 'Escape' });
    expect(navigation).toHaveAttribute('data-open', 'false');
    expect(menu).toHaveFocus();
  });

  it('marks the sticky public header after scrolling', async () => {
    renderHomePage();
    const header = await screen.findByRole('banner');
    expect(header).toHaveAttribute('data-scrolled', 'false');
    Object.defineProperty(window, 'scrollY', { configurable: true, value: 20 });
    fireEvent.scroll(window);
    expect(header).toHaveAttribute('data-scrolled', 'true');
  });

  it('keeps the homepage focused on next actions and moves code examples to docs', () => {
    renderHomePage();

    const quickstart = screen.getByRole('region', { name: '快速接入' });
    expect(within(quickstart).getByRole('heading', { name: '一个接口，快速接入你需要的模型' })).toBeVisible();
    expect(within(quickstart).getByRole('heading', { name: '注册、改一行配置、开始调用' })).toBeVisible();
    expect(within(quickstart).getByRole('link', { name: '查看集成指南' })).toHaveAttribute(
      'href',
      '/docs/integration',
    );
    expect(within(quickstart).getByRole('link', { name: /查看模型目录/ })).toHaveAttribute('href', '/models');
    expect(within(quickstart).getByRole('link', { name: /创建 API Key/ })).toHaveAttribute('href', '/register');
    expect(within(quickstart).getByRole('link', { name: /查看使用日志/ })).toHaveAttribute('href', '/register');
    expect(within(quickstart).getByRole('link', { name: /在线测试/ })).toHaveAttribute('href', '/register');
    expect(within(quickstart).getByRole('link', { name: /Codex 一键启动脚本/ })).toHaveAttribute('href', '/docs/codex#quick-launch');
    expect(screen.queryByRole('button', { name: '复制代码' })).toBeNull();
    expect(screen.queryByText(/import OpenAI/)).toBeNull();
  });

  it('has explicit mobile and reduced-motion contracts', () => {
    const mobile = mediaRule('(max-width: 760px)');
    const narrow = mediaRule('(max-width: 420px)');
    const reduced = mediaRule('(prefers-reduced-motion: reduce)');
    expect(lastDeclaration(homeStyles, '.gateway-hero', 'display')).toBe('grid');
    expect(lastDeclaration(homeStyles, '.gateway-hero__visual', 'min-width')).toBe('0');
    expect(lastDeclaration(mobile, '.gateway-hero', 'min-height')).toBe('auto');
    expect(lastDeclaration(narrow, '.gateway-hero h1.gateway-hero__title', 'font-size')).toBe('32px');
    expect(lastDeclaration(narrow, '.gateway-hero__actions', 'flex-direction')).toBe('column');
    expect(lastDeclaration(homeStyles, '.principles-band__heading h2', 'white-space')).toBe('nowrap');
    expect(lastDeclaration(mobile, '.principles-band__heading h2', 'white-space')).toBe('normal');
    expect(lastDeclaration(reduced, '.model-proof__skeleton', 'animation')).toBe('none');
    const motion = readFileSync(resolve(process.cwd(), 'src/brand/tokens.css'), 'utf8');
    expect(motion).toMatch(/\[data-motion="pause"\][^}]*animation-play-state:paused !important/);
    expect(motion).not.toMatch(/prefers-reduced-motion:\s*reduce[^}]*animation-duration:\s*0\.01ms/);
  });

  it('does not ship the retired Three.js hero dependency from homepage code', () => {
    const source = readFileSync(resolve(process.cwd(), 'src/features/home/HomePage.tsx'), 'utf8');
    expect(source).not.toContain('HeroScene');
    expect(source).not.toContain("from 'three'");
    expect(homeCss).not.toContain('.hero-scene');
    expect(homeCss).not.toContain('ztapi-hero-infrastructure.webp');
  });

  it('keeps gateway motion playing on OS reduced-motion hosts while pausing when offscreen', async () => {
    const observerCallbacks: Array<(entries: Array<{ isIntersecting: boolean }>) => void> = [];
    vi.stubGlobal('matchMedia', vi.fn().mockReturnValue({
      matches: true,
      addEventListener: vi.fn(),
      removeEventListener: vi.fn(),
    }));
    vi.stubGlobal('IntersectionObserver', class {
      private readonly cb: (entries: Array<{ isIntersecting: boolean }>) => void;
      constructor(cb: (entries: Array<{ isIntersecting: boolean }>) => void) {
        this.cb = cb;
        observerCallbacks.push(cb);
      }
      observe() {
        this.cb([{ isIntersecting: true }]);
      }
      disconnect() {}
    });

    const { container } = renderHomePage('/');
    const motionConsole = container.querySelector('.gateway-console');
    expect(motionConsole).toHaveAttribute('data-motion', 'play');

    act(() => {
      for (const cb of observerCallbacks) {
        cb([{ isIntersecting: false }]);
      }
    });
    await waitFor(() => expect(motionConsole).toHaveAttribute('data-motion', 'pause'));
  });
});
