import { cleanup, fireEvent, render, screen } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';
import { afterEach, beforeAll, describe, expect, it } from 'vitest';
import { LocaleProvider } from '../../i18n/locale';
import { ShowcasePage } from './ShowcasePage';
import { createHash } from 'node:crypto';
import { sandboxDocument, sandboxScripts } from './sandbox';
import scriptHashes from './sandbox-hashes.json';

beforeAll(() => {
  Object.defineProperty(HTMLDialogElement.prototype, 'showModal', { configurable: true, value: function (this: HTMLDialogElement) { this.open = true; } });
  Object.defineProperty(HTMLDialogElement.prototype, 'close', { configurable: true, value: function (this: HTMLDialogElement) { this.open = false; } });
});
afterEach(() => { cleanup(); localStorage.clear(); });

function mount() { return render(<MemoryRouter><LocaleProvider><ShowcasePage /></LocaleProvider></MemoryRouter>); }

describe('ShowcasePage', () => {
  it('lists eight actual demo links with SUBTRACK featured first, filters, and opens the three acts', () => {
    mount();
    expect(screen.getAllByRole('button', { name: /^查看案例/ })).toHaveLength(8);
    expect(screen.getAllByRole('button', { name: /^查看案例/ })[0]).toHaveAttribute('data-case', 'subtrack');
    expect(screen.getAllByRole('button', { name: /^查看案例/ })[1]).toHaveAttribute('data-case', 'team');
    expect(screen.getByText('ZTAPI WORKBENCH / RC81')).toBeVisible();
    fireEvent.click(screen.getByRole('button', { name: '办公与表格' }));
    expect(screen.getAllByRole('button', { name: /^查看案例/ })).toHaveLength(1);
    fireEvent.click(screen.getByRole('button', { name: '查看案例 LOCAL LEDGER' }));
    expect(screen.getByRole('dialog')).toBeVisible();
    expect(screen.getByRole('heading', { name: /第一幕/ })).toBeVisible();
    expect(screen.getByRole('heading', { name: /第二幕/ })).toBeVisible();
    expect(screen.getByRole('heading', { name: /第三幕/ })).toBeVisible();
    fireEvent.click(screen.getByRole('button', { name: '在线互动试玩' }));
    const frame = screen.getByTitle('LOCAL LEDGER 离线沙盒');
    expect(frame).toHaveAttribute('sandbox', 'allow-scripts allow-downloads');
    expect(frame).not.toHaveAttribute('src');
    expect(frame).toHaveAttribute('srcdoc', sandboxDocument('ledger', 'zh'));
    fireEvent.click(screen.getByRole('button', { name: '关闭案例' }));
    expect(screen.queryByRole('dialog')).toBeNull();
  });
  it('runs the interactive SUBTRACK Opus 5.6 UI + GPT-6.3 Astra relay demo live', () => {
    const url = window.location.href;
    window.history.replaceState(null, '', '/showcase?case=subtrack');
    try {
      render(<MemoryRouter><LocaleProvider><ShowcasePage standalone /></LocaleProvider></MemoryRouter>);
      expect(screen.getByRole('heading', { name: /Opus 5\.6 先画高颜值界面/, level: 2 })).toBeVisible();
      fireEvent.click(screen.getByRole('button', { name: '在线互动试玩' }));
      expect(screen.getByTestId('subtrack-monthly')).toHaveTextContent('¥237');
      expect(screen.getByTestId('subtrack-saved')).toHaveTextContent('¥120');
      fireEvent.click(screen.getByRole('switch', { name: '切换自动续费 腾讯视频 VIP' }));
      expect(screen.getByTestId('subtrack-monthly')).toHaveTextContent('¥207');
      expect(screen.getByTestId('subtrack-saved')).toHaveTextContent('¥480');
      fireEvent.click(screen.getByRole('button', { name: '+ 新增一笔 ¥48 订阅' }));
      expect(screen.getByTestId('subtrack-monthly')).toHaveTextContent('¥255');
    } finally {
      window.history.replaceState(null, '', url);
    }
  });
  it('shows accurate model-role entries and the seventh case in both languages', () => {
    mount();
    expect(screen.getByRole('heading', { name: /一个本地项目/ })).toBeVisible();
    expect(screen.getByText('找第二个模型挑刺互审')).toBeVisible();
    expect(screen.getByText(/单轮内部自动派生/)).toBeVisible();
    fireEvent.click(screen.getByRole('button', { name: '多模型组队' }));
    expect(screen.getAllByRole('button', { name: /^查看案例/ })).toHaveLength(1);
    fireEvent.click(screen.getByRole('button', { name: '查看案例 TEAM RELAY' }));
    expect(screen.getByRole('heading', { name: '单项目三模型异构组队', level: 2 })).toBeVisible();
    expect(screen.getByText(/28 项确定性浏览器状态机检查/)).toBeVisible();
    fireEvent.click(screen.getByRole('button', { name: '在线互动试玩' }));
    expect(screen.getByTitle('TEAM RELAY 离线沙盒')).toHaveAttribute('srcdoc', sandboxDocument('team', 'zh'));
  });
  it('matches the exact CSP hashes and denies external resources and forms', () => {
    expect(scriptHashes).toEqual({
      legacy: 'b1MyfJ0/ZDaJxJe2qVVby0u7TNtQiRY0XrPjBQR4N9c=',
      team: '/AsAZdXN27j2S0/0W2FqTWGPziRJUo/qTVl7MjKg1yg=',
    });
    for (const kind of ['legacy', 'team'] as const) {
      expect(createHash('sha256').update(sandboxScripts[kind]).digest('base64')).toBe(scriptHashes[kind]);
    }
    for (const id of ['neon', 'vector', 'ledger', 'gateway', 'audit', 'studio', 'team']) {
      const html = sandboxDocument(id, 'en');
      expect(html).toContain("connect-src 'none'");
      expect(html).toContain("form-action 'none'");
      expect(html).not.toMatch(/<script\s+src=|<link\b|<iframe\b/i);
      expect(html).not.toMatch(/<img\s+src="(?!data:|blob:)/i);
    }
    expect(() => sandboxDocument('../x', 'zh')).toThrow();
  });
  it('supports a direct standalone team link without the console asset graph', () => {
    const url = window.location.href;
    window.history.replaceState(null, '', '/showcase?case=team');
    try {
      render(<MemoryRouter><LocaleProvider><ShowcasePage standalone /></LocaleProvider></MemoryRouter>);
      expect(screen.getByRole('heading', { name: '单项目三模型异构组队', level: 2 })).toBeVisible();
      expect(screen.getByRole('link', { name: 'ZTAPI 首页' }).querySelector('img')).toHaveAttribute('src', '/brand/showcase-20261221/showcase-mark.png');
      fireEvent.click(screen.getByRole('button', { name: '在线互动试玩' }));
      expect(screen.getByTitle('TEAM RELAY 离线沙盒')).not.toHaveAttribute('src');
    } finally {
      window.history.replaceState(null, '', url);
    }
  });
  it('publishes page-specific metadata and supports English', () => {
    localStorage.setItem('ztapi.locale', 'en');
    mount();
    expect(screen.getByRole('heading', { name: 'The ZTAPI Showcase' })).toBeVisible();
    expect(screen.getByRole('heading', { name: 'One local project. Build your cross-model AI team.' })).toBeVisible();
    expect(screen.getByText('Have a second model review')).toBeVisible();
    expect(screen.getByRole('link', { name: 'Showcase' })).toHaveAttribute('href', '/showcase');
    expect(document.querySelector('meta[property="og:image"]')).toHaveAttribute('content', 'https://ztapi.vip/brand/showcase-20261221/ztapi-showcase-og-s74-2.png');
    expect(document.querySelector('meta[name="twitter:card"]')).toHaveAttribute('content', 'summary_large_image');
    expect(document.querySelector('link[rel="canonical"]')).toHaveAttribute('href', 'https://ztapi.vip/showcase');
  });
});
