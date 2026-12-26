import { useId } from 'react';
import { CodeXml, Terminal, MousePointer2, Monitor } from 'lucide-react';
import { useLocale } from '../i18n/locale';
import './routing-core.css';

const clients = ['Claude Code', 'Codex CLI', 'Cursor', 'ZTAPI Workbench'];
const icons = [Terminal, CodeXml, MousePointer2, Monitor];
const preferred = ['zt-claude-opus-5.6', 'zt-gpt-6.3-astra', 'zt-kimi-k3', 'zt-deepseek-v4-pro'];

export function RoutingCore({ models }: { models: string[] }) {
  const { t } = useLocale();
  const gradient = useId();
  const choices = [...new Set([...preferred.filter(id => models.includes(id)), ...models])].slice(0, 4);
  const protocols = ['Messages', 'Responses', 'Chat', 'Gemini'];
  return <div className="routing-core" role="group" aria-label={t('路由示意')}>
    <div className="routing-caption">
      <span>{t('路由示意')}</span>
      <strong>{models.length ? t('在售 {{count}} 款', { count: models.length }) : t('多协议接入')}</strong>
    </div>
    <div className="routing-map">
      <div className="routing-names">{clients.map((name, index) => {
        const Icon = icons[index];
        return <span key={name}><Icon aria-hidden size={15} />{name}</span>;
      })}</div>
      <div className="routing-wires" aria-hidden>
        <svg viewBox="0 0 220 180" preserveAspectRatio="none">
          <defs><linearGradient id={gradient}>
            <stop stopColor="var(--cyan)" /><stop offset=".48" stopColor="var(--brand)" /><stop offset="1" stopColor="var(--violet)" />
          </linearGradient></defs>
          {[22.5,67.5,112.5,157.5].map((y, i) => <g key={y} stroke={`url(#${gradient})`} fill="none">
            <path className="routing-wire-base" id={`${gradient}-wire-${i}`} d={`M0 ${y} C55 ${y} 42 90 110 90 S165 ${y} 220 ${y}`} pathLength="100" />
            <use className="routing-wire-pulse" href={`#${gradient}-wire-${i}`} strokeWidth="2.6" strokeLinecap="round" strokeDasharray="14 86" style={{ animationDelay: `-${i * 0.6}s` }} />
          </g>)}
        </svg>
      </div>
      <div className="routing-hub">
        <svg viewBox="0 0 104 104" aria-hidden>
          <circle cx="52" cy="52" r="50" strokeDasharray="57 13 4 5" />
          <circle cx="52" cy="52" r="44" strokeDasharray="3 5 25 12" />
          <path d="M52 11 88 31 88 73 52 93 16 73 16 31Z" />
        </svg>
        <b>ZT</b><span>GATEWAY</span>
      </div>
      <div className="routing-names routing-destinations">{(choices.length ? choices : protocols).map(name =>
        <span key={name} title={name}>{name.replace(/^zt-/, '').replace(/^gpt-/, 'GPT-').replace(/^deepseek-/, 'DeepSeek-').replaceAll('-', ' ')}</span>)}</div>
    </div>
  </div>;
}
