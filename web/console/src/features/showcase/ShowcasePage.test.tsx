import { cleanup, fireEvent, render, screen } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';
import { afterEach, beforeAll, describe, expect, it } from 'vitest';
import { LocaleProvider } from '../../i18n/locale';
import { ShowcasePage } from './ShowcasePage';

beforeAll(() => {
  Object.defineProperty(HTMLDialogElement.prototype, 'showModal', { configurable: true, value: function (this: HTMLDialogElement) { this.open = true; } });
  Object.defineProperty(HTMLDialogElement.prototype, 'close', { configurable: true, value: function (this: HTMLDialogElement) { this.open = false; } });
});
afterEach(() => { cleanup(); localStorage.clear(); });

function mount() { return render(<MemoryRouter><LocaleProvider><ShowcasePage /></LocaleProvider></MemoryRouter>); }

describe('ShowcasePage', () => {
  it('lists six actual demo links, filters, and opens the three acts', () => {
    mount();
    expect(screen.getAllByRole('button', { name: /^查看案例/ })).toHaveLength(6);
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
    expect(frame).toHaveAttribute('src', '/brand/showcase-20261221/demo.html?case=ledger&lang=zh');
    fireEvent.click(screen.getByRole('button', { name: '关闭案例' }));
    expect(screen.queryByRole('dialog')).toBeNull();
  });
  it('publishes page-specific metadata and supports English', () => {
    localStorage.setItem('ztapi.locale', 'en');
    mount();
    expect(screen.getByRole('heading', { name: 'The ZTAPI Showcase' })).toBeVisible();
    expect(screen.getByRole('link', { name: 'Showcase' })).toHaveAttribute('href', '/showcase');
    expect(document.querySelector('meta[property="og:image"]')).toHaveAttribute('content', 'https://ztapi.vip/brand/ztapi-showcase-og-20261221.png');
    expect(document.querySelector('meta[name="twitter:card"]')).toHaveAttribute('content', 'summary_large_image');
    expect(document.querySelector('link[rel="canonical"]')).toHaveAttribute('href', 'https://ztapi.vip/showcase');
  });
});
