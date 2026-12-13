import { Moon, Sun } from 'lucide-react';
import { useLocale } from '../i18n/locale';
import { useTheme } from './theme';

export function ThemeToggle() {
  const { t } = useLocale();
  const { theme, setTheme } = useTheme();
  const next = theme === 'light' ? 'dark' : 'light';
  const Icon = next === 'light' ? Sun : Moon;
  const label = t(next === 'light' ? '切换为亮系' : '切换为暗系');

  return (
    <button className="theme-toggle compact-toggle" type="button" aria-label={label} title={label} onClick={() => setTheme(next)}>
      <Icon size={17} aria-hidden="true" />
    </button>
  );
}
