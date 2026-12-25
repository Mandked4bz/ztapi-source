import { useEffect, useState, type PropsWithChildren } from 'react';
import { Link, useLocation } from 'react-router-dom';
import { PublicHeader } from '../../components/layout/PublicHeader';
import { useLocale } from '../../i18n/locale';
import { RoutingCore } from '../../components/RoutingCore';
import { CopyAction } from '../../components/CopyAction';
import { GatewayMotion } from '../../components/GatewayMotion';
import { readPublicDirectory } from '../../components/publicDirectory';
import { apiClient } from '../../api/client';
import { parseRuntimeStatus } from '../../api/contracts';
import { consoleReturnTo } from './return-to';
import './auth.css';

type AuthShellProps = PropsWithChildren<{
  eyebrow: string;
  title: string;
  intro: string;
  onPasswordReset?: (enabled: boolean) => void;
}>;

export function AuthShell({
  eyebrow,
  title,
  intro,
  children, onPasswordReset,
}: AuthShellProps) {
  const { t } = useLocale();

  const { pathname, search } = useLocation();
  const [models, setModels] = useState<string[]>([]);
  const [rate, setRate] = useState<number>();
  const auth = pathname === '/login' || pathname === '/register';
  const query = new URLSearchParams(search);
  const next = new URLSearchParams();
  if (query.has('redirect')) next.set('redirect', consoleReturnTo(search));
  if (query.has('invite')) next.set('invite', query.get('invite')!);
  useEffect(() => {
    if (!auth) return;
    let active = true;
    void readPublicDirectory().then(data => {
      if (active) setModels(data.models.map(model => model.model_name));
    }).catch(() => undefined);
    void apiClient.get<unknown>('/status').then(data => {
      if (!active) return;
      onPasswordReset?.((data as { password_reset_enabled?: unknown })?.password_reset_enabled === true);
      const status = parseRuntimeStatus(data);
      if (status.alipay_topup_bonus_divisor === 20) setRate(status.alipay_topup_cny_per_u);
    }).catch(() => undefined);
    return () => { active = false; };
  }, [auth, onPasswordReset]);

  return (
    <div className="auth-page">
      <PublicHeader hideAuthActions />
      <GatewayMotion className="auth-shell">
      <aside className="auth-context" aria-label={t('ZTAPI 网关信息')}>
        <Link className="auth-context__brand" to="/" aria-label={t('ZTAPI 首页')}>
          <img src="/brand/ztapi-mark.png" alt="" width="32" height="32" />
          <span>ZTAPI</span>
        </Link>
        <div className="auth-context__message">
          <p>UNIFIED MODEL GATEWAY</p>
          <h2>
            <span className="auth-context__headline-line">{t('一个接口，')}</span>
            <span className="auth-context__headline-line">{t('连接模型与业务。')}</span>
          </h2>
        </div>
        <RoutingCore models={models} />
        <ul className="auth-context__facts">
          <li>{t('网页控制台与桌面工作台共用一个账户')}</li>
          {rate !== undefined && <li>{t('支付宝扫码（1 U = ¥{{rate}}）与 USDT 自动充值均赠 5%', { rate })}</li>}
        </ul>
        <div className="auth-endpoint"><code>https://ztapi.vip/v1</code><CopyAction label={t('复制 OpenAI 兼容 Base URL')} value="https://ztapi.vip/v1" /></div>
      </aside>
      <main className="auth-workspace">
        <Link className="auth-home-link" to="/">
          {t('返回首页')}
        </Link>
        <section className="auth-form-panel q-hud" aria-labelledby="auth-heading">
          <span className="q-beam" aria-hidden />
          {auth ? <nav className="auth-tabs" aria-label={t('账号入口')}>
            {['/login', '/register'].map(path => <Link key={path}
              aria-current={pathname === path ? 'page' : undefined}
              to={{ pathname: path, search: next.toString() }}>{t(path === '/login' ? '登录' : '注册')}</Link>)}
          </nav> : <p className="auth-kicker">{eyebrow}</p>}
          <h1 id="auth-heading">{title}</h1>
          <p className="auth-intro">{intro}</p>
          {children}
        </section>
      </main>
      </GatewayMotion>
    </div>
  );
}
