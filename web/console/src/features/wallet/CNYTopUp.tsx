import { Clock3, CreditCard, ExternalLink, QrCode, RefreshCw, ShieldCheck } from 'lucide-react';
import { QRCodeSVG } from 'qrcode.react';
import { useEffect, useRef, useState, type FormEvent } from 'react';
import { apiClient } from '../../api/client';
import { useLocale } from '../../i18n/locale';
import './cny-topup.css';

export type CNYPaymentMethod = 'alipay' | 'wxpay';
type State = 'pending' | 'paid' | 'refund_pending' | 'refunded';
type Order = {
  order_no: string;
  status: State;
  amount_cny: string;
  credit_u: string;
  principal_u?: string;
  bonus_u?: string;
  cny_per_u: string;
  checkout_url: string;
  checkout_qr?: string;
  method: CNYPaymentMethod;
  created_at: number;
};
export type CNYTopUpConfig = { enabled: true; min_cny: string; max_cny?: string; cny_per_u: string; methods: CNYPaymentMethod[]; bonus_divisor?: number } | { enabled: false };

const ordersPath = '/user/topup/cny/orders';
const centAmount = /^\d{1,8}(\.\d{1,2})?$/;
const methodLabels: Record<CNYPaymentMethod, string> = { alipay: '支付宝', wxpay: '微信支付' };
const statusLabels: Record<State, string> = {
  pending: '等待支付确认', paid: '充值已到账', refund_pending: '退款核对中', refunded: '已原路退款',
};

function safeCheckout(value: string) {
  try {
    const url = new URL(value);
    return url.protocol === 'https:' && !url.username && !url.password ? url.href : null;
  } catch {
    return null;
  }
}

function fen(value: string): bigint | null {
  if (!centAmount.test(value)) return null;
  const [whole, fraction = ''] = value.split('.');
  return BigInt(whole) * 100n + BigInt(fraction.padEnd(2, '0'));
}

function amountText(value: bigint) {
  return `${value / 100n}.${String(value % 100n).padStart(2, '0')}`;
}

function exactRate(value: string) {
  if (!/^\d{1,8}(\.\d{1,8})?$/.test(value)) return null;
  const [whole, fraction = ''] = value.split('.');
  const scale = 10n ** BigInt(fraction.length);
  const units = BigInt(whole) * scale + BigInt(fraction || '0');
  return units > 0n ? { units, scale } : null;
}

function creditPreview(fenValue: bigint, rate: NonNullable<ReturnType<typeof exactRate>>, quotaPerUnit: number | null, bonusEnabled: boolean) {
  if (quotaPerUnit === null || !Number.isSafeInteger(quotaPerUnit) || quotaPerUnit <= 0) return null;
  const perUnit = BigInt(quotaPerUnit);
  const quota = (fenValue * perUnit * rate.scale) / (100n * rate.units);
  const bonus = bonusEnabled ? quota / 20n : 0n;
  if (quota <= 0n || quota + bonus > 2147483647n) return null;
  // Floor each quota bucket first; never estimate the bonus from rounded U.
  const units = (q: bigint) => {
    const micro = q * 1_000_000n / perUnit;
    let fraction = String(micro % 1_000_000n).padStart(6, '0');
    while (fraction.length > 2 && fraction.endsWith('0')) fraction = fraction.slice(0, -1);
    return `${micro / 1_000_000n}.${fraction}`;
  };
  return { total: units(quota + bonus), bonus: units(bonus) };
}

const quickUnits = [2, 5, 10, 20, 50, 100];

