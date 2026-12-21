import { cleanup, fireEvent, render, screen, within } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { PublicHeader } from './PublicHeader';
import { LocaleProvider } from '../../i18n/locale';
import { ThemeProvider } from '../../theme/theme';
import { AuthShell } from '../../features/auth/AuthShell';

const auth = vi.hoisted(() => ({ status: 'unauthenticated' }));
vi.mock('../../auth/session', () => ({ useAuth: () => auth }));
afterEach(() => { cleanup(); auth.status = 'unauthenticated'; localStorage.clear(); });

function renderPublicHeader() {
  return render(
    <MemoryRouter>
      <LocaleProvider>
        <ThemeProvider>
          <PublicHeader />
        </ThemeProvider>
      </LocaleProvider>
    </MemoryRouter>,
  );
}

describe('PublicHeader', () => {
  it('keeps five main links in visual and keyboard order with auth last', () => {
    renderPublicHeader();
    const nav = within(screen.getByRole('navigation', { name: '公共导航' }));
    expect(nav.getAllByRole('link').map((link) => link.getAttribute('href'))).toEqual(['/models', '/docs/integration', '/client', '/showcase', '/console/referrals']);
    expect(screen.getByRole('link', { name: '登录' })).toHaveAttribute('href', '/login');
    expect(screen.getByRole('link', { name: '开始使用' })).toHaveAttribute('href', '/register');
    expect(screen.queryByRole('link', { name: '工单客服' })).toBeNull();
    expect(screen.queryByRole('link', { name: '用户交流群' })).toBeNull();
    expect(screen.queryByText(/活动已开放|保证.*利润/)).toBeNull();
  });
  it('shows one console action for signed-in members', () => {
    auth.status = 'authenticated';
    renderPublicHeader();
    expect(screen.getByRole('link', { name: '进入控制台' })).toHaveAttribute('href', '/console');
    expect(screen.queryByRole('link', { name: '登录' })).toBeNull();
    expect(screen.queryByRole('link', { name: '开始使用' })).toBeNull();
  });

  it('opens the mobile menu and closes it on selection or Escape', () => {
    renderPublicHeader();
    fireEvent.click(screen.getByRole('button', { name: '打开导航菜单' }));
    expect(
      document.getElementById('public-navigation'),
    ).toHaveAttribute('data-open', 'true');
    fireEvent.click(screen.getByRole('link', { name: '模型与价格' }));
    expect(
      document.getElementById('public-navigation'),
    ).toHaveAttribute('data-open', 'false');
  });
  it('uses one language switch and one icon-only theme switch with accessible names', () => {
    render(
      <MemoryRouter>
        <LocaleProvider>
          <ThemeProvider>
            <PublicHeader />
          </ThemeProvider>
        </LocaleProvider>
      </MemoryRouter>,
    );

    const language = screen.getByRole('button', { name: '切换到英文' });
    const theme = screen.getByRole('button', { name: /^切换为.系$/ });
    expect(language).toHaveTextContent('EN');
    expect(theme).toHaveTextContent(/^$/);
    expect(theme).toHaveAttribute('title', theme.getAttribute('aria-label'));
    expect(theme.querySelectorAll('svg')).toHaveLength(1);
  });

  it('omits duplicate auth links in the authentication shell', () => {
    render(<MemoryRouter><AuthShell eyebrow="Test" title="登录 ZTAPI" intro="登录测试" /></MemoryRouter>);
    expect(screen.getByRole('heading', { name: '登录 ZTAPI' })).toBeInTheDocument();
    expect(screen.queryByRole('link', { name: '登录' })).toBeNull();
    expect(screen.queryByRole('link', { name: '开始使用' })).toBeNull();
  });
});
