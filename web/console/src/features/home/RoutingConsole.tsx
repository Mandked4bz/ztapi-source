import { useState } from 'react';
import { Terminal, Pause, Play } from 'lucide-react';
import type { RuntimeStatus } from '../../api/contracts';
import { RoutingCore } from '../../components/RoutingCore';
import { CopyAction } from '../../components/CopyAction';
import { GatewayMotion } from '../../components/GatewayMotion';
import { useLocale } from '../../i18n/locale';
import { claudeCodePosixExampleFor } from '../guide/claude-example';
import { codexConfig, codexRootNotice } from '../guide/codex-setup';

function pickHeroModel(models: string[], preferred: string, fallback: string) {
  if (models.length === 0 || models.includes(preferred)) return preferred;
  return models.includes(fallback) ? fallback : preferred;
}

export function RoutingConsole({ models }: { models: string[] }) {
  const { t } = useLocale();
  const claudeModel = pickHeroModel(models, 'zt-claude-opus-5.6', 'zt-claude-sonnet-5');
  const codexModel = pickHeroModel(models, 'zt-gpt-6.3-astra', 'zt-gpt-6.2-sol');
  const samples = [
    ['Claude Code', 'Bash', claudeCodePosixExampleFor(claudeModel)],
    ['Codex', 'config.toml', codexConfig(codexModel, t(codexRootNotice))],
    ['Cursor', 'OpenAI Base URL', 'https://ztapi.vip/v1'],
    ['cURL', 'Bash', 'curl https://ztapi.vip/v1/models -H "Authorization: Bearer ${ZTAPI_API_KEY}"'],
  ];
  const [index, select] = useState(0);
  const [client, file, code] = samples[index];
  return <GatewayMotion className="q-hud gateway-console">
    <span className="q-beam" aria-hidden />
    <RoutingCore models={models} />
    <div className="gateway-examples" role="group" aria-label={t('客户端配置')}>
      {samples.map(([title], i) => <button type="button" key={title} aria-pressed={i === index} onClick={() => select(i)}>{title}</button>)}
    </div>
    <div className="gateway-terminal">
      <div><Terminal aria-hidden size={16} /><span>{file}</span>
        <CopyAction key={client} value={code} label={t('复制 {{name}} 示例', { name: client })} text={t('复制')} />
      </div>
      <pre key={client} tabIndex={0}><code>{code}</code></pre>
    </div>
  </GatewayMotion>;
}

export function CatalogStrip({ models, status }: { models: string[]; status?: RuntimeStatus }) {
  const { t } = useLocale();
  const [paused, pause] = useState(false);
  const rate = status?.alipay_topup_cny_per_u;
  return <GatewayMotion className="directory-strip public-shell">
    <div className="directory-stats">
      <span>{models.length ? t('公开模型 {{count}} 款', { count: models.length }) : t('公开模型目录')}</span>
      <span>{t('四大原生协议')}</span>
      {rate !== undefined && <span>{t('支付宝 1 U = ¥{{rate}}', { rate })}</span>}
      {rate !== undefined && status?.alipay_topup_bonus_divisor === 20 && <span>{t('支付宝与 USDT 充值 +5%')}</span>}
    </div>
    {models.length > 0 && <div className="directory-tape" data-paused={paused}>
      <div className="directory-window">
        <div className="directory-roll" style={{ animationDuration: `${Math.max(28, Math.round(models.length * 1.15))}s` }}>
          {[0, 1].map(loop => <div key={loop} aria-hidden={loop === 1}>{models.map(id => <code key={id}>{id}</code>)}</div>)}
        </div>
      </div>
      <button type="button" onClick={() => pause(!paused)} aria-label={t(paused ? '继续滚动' : '暂停滚动')}>
        {paused ? <Play size={15} aria-hidden /> : <Pause size={15} aria-hidden />}
      </button>
    </div>}
  </GatewayMotion>;
}