export function CNYTopUp({ method, config, historyOnly = false, onBalanceChange, quotaPerUnit = null }: {
  method: CNYPaymentMethod; config: CNYTopUpConfig | null | undefined; historyOnly?: boolean; onBalanceChange: () => void; quotaPerUnit?: number | null;
}) {
  const { t } = useLocale();
  const [orders, setOrders] = useState<Order[]>([]);
  const [amount, setAmount] = useState('');
  const [submitting, setSubmitting] = useState(false);
  const [refreshKey, setRefreshKey] = useState(0);
  const [submitError, setSubmitError] = useState(false);
  const [historyError, setHistoryError] = useState(false);
  const draft = useRef<Partial<Record<CNYPaymentMethod, { amount: string; key: string; orderNo?: string }>>>({});
  const previous = useRef<Order[]>([]);
  const awaitingRecentPayment = orders.some((order) => order.status === 'pending' && order.created_at > Date.now() / 1000 - 1800);

  useEffect(() => {
    if (!config) return;
    let alive = true;
    let busy = false;
    const read = async () => {
      if (busy) return;
      busy = true;
      try {
        const next = await apiClient.get<Order[]>(ordersPath);
        if (!alive || !Array.isArray(next)) return;
        const completed = next.filter((row) => row.status !== 'pending' && previous.current.some((old) => old.order_no === row.order_no && old.status !== row.status));
        if (completed.length > 0) {
          for (const row of completed) {
            if (draft.current[row.method]?.orderNo === row.order_no) delete draft.current[row.method];
          }
          onBalanceChange();
        }
        previous.current = next;
        setOrders(next);
        setHistoryError(false);
      } catch {
        if (alive) setHistoryError(true);
      } finally {
        busy = false;
      }
    };
    void read();
    const timer = awaitingRecentPayment ? window.setInterval(() => void read(), 4_000) : undefined;
    return () => { alive = false; if (timer !== undefined) window.clearInterval(timer); };
  }, [config, onBalanceChange, awaitingRecentPayment, refreshKey]);

  const methodEnabled = !historyOnly && config?.enabled && Array.isArray(config.methods) && config.methods.includes(method);
  const rate = config?.enabled ? exactRate(config.cny_per_u) : null;
  const minFen = config?.enabled ? fen(config.min_cny) : null;
  const maxFen = config?.enabled && config.max_cny ? fen(config.max_cny) : null;
  const validLimit = (value: bigint) => minFen !== null && value > 0n && value >= minFen &&
    (!(config?.enabled && config.max_cny) || (maxFen !== null && value <= maxFen));
  const enteredFen = fen(amount);
  const amountValid = rate !== null && enteredFen !== null && validLimit(enteredFen);
  const bonusEnabled = config?.enabled === true && config.bonus_divisor === 20;
  const preview = amountValid ? creditPreview(enteredFen, rate, quotaPerUnit, bonusEnabled) : null;
  const presets = rate ? quickUnits.flatMap((units) => {
    const numerator = BigInt(units) * rate.units * 100n;
    // Do not promise an integer U amount that cannot be paid in whole cents.
    if (numerator % rate.scale !== 0n) return [];
    const value = numerator / rate.scale;
    return validLimit(value) ? [{ units, value: amountText(value) }] : [];
  }) : [];
  const currentOrder = methodEnabled ? orders.filter((order) => order.method === method && order.status === 'pending')
    .sort((a, b) => b.created_at - a.created_at)[0] : undefined;
  const history = orders.filter((order) => order.order_no !== currentOrder?.order_no);

  async function create(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!amountValid || enteredFen === null || !methodEnabled || submitting) return;
    const normalized = amountText(enteredFen);
    const current = draft.current[method];
    const entry = current?.amount === normalized ? current : { amount: normalized, key: crypto.randomUUID(), orderNo: undefined };
    draft.current[method] = entry;
    setSubmitting(true);
    setSubmitError(false);
    try {
      const next = await apiClient.post<Order>(ordersPath, { amount_cny: normalized, method, idempotency_key: entry.key });
      const updated = [next, ...previous.current.filter((row) => row.order_no !== next.order_no)];
      previous.current = updated;
      setOrders(updated);
      if (next.status === 'paid') onBalanceChange();
      if (next.status === 'pending') entry.orderNo = next.order_no;
      else delete draft.current[method];
    } catch {
      setSubmitError(true);
      setRefreshKey((n) => n + 1);
    } finally {
      setSubmitting(false);
    }
  }

  if (historyOnly && orders.length === 0) return null;
  const refresh = () => setRefreshKey((n) => n + 1);
  function payment(order: Order) {
    const canPay = !historyOnly && config?.enabled && Array.isArray(config.methods) && config.methods.includes(order.method) && order.status === 'pending';
    const qrLink = order.checkout_qr ? safeCheckout(order.checkout_qr) : null;
    const checkout = canPay ? safeCheckout(order.checkout_url) ?? qrLink : null;
    const qr = canPay ? order.method === 'alipay' ? qrLink ?? checkout : order.checkout_qr : undefined;
    return <div className="cny-topup__payment">
      {qr && <div className="cny-topup__qr">
        <QRCodeSVG value={qr} size={184} marginSize={4} role="img" aria-label={t('付款二维码')} />
        <span>{t(order.method === 'alipay' ? '使用手机支付宝扫码付款' : '微信扫码付款')}</span>
      </div>}
      {checkout && <a className="console-button" href={checkout} target="_blank" rel="noopener noreferrer">
        {t(order.method === 'alipay' ? '打开收银台页面' : '前往付款')}<ExternalLink aria-hidden="true" size={16} />
      </a>}
      {order.status === 'pending' && !checkout && !qr && <p className="console-field__help">{t('付款状态待确认，请勿重复支付。')}</p>}
    </div>;
  }
  const orderSummary = (order: Order) => <>
    <strong>{t(statusLabels[order.status] ?? '状态待核验')}</strong>
    <span className="cny-topup__id">{t(methodLabels[order.method])} · {order.order_no}</span>
    <dl><div><dt>{t('应付金额')}</dt><dd>¥{order.amount_cny}</dd></div>
      <div><dt>{t('订单额度')}</dt><dd>{order.credit_u} U</dd></div>
      {order.bonus_u !== undefined && Number(order.bonus_u) > 0 && <div><dt>{t('充值赠送')}</dt><dd>{t('其中赠送 {{amount}} U', { amount: order.bonus_u })}</dd></div>}</dl>
  </>;
  const isAlipay = method === 'alipay';
  return <section className="cny-topup wallet-method-panel" aria-label={t(historyOnly ? '人民币充值记录' : methodLabels[method])}>
    {methodEnabled && bonusEnabled && <section className="wallet-bonus" aria-label={t('充值优惠')}>
      <strong>{t(isAlipay ? '支付宝充值额外赠送 5%' : '充值额外赠送 5%')}</strong>
      <span>{t('赠送额度自动到账，可用于调用全部已上架模型。')}</span>
    </section>}
    {!historyOnly && <div className="wallet-workbench">
      <section className="console-panel wallet-create" aria-labelledby="cny-topup-heading">
        <div className="console-panel__heading"><CreditCard aria-hidden="true" size={20} /><h2 id="cny-topup-heading">{t(isAlipay ? '支付宝充值' : '微信充值')}</h2></div>
        {config === undefined && <p className="console-field__help" aria-live="polite">{t('正在加载充值配置...')}</p>}
        {config === null && <p className="console-alert" role="alert">{t('充值配置加载失败，请稍后重试。')}</p>}
        {config && !methodEnabled && <p className="console-field__help">{t('该支付方式暂不可用。')}</p>}
        {config?.enabled && methodEnabled && <>
          <p className="wallet-lead">{t(isAlipay ? '输入或选择充值金额，使用支付宝扫码即可自动换算入账。' : '输入或选择充值金额，扫码即可自动换算入账。')}</p>
          <form className="cny-topup__form" onSubmit={(event) => void create(event)}>
            {presets.length > 0 && <div className="cny-topup__presets" role="group" aria-label={t('快捷充值档位')}>
              {presets.map(({ units, value }) => <button className="console-button" type="button" key={units} aria-pressed={enteredFen === fen(value)} disabled={submitting}
                onClick={() => setAmount(value)}>¥{value.replace(/\.00$/, '')} ({units} U)</button>)}
            </div>}
            <div className="console-field wallet-amount-field">
              <label htmlFor="cny-topup-amount">{t('充值金额')}</label>
              <div className="wallet-amount-control"><input id="cny-topup-amount" type="text" inputMode="decimal" maxLength={11} value={amount}
                disabled={submitting} onChange={(event) => setAmount(event.target.value)} /><span>¥</span></div>
              <p className="console-field__help">{config.max_cny ? `¥${config.min_cny} - ¥${config.max_cny} · ` : ''}1 U = ¥{config.cny_per_u}</p>
              {preview !== null && enteredFen !== null && <p className="wallet-bonus-preview" aria-live="polite">{bonusEnabled
                ? t('支付 ¥{{amount}}，实际到账 {{total}} U（含赠送 {{bonus}} U）', { amount: amountText(enteredFen), total: preview.total, bonus: preview.bonus })
                : t('支付 ¥{{amount}}，实际到账 {{total}} U', { amount: amountText(enteredFen), total: preview.total })}</p>}
            </div>
            <button className="console-button console-button--primary wallet-create__submit" type="submit" disabled={!amountValid || submitting}>
              {t(submitting ? '正在创建...' : '创建充值订单')}</button>
            {submitError && <p className="console-alert" role="alert">{t('订单结果暂未确认，请查看记录后重试原订单。')}</p>}
          </form>
          <div className="wallet-rules" aria-label={t('充值规则')}>
            <span><ShieldCheck aria-hidden="true" size={16} />{t('到账后自动入账')}</span>
            <span><QrCode aria-hidden="true" size={16} />{t(isAlipay ? '支付宝扫码即付' : '扫码即付')}</span>
            <span><ShieldCheck aria-hidden="true" size={16} />{t('算力额度到账后不支持退款')}</span>
          </div>
        </>}
      </section>
      {currentOrder ? <section className="console-panel wallet-order cny-topup__checkout" aria-label={t('扫码付款')}>
        <div className="wallet-order__status"><Clock3 aria-hidden="true" size={20} /><div>{orderSummary(currentOrder)}</div></div>
        {payment(currentOrder)}
        <button type="button" className="console-button" onClick={refresh}><RefreshCw aria-hidden="true" size={16} />{t('刷新支付状态')}</button>
      </section> : <section className="console-panel wallet-guide" aria-label={t('充值说明')}>
        <p className="console-eyebrow">{t('付款流程')}</p>
        <ol><li><span>1</span>{t('选择或输入人民币充值金额')}</li><li><span>2</span>{t(isAlipay ? '使用手机支付宝扫码完成支付' : '使用手机扫码完成支付')}</li>
          <li><span>3</span>{t('支付确认后额度秒级自动入账')}</li></ol>
      </section>}
    </div>}
    {(history.length > 0 || historyError) && <section className="console-panel" aria-label={t('人民币充值记录')}>
      <div className="console-panel__heading"><h2>{t('人民币充值记录')}</h2><button type="button" className="console-button" onClick={refresh}>
        <RefreshCw aria-hidden="true" size={16} />{t('重新查询订单')}</button></div>
      {historyError && <p role="alert" className="console-alert">{t('充值记录加载失败，请刷新重试。')}</p>}
      <ul className="cny-topup__orders" aria-live="polite">{history.map((order) => <li key={order.order_no}>{orderSummary(order)}{payment(order)}</li>)}</ul>
    </section>}
  </section>;
}
