import { useEffect, useRef, useState } from 'react';
import {
  ArrowRight,
  Check,
  CircleDollarSign,
  Copy,
  Gift,
  Headset,
  ListTree,
  Route,
  Send,
} from 'lucide-react';
import { Link, useLocation } from 'react-router-dom';
import { PublicHeader } from '../../components/layout/PublicHeader';
import type { RuntimeStatus } from '../../api/contracts';
import { ResourceDisclosureNotice } from '../../components/ResourceDisclosureNotice';
import { copyTextToClipboard } from '../../utils/clipboard';
import { usePublicPageMeta } from '../../utils/pageMeta';
import { GatewayStatusRail } from './GatewayStatusRail';
import { PublicModelProof } from './PublicModelProof';
import { useLocale } from '../../i18n/locale';
import { GettingStartedPaths } from './GettingStartedPaths';
import { DashboardPreview } from './DashboardPreview';
import './home.css';

const gatewayEndpoints = [
  {
    id: 'openai',
    client: 'OpenAI / Cursor / Cherry',
    url: 'https://ztapi.vip/v1',
    copyLabel: '复制 OpenAI 兼容 Base URL',
  },
  {
    id: 'anthropic',
    client: 'Claude Code / Anthropic',
    url: 'https://ztapi.vip',
    copyLabel: '复制 Anthropic 原生地址',
  },
] as const;

