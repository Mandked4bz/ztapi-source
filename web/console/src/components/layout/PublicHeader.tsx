import { useEffect, useRef, useState } from 'react';
import { Menu, X } from 'lucide-react';
import { Link } from 'react-router-dom';
import { useAuth } from '../../auth/session';
import { LanguageToggle } from '../../i18n/LanguageToggle';
import { useLocale } from '../../i18n/locale';
import { ThemeToggle } from '../../theme/ThemeToggle';
import './public-header.css';

const links = [
  { label: '模型与价格', to: '/models' },
  { label: 'API 文档', to: '/docs/integration' },
  { label: '客户端', to: '/client', reloadDocument: true },
  { label: '实战案例', to: '/showcase', reloadDocument: true },
  { label: '推广返利', to: '/console/referrals' },
];

export function PublicHeader({ hideAuthActions = false, documentNavigation = false }: { hideAuthActions?: boolean; documentNavigation?: boolean }) {
  const { t } = useLocale();
  const status = useAuth(true)?.status ?? 'unauthenticated';
  const [open, setOpen] = useState(false);
  const [scrolled, setScrolled] = useState(false);
  const progress = useRef<HTMLSpanElement>(null);
  const menuButtonRef = useRef<HTMLButtonElement>(null);

  useEffect(() => {
    const updateScrollState = () => {
      setScrolled(window.scrollY > 16);
      const extent = document.documentElement.scrollHeight - window.innerHeight;
      if (progress.current) progress.current.style.transform = `scaleX(${extent > 0 ? Math.max(0, Math.min(1, window.scrollY / extent)) : 0})`;
    };
    updateScrollState();
    window.addEventListener('scroll', updateScrollState, { passive: true });
    window.addEventListener('resize', updateScrollState);
    const observer = window.ResizeObserver && new ResizeObserver(updateScrollState);
    observer?.observe(document.body);
    return () => {
      observer?.disconnect();
      window.removeEventListener('resize', updateScrollState);
      window.removeEventListener('scroll', updateScrollState);
    };
  }, []);

  useEffect(() => {
    const closeOnEscape = (event: KeyboardEvent) => {
      if (event.key !== 'Escape' || !open) {
        return;
      }

      setOpen(false);
      menuButtonRef.current?.focus();
    };

    window.addEventListener('keydown', closeOnEscape);
    return () => window.removeEventListener('keydown', closeOnEscape);
  }, [open]);

  return (
    <header className="public-header" data-scrolled={scrolled}>
      <span ref={progress} className="public-header__progress" aria-hidden />
      <div className="public-header__inner public-shell">
        <Link className="public-header__brand" to="/" reloadDocument={documentNavigation} aria-label={t('ZTAPI 首页')}>
          <img className="public-header__mark" src={documentNavigation ? '/brand/showcase-20261221/showcase-mark.png' : '/brand/ztapi-mark.png'} alt="" />
          <span>ZTAPI</span>
        </Link>
        <button
          ref={menuButtonRef}
          className="public-header__menu"
          type="button"
          aria-label={open ? t('关闭导航菜单') : t('打开导航菜单')}
          aria-expanded={open}
          aria-controls="public-navigation"
          onClick={() => setOpen((value) => !value)}
        >
          {open ? <X aria-hidden="true" /> : <Menu aria-hidden="true" />}
        </button>
        <div className="public-header__body" id="public-navigation" data-open={open}>
          <nav className="public-header__nav" aria-label={t('公共导航')}>
            {links.map((link) => (
              <Link
                className="public-header__link"
                key={link.label}
                reloadDocument={documentNavigation || link.reloadDocument}
                to={link.to}
                onClick={() => setOpen(false)}
              >
                {t(link.label)}
              </Link>
            ))}
          </nav>
          <div className="public-header__controls">
            <LanguageToggle />
            <ThemeToggle />
            {!hideAuthActions && status !== 'loading' && (
              <div className="public-header__auth">
                {status === 'authenticated' ? (
                  <Link className="public-header__link public-header__link--strong" to="/console" reloadDocument={documentNavigation} onClick={() => setOpen(false)}>
                    {t('进入控制台')}
                  </Link>
                ) : (
                  <>
                    <Link className="public-header__link public-header__link--secondary" to="/login" reloadDocument={documentNavigation} onClick={() => setOpen(false)}>
                      {t('登录')}
                    </Link>
                    <Link className="public-header__link public-header__link--strong" to="/register" reloadDocument={documentNavigation} onClick={() => setOpen(false)}>
                      {t('开始使用')}
                    </Link>
                  </>
                )}
              </div>
            )}
          </div>
        </div>
      </div>
    </header>
  );
}
