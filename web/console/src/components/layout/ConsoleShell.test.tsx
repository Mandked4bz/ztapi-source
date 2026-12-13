import { cleanup, fireEvent, render, screen, within } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { LocaleProvider } from '../../i18n/locale';
import { ConsoleShell } from './ConsoleShell';

vi.mock('../../auth/session', () => ({
  useAuth: () => ({
    user: { username: 'alice' },
    logout: vi.fn(),
  }),
}));

afterEach(cleanup);

describe('ConsoleShell navigation', () => {
  it('separates console navigation from the workbench mode', () => {
    render(<MemoryRouter><ConsoleShell /></MemoryRouter>);

    const workspaceGroup = screen.getByRole('group', { name: '控制台' });
    const accountGroup = screen.getByRole('group', { name: '账户与数据' });
    expect(within(workspaceGroup).getByRole('link', { name: '看板' })).toHaveAttribute('href', '/console');
    expect(within(workspaceGroup).getByRole('link', { name: '模型市场' })).toHaveAttribute('href', '/console/models');
    expect(within(workspaceGroup).getByRole('link', { name: 'API 文档' })).toHaveAttribute('href', '/console/guide');
    expect(within(accountGroup).getByRole('link', { name: 'API Key' })).toHaveAttribute('href', '/console/keys');
    expect(within(accountGroup).getByRole('link', { name: '用量日志' })).toHaveAttribute('href', '/console/logs');
    const spending = within(accountGroup).getByRole('link', { name: '消费预警' });
    expect(spending).toHaveAttribute('href', '/console/spending');
    expect(within(accountGroup).getAllByRole('link').map((link) => link.getAttribute('href'))).toEqual([
      '/console/keys', '/console/logs', '/console/spending', '/console/wallet', '/console/referrals', '/console/account', '/console/support',
    ]);
    expect(within(accountGroup).getByRole('link', { name: '账单充值' })).toHaveAttribute('href', '/console/wallet');
    expect(within(accountGroup).getByRole('link', { name: '推广返利' })).toHaveAttribute('href', '/console/referrals');
    expect(within(accountGroup).getByRole('link', { name: '账号设置' })).toHaveAttribute('href', '/console/account');
    expect(within(accountGroup).getByRole('link', { name: '平台客服' })).toHaveAttribute('href', '/console/support');
    const productMode = screen.getByRole('group', { name: '产品模式' });
    expect(within(productMode).getByRole('link', { name: '控制台' })).toHaveAttribute('href', '/console');
    expect(within(productMode).getByRole('link', { name: '工作台' })).toHaveAttribute('href', '/console/workbench/text');
    expect(screen.getByRole('button', { name: '切换到英文' })).toBeInTheDocument();
    expect(screen.getByRole('button', { name: '切换为亮系' })).toBeInTheDocument();
  });

  it('opens the separate desktop download page through document navigation', () => {
    render(<MemoryRouter initialEntries={['/console']}><LocaleProvider><ConsoleShell /></LocaleProvider></MemoryRouter>);
    const workspaceGroup = screen.getByRole('group', { name: '控制台' });
    const download = within(workspaceGroup).getByRole('link', { name: '客户端下载' });
    expect(download).toHaveAttribute('href', '/client');

    const observeNavigation = vi.fn((event: MouseEvent) => {
      expect(event.defaultPrevented).toBe(false);
      event.preventDefault();
    });
    document.addEventListener('click', observeNavigation, { once: true });
    fireEvent.click(download);
    expect(observeNavigation).toHaveBeenCalledOnce();
  });
});
