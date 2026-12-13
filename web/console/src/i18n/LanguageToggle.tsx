import { useLocale } from './locale';

export function LanguageToggle() {
  const { locale, setLocale, t } = useLocale();
  const next = locale === 'zh-CN' ? 'en' : 'zh-CN';
  const label = t(next === 'en' ? '切换到英文' : '切换到中文');

  return (
    <button className="language-toggle compact-toggle" type="button" aria-label={label} title={label} onClick={() => setLocale(next)}>
      {next === 'en' ? 'EN' : '中'}
    </button>
  );
}