export function HomePage() {
  const { t } = useLocale();
  const { hash } = useLocation();
  const [copiedId, setCopiedId] = useState<string | null>(null);
  const [copyError, setCopyError] = useState(false);
  const [runtimeStatus, setRuntimeStatus] = useState<RuntimeStatus>();
  const resetTimerRef = useRef<number | null>(null);

  usePublicPageMeta({
    title: t('ZTAPI — Claude Code、Cursor、Codex 多协议直连 AI 网关'),
    description: t('一套 API Key 直连 Claude Code、Cursor 与 Codex，原生兼容 OpenAI /v1、Anthropic /v1/messages、Responses 与 Gemini /v1beta，配套免费 ZTAPI 桌面工作台，按实际结算用量透明计费。全场充值即赠 5% 额度 · 支持支付宝扫码直充（1 U = ¥7）与 USDT。'),
    canonicalPath: '/',
  });

  useEffect(() => {
    return () => {
      if (resetTimerRef.current !== null) {
        window.clearTimeout(resetTimerRef.current);
      }
    };
  }, []);

  useEffect(() => {
    if (!hash) {
      return;
    }

    const target = document.getElementById(hash.slice(1));
    target?.scrollIntoView({ block: 'start' });
  }, [hash]);

  async function handleCopyEndpoint(id: string, url: string) {
    if (resetTimerRef.current !== null) {
      window.clearTimeout(resetTimerRef.current);
    }
    try {
      await copyTextToClipboard(url);
      setCopyError(false);
      setCopiedId(id);
      resetTimerRef.current = window.setTimeout(() => setCopiedId(null), 2200);
    } catch {
      setCopiedId(null);
      setCopyError(true);
      resetTimerRef.current = window.setTimeout(() => setCopyError(false), 2600);
    }
  }

  return (
    <div className="public-home">
      <PublicHeader />
      <main>
        <section className="gateway-hero" aria-label={t('ZTAPI')}>
          <div className="gateway-hero__content public-shell">
            <div className="gateway-hero__copy">
              <p className="gateway-hero__eyebrow">OPENAI · ANTHROPIC · GEMINI · RESPONSES</p>
              <h1 id="gateway-hero-title" className="gateway-hero__title">
                {t('面向 Claude Code、Cursor 与 Codex 的多协议直连 AI 网关')}
              </h1>
            </div>
            <p className="gateway-hero__summary">
              {t('一套 API Key 原生兼容 OpenAI /v1、Anthropic /v1/messages 与 Gemini /v1beta 协议，支持网关托管联网搜索、按实际结算用量计费与推理前异常自动退还预占。')}
            </p>
            <div className="gateway-hero__endpoints" role="group" aria-label={t('网关接入地址')}>
              {gatewayEndpoints.map((endpoint) => {
                const copied = copiedId === endpoint.id;
                return (
                  <div className="gateway-endpoint-pill" key={endpoint.id}>
                    <span className="gateway-endpoint-pill__label">{endpoint.client}</span>
                    <code>{endpoint.url}</code>
                    <button
                      type="button"
                      className="button-link--secondary gateway-endpoint-pill__copy"
                      onClick={() => void handleCopyEndpoint(endpoint.id, endpoint.url)}
                      aria-label={t(endpoint.copyLabel)}
                      title={t(endpoint.copyLabel)}
                    >
                      {copied ? <Check aria-hidden="true" size={15} /> : <Copy aria-hidden="true" size={15} />}
                      <span>{copied ? t('已复制') : t('复制地址')}</span>
                    </button>
                  </div>
                );
              })}
              <span className="sr-only" role="status">
                {copiedId ? t('已复制') : copyError ? t('复制失败，请手动复制') : ''}
              </span>
            </div>
            <div className="gateway-hero__actions">
              <Link className="button-link button-link--primary" to="/register">
                {t('开始使用')}
                <ArrowRight aria-hidden="true" size={18} />
              </Link>
              <Link className="button-link button-link--secondary" to="/models">
                {t('查看模型价格')}
              </Link>
              <Link className="button-link button-link--secondary" to="/docs/integration">
                {t('3 分钟接入文档')}
              </Link>
            </div>
            <div className="gateway-hero__proofs" aria-label={t('平台特点')}>
              <span><b>01</b>{t('多协议原生兼容')}</span>
              <span><b>02</b>{t('推理前拒绝自动退费')}</span>
              <span><b>03</b>{t('免翻墙站内工单诊断')}</span>
            </div>
          </div>
          <div className="gateway-hero__visual" aria-label={t('ZTAPI 用户台预览')}>
            <DashboardPreview />
          </div>
        </section>
        <div className="public-shell gateway-showcase-link">
          <Link to="/showcase" reloadDocument>
            <span><b>{t('实战案例')}</b> · {t('不知道 AI 能帮你做什么？探索七个可体验的实战案例')}</span>
            <ArrowRight aria-hidden="true" size={18} />
          </Link>
        </div>
        <GatewayStatusRail />
        <section className="topup-promotion" aria-label={t('充值福利')}>
          <div className="topup-promotion__inner public-shell">
            <Gift aria-hidden="true" size={28} />
            <div>
              <p className="section-kicker">{t('充值与售后保障')}</p>
              {runtimeStatus?.alipay_topup_cny_per_u !== undefined && runtimeStatus.alipay_topup_bonus_divisor === 20 ? <>
                <h2>{t('充值即赠 5% 使用额度')}</h2>
                <p>{t('支付宝扫码直充（1 U = ¥{{rate}}）与 USDT 自动充值同享 5% 额外赠送额度（如充 10 U 实际到账 10.5 U），支付确认后自动入账。', { rate: runtimeStatus.alipay_topup_cny_per_u })}</p>
              </> : <>
                <h2>{t('USDT 充值即赠 5% 使用额度')}</h2>
                <p>{t('USDT 自动充值即赠 5% 可用额度（如充 10 U 到账 10.5 U），链上确认自动入账')}</p>
                {runtimeStatus?.alipay_topup_cny_per_u !== undefined && <p>{t('支持支付宝扫码直充（1 U = ¥{{rate}}），支付确认后即时到账。', { rate: runtimeStatus.alipay_topup_cny_per_u })}</p>}
              </>}
            </div>
            <div className="topup-promotion__actions">
              <Link className="button-link button-link--primary" to="/register">
                {t('立即开始')}
                <ArrowRight aria-hidden="true" size={18} />
              </Link>
              <Link className="button-link button-link--support" to="/console/support">
                <Headset aria-hidden="true" size={17} />
                {t('在线工单客服（免翻墙）')}
              </Link>
              <a
                className="button-link button-link--support"
                href="https://t.me/gan66"
                target="_blank"
                rel="noreferrer"
              >
                <Send aria-hidden="true" size={17} />
                {t('联系 Telegram 客服')}
              </a>
            </div>
          </div>
        </section>
        <div className="home-disclosure-wrap">
          <ResourceDisclosureNotice />
        </div>
        <PublicModelProof onRuntimeStatus={setRuntimeStatus} />
        <GettingStartedPaths />
        <section className="principles-band" aria-labelledby="principles-title">
          <div className="public-shell">
            <div className="principles-band__heading">
              <p className="section-kicker">{t('网关能力')}</p>
              <h2 id="principles-title">{t('每一次调用都清晰、可控、可追踪')}</h2>
            </div>
            <div className="principles-grid">
              <article>
                <CircleDollarSign aria-hidden="true" />
                <h3>{t('透明结算与异常免扣')}</h3>
                <p>{t('按上游实际结算用量计费；推理尚未开始即被上游拒绝（如 4xx / 503）时自动释放预占额度。')}</p>
              </article>
              <article>
                <Route aria-hidden="true" />
                <h3>{t('多协议原生直通')}</h3>
                <p>{t('同时支持 Chat Completions、Responses、Anthropic Messages 与 Gemini 接口，无需额外部署协议转换器。')}</p>
              </article>
              <article>
                <ListTree aria-hidden="true" />
                <h3>{t('请求级日志与工单核查')}</h3>
                <p>{t('每次调用生成唯一请求编号，控制台实时核对 Token 明细，支持免翻墙提交工单快速定位。')}</p>
              </article>
            </div>
          </div>
        </section>
        <section className="public-cta" aria-label={t('开始使用 ZTAPI')}>
          <div className="public-shell">
            <div>
              <p className="section-kicker">{t('从今天开始')}</p>
              <h2>{t('用一个统一接口，让模型选择更自由')}</h2>
            </div>
            <div className="public-cta__actions">
              <Link className="button-link button-link--primary" to="/register">
                {t('创建账号')}
                <ArrowRight aria-hidden="true" size={18} />
              </Link>
              <Link className="button-link button-link--secondary" to="/models">
                {t('模型与价格')}
              </Link>
            </div>
          </div>
        </section>
      </main>
      <footer className="public-footer">
        <div className="public-footer__inner public-shell">
          <span className="public-footer__brand">ZTAPI</span>
          <span>{t('统一模型 API')}</span>
          <nav className="public-footer__links" aria-label={t('页脚导航')}>
            <Link to="/models">{t('模型与价格')}</Link>
            <Link to="/docs/integration">{t('集成指南')}</Link>
            <Link to="/docs/resource-disclosure">{t('资源来源与价格说明')}</Link>
          </nav>
          <section className="public-footer__support" aria-labelledby="footer-support-heading">
            <h2 id="footer-support-heading">{t('支持与社区')}</h2>
            <div className="public-footer__links">
              <Link to="/console/support">{t('工单客服')}</Link>
              <a href="https://t.me/ztapivip" target="_blank" rel="noopener noreferrer">{t('用户交流群')}</a>
            </div>
          </section>
        </div>
      </footer>
    </div>
  );
}
