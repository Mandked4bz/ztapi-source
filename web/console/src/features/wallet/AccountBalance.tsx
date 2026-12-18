import { RefreshCw, WalletCards } from 'lucide-react';
import { useEffect } from 'react';
import { apiClient } from '../../api/client';
import { DataContractError, parseAccountQuota, parseRuntimeStatus } from '../../api/contracts';
import { useAccountResource } from './useAccountResource';
import { useLocale } from '../../i18n/locale';

// Balances are held in U, the currency customers top up in; a dollar sign
// would name a different currency at a different rate.
export function formatAccountUnits(amount: number) {
  const formatted = new Intl.NumberFormat('en-US', {
    minimumFractionDigits: 2, maximumFractionDigits: 6,
  }).format(amount);
  return `${formatted} U`;
}

async function loadBalance(signal: AbortSignal) {
  const [user, runtime] = await Promise.all([
    apiClient.get<unknown>('/user/self', { signal }),
    apiClient.get<unknown>('/status', { signal }),
  ]);
  const quotaPerUnit = parseRuntimeStatus(runtime).quota_per_unit;
  const amount = parseAccountQuota(user) / quotaPerUnit;
  if (!Number.isFinite(amount)) throw new DataContractError();
  return { amount, quotaPerUnit };
}

export function AccountBalance({ refreshKey = '', onQuotaPerUnit }: { refreshKey?: string; onQuotaPerUnit?: (value: number | null) => void }) {
  const { t } = useLocale();
  const balance = useAccountResource(loadBalance, refreshKey);
  useEffect(() => {
    onQuotaPerUnit?.(balance.status === 'ready' ? balance.data.quotaPerUnit : null);
  }, [balance.status, balance.data, onQuotaPerUnit]);
  return (
    <section className="account-balance" aria-label={t('账户余额')}>
      <WalletCards aria-hidden="true" size={24} />
      <div className="account-balance__value" aria-live="polite" aria-busy={balance.status === 'loading'}>
        <h2>{t('可用余额')} <span>U</span></h2>
        {balance.status === 'ready' && <strong>{formatAccountUnits(balance.data.amount)}</strong>}
        {balance.status === 'ready' && balance.data.amount < 0 && (
          <p className="account-balance__overdraft" role="status">
            {t('当前账户存在透支余额，API 调用已暂停；充值补足至 0 U 以上后自动恢复。')}
          </p>
        )}
        {balance.status === 'loading' && <p>{t('正在读取余额...')}</p>}
        {balance.status === 'error' && <p role="status">{t('余额加载失败，请刷新重试。')}</p>}
      </div>
      <button className="console-icon-action" aria-label={t('刷新余额')} title={t('刷新余额')}
        type="button" onClick={balance.refresh} disabled={balance.status === 'loading'}>
        <RefreshCw aria-hidden="true" size={18} />
      </button>
    </section>
  );
}
