import { useRef, useState, type FormEvent } from 'react';
import { Link } from 'react-router-dom';
import { LoaderCircle, Send } from 'lucide-react';
import { referralMoneyMicros, type ReferralOverview, type ReferralWithdrawalInput } from '../../api/contracts';
import { isTronAddress, normalizeReferralAmount } from '../../api/referrals';
import { useLocale } from '../../i18n/locale';
import type { MutationOutcome } from './ReferralPage';

type Attempt = Pick<ReferralWithdrawalInput, 'amount' | 'address' | 'idempotency_key' | 'payout_method' | 'payout_account_note'>;

export function WithdrawalForm({ data, enabled, busy, submit }: { data: ReferralOverview | null; enabled: boolean; busy: boolean; submit: (input: ReferralWithdrawalInput) => Promise<MutationOutcome> }) {
  const { t } = useLocale();
  const [amount, setAmount] = useState('');
  const [address, setAddress] = useState('');
  const [mode, setMode] = useState<'usdt_trc20' | 'cny_manual' | 'balance_credit'>('usdt_trc20');
  const [accountNote, setAccountNote] = useState('');
  const [irreversible, setIrreversible] = useState(false);
  const [password, setPassword] = useState('');
  const [totp, setTotp] = useState('');
  const [error, setError] = useState<string | null>(null);
  const [attempt, setAttempt] = useState<Attempt | null>(null);
  const lock = useRef(false);
  const minimum = mode === 'balance_credit' ? '1.000000' : data?.campaign.minimum_withdrawal ?? '20.000000';
  const enoughAvailable = !!data && referralMoneyMicros(data.summary.available_commission) >= referralMoneyMicros(minimum);
  const unavailable = !enabled || !data || data.summary.withdrawal_reauth_available === false || (!attempt && !enoughAvailable);
  async function handleSubmit(event: FormEvent) {
    event.preventDefault();
    if (busy || lock.current || unavailable || !data) return;
    setError(null);
    const normalized = normalizeReferralAmount(amount, minimum, data.summary.available_commission);
    if (!attempt && normalized === null) { setError(mode === 'balance_credit' ? '转入金额须至少 1 U 且不超过可用佣金。' : '金额须至少 20 USDT、不超过可提佣金，最多 6 位小数，不支持指数。'); return; }
    if (mode === 'usdt_trc20' && !isTronAddress(address)) { setError('请输入有效的 TRC20 收款地址，最终校验以服务器为准。'); return; }
    if (mode === 'cny_manual' && !accountNote.trim()) { setError('请填写人民币收款或口令红包交付备注。'); return; }
    if (mode === 'balance_credit' && (!irreversible || (!attempt && normalized && referralMoneyMicros(normalized)%2n!==0n))) { setError('请确认单向不可逆转入，金额需精确到站内额度单位。'); return; }
    if (!password) { setError('请输入当前账号密码进行提现验证。'); return; }
    if ((totp !== '' && !/^\d{6}$/.test(totp)) || (data.summary.requires_totp && totp === '')) { setError('请填写有效的 6 位二次验证码。'); return; }
    const current = attempt ?? { amount: normalized!, address:mode==='usdt_trc20'?address:'', idempotency_key: crypto.randomUUID(), ...(mode==='usdt_trc20'?{}:{payout_method:mode}), ...(mode==='cny_manual'?{payout_account_note:accountNote.trim()}:{} ) };
    lock.current = true;
    setPassword('');
    setTotp('');
    try {
      const outcome = await submit({ ...current, password, ...(totp === '' ? {} : { totp_code: totp }) });
      // An ambiguous request retains its immutable key/payload, never the credentials.
      setAttempt(outcome === 'unknown' ? current : null);
      if (outcome === 'success') {setAmount('');setIrreversible(false);}
    } finally { lock.current = false; }
  }
  return <form className="referral-form" onSubmit={(event) => void handleSubmit(event)} noValidate autoComplete="off">
    <div className="referral-fields">
      <label>{t('佣金使用方式')}<select aria-label={t('佣金使用方式')} value={mode} disabled={busy || attempt!==null} onChange={(e)=>{setMode(e.target.value as typeof mode);setError(null);setIrreversible(false);}}>
        <option value="usdt_trc20">{t('USDT (TRC20) 提现')}</option><option value="cny_manual">{t('人民币提现')}</option><option value="balance_credit">{t('转入站内余额')}</option>
      </select></label>
    </div>
    {data?.summary.withdrawal_reauth_available === false && <p className="referral-warning">{t('请先在账号安全设置密码，再申请提现。')} <Link to="/console/account">{t('账号安全设置')}</Link></p>}
    {data && !enoughAvailable && !attempt && <p className="referral-muted">{t(mode==='balance_credit'?'可用佣金达到 1 U 后可转入余额。':'可提佣金达到 20 USDT 后可申请提现。')}</p>}
    {mode==='cny_manual' && <p className="referral-muted">{t('按人工审核时欧易支付宝收 U 实时价减 0.15 元折算，到分后确认发放。')}</p>}
    {error && <p className="referral-error" role="alert">{t(error)}</p>}
    {attempt && <p className="referral-warning">{t('上次申请结果尚未确认。核对记录后，可重新验证并重试同一申请，不会生成新的申请编号。')}</p>}
    <fieldset disabled={busy || unavailable}>
      <div className="referral-fields">
        <label htmlFor="referral-amount">{t(mode==='balance_credit'?'转入金额 (U)':'提现金额 (USDT)')}<input id="referral-amount" type="text" inputMode="decimal" maxLength={20} value={amount} readOnly={attempt !== null} onChange={(event) => { setAmount(event.target.value); setError(null); }} /></label>
        {mode==='usdt_trc20' && <label htmlFor="referral-address">{t('TRC20 收款地址')}<input id="referral-address" type="text" autoComplete="off" spellCheck={false} maxLength={34} value={address} readOnly={attempt !== null} onChange={(event) => { setAddress(event.target.value); setError(null); }} /></label>}
        {mode==='cny_manual' && <label htmlFor="referral-note">{t('人民币收款或交付备注')}<input id="referral-note" type="text" autoComplete="off" maxLength={240} value={accountNote} readOnly={attempt!==null} onChange={e=>setAccountNote(e.target.value)} /></label>}
        <label htmlFor="referral-password">{t('当前账号密码')}<input id="referral-password" type="password" autoComplete="off" maxLength={1024} value={password} onChange={(event) => setPassword(event.target.value)} /></label>
        <label htmlFor="referral-totp">{t('二次验证码（选填）')}<input id="referral-totp" type="password" inputMode="numeric" autoComplete="off" maxLength={6} pattern="[0-9]{6}" aria-describedby="referral-totp-help" value={totp} onChange={(event) => setTotp(event.target.value)} /></label>
      </div>
      <p className="referral-muted" id="referral-totp-help">{t('已启用两步验证时，请填写 6 位二次验证码。密码和验证码不保存。')}</p>
      {mode==='balance_credit' && <label className="referral-acknowledgement"><input type="checkbox" checked={irreversible} disabled={attempt!==null} onChange={e=>setIrreversible(e.target.checked)} />{t('确认将佣金单向转入站内消费余额，不可撤销或提现。')}</label>}
      <button className="referral-command" type="submit" aria-label={t(attempt ? '重试原提现' : mode==='balance_credit'?'确认转入余额':'申请提现')} disabled={busy || unavailable || (mode==='balance_credit'&&!irreversible)}>{busy ? <LoaderCircle className="referral-spinner" size={16} aria-hidden="true" /> : <Send size={16} aria-hidden="true" />}{t(attempt ? '重试原提现' : mode==='balance_credit'?'确认转入余额':'申请提现')}</button>
    </fieldset>
  </form>;
}
