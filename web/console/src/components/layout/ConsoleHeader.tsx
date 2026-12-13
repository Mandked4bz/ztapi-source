import { LogOut } from 'lucide-react';
import { NavLink, useLocation, useNavigate } from 'react-router-dom';
import { useAuth } from '../../auth/session';
import { LanguageToggle } from '../../i18n/LanguageToggle';
import { useLocale } from '../../i18n/locale';
import { ThemeToggle } from '../../theme/ThemeToggle';
import { SpendingBell } from '../../features/spending/SpendingBell';
import { isWorkbenchDestination } from '../../features/auth/return-to';

export function ConsoleHeader() {
  const navigate = useNavigate();
  const { pathname } = useLocation();
  const inWorkbench = isWorkbenchDestination(pathname);
  const { user, logout } = useAuth();
  const { t } = useLocale();

  async function handleLogout() {
    await logout();
    navigate('/login', { replace: true });
  }

  return (
    <header className="console-header console-header--spending">
      <div className="console-mode-switch" role="group" aria-label={t('产品模式')}>
        <NavLink
          className={({ isActive }) => isActive ? 'console-mode-switch__link is-active' : 'console-mode-switch__link'}
          end
          to="/console"
          reloadDocument={inWorkbench}
        >
          {t('控制台')}
        </NavLink>
        <NavLink
          className={({ isActive }) => isActive ? 'console-mode-switch__link is-active' : 'console-mode-switch__link'}
          to="/console/workbench/text"
          reloadDocument={!inWorkbench}
        >
          {t('工作台')}
        </NavLink>
      </div>
      <LanguageToggle />
      <ThemeToggle />
      <SpendingBell />
      <span className="console-user">
        <span className="console-user__label">{t('当前账号')}</span>
        <strong>{user?.username}</strong>
      </span>
      <button className="console-logout" type="button" onClick={handleLogout}>
        <LogOut size={17} aria-hidden="true" />
        <span>{t('退出登录')}</span>
      </button>
    </header>
  );
}
