import { useState } from 'react';

type Locale = 'zh' | 'en';
type Cycle = 'monthly' | 'yearly';
type CategoryKey = 'media' | 'cloud' | 'network' | 'work' | 'life';

type SubItem = {
  id: string;
  name: { zh: string; en: string };
  category: CategoryKey;
  pay: { zh: string; en: string };
  amount: number;
  cycle: Cycle;
  dueDays: number;
  active: boolean;
};

const categoryMeta: Record<CategoryKey, { zh: string; en: string; color: string }> = {
  media: { zh: '影音娱乐', en: 'Media', color: '#f59e0b' },
  cloud: { zh: '云存储', en: 'Cloud', color: '#38bdf8' },
  network: { zh: '宽带通讯', en: 'Broadband', color: '#34d399' },
  work: { zh: '办公效率', en: 'Productivity', color: '#a78bfa' },
  life: { zh: '生活会员', en: 'Lifestyle', color: '#fb7185' },
};

const initialItems: SubItem[] = [
  { id: 'tx', name: { zh: '腾讯视频 VIP', en: 'Tencent Video VIP' }, category: 'media', pay: { zh: '微信支付', en: 'WeChat Pay' }, amount: 30, cycle: 'monthly', dueDays: 5, active: true },
  { id: 'icloud', name: { zh: 'iCloud+ 200GB', en: 'iCloud+ 200GB' }, category: 'cloud', pay: { zh: 'Apple 账单', en: 'Apple Billing' }, amount: 21, cycle: 'monthly', dueDays: 3, active: true },
  { id: 'bili', name: { zh: '哔哩哔哩大会员', en: 'Bilibili Premium' }, category: 'media', pay: { zh: '支付宝', en: 'Alipay' }, amount: 15, cycle: 'monthly', dueDays: 2, active: true },
  { id: 'iqiyi', name: { zh: '爱奇艺黄金会员', en: 'iQIYI Gold' }, category: 'media', pay: { zh: '支付宝', en: 'Alipay' }, amount: 25, cycle: 'monthly', dueDays: 6, active: true },
  { id: 'baidu', name: { zh: '百度网盘 SVIP', en: 'Baidu Drive SVIP' }, category: 'cloud', pay: { zh: '支付宝', en: 'Alipay' }, amount: 25, cycle: 'monthly', dueDays: 12, active: true },
  { id: 'music', name: { zh: '网易云音乐黑胶 VIP', en: 'NetEase Music VIP' }, category: 'media', pay: { zh: '微信支付', en: 'WeChat Pay' }, amount: 15, cycle: 'monthly', dueDays: 8, active: true },
  { id: 'fiber', name: { zh: '电信千兆宽带', en: 'Gigabit Broadband' }, category: 'network', pay: { zh: '银行卡', en: 'Bank Card' }, amount: 828, cycle: 'yearly', dueDays: 21, active: true },
  { id: 'wps', name: { zh: 'WPS 超级会员', en: 'WPS Super Pro' }, category: 'work', pay: { zh: '微信支付', en: 'WeChat Pay' }, amount: 15, cycle: 'monthly', dueDays: 14, active: true },
  { id: 'life', name: { zh: '山姆会员卡折算', en: 'Club Membership' }, category: 'life', pay: { zh: '微信支付', en: 'WeChat Pay' }, amount: 264, cycle: 'yearly', dueDays: 25, active: true },
  { id: 'jd', name: { zh: '京东 PLUS 会员', en: 'JD PLUS Member' }, category: 'life', pay: { zh: '微信支付', en: 'WeChat Pay' }, amount: 10, cycle: 'monthly', dueDays: 18, active: false },
];

const monthlyOf = (item: SubItem) => item.cycle === 'yearly' ? item.amount / 12 : item.amount;
const yearlyOf = (item: SubItem) => item.cycle === 'yearly' ? item.amount : item.amount * 12;

export function SubtrackDemo({ locale }: { locale: Locale }) {
  const zh = locale === 'zh';
  const [items, setItems] = useState<SubItem[]>(initialItems);
  const [filter, setFilter] = useState<'all' | 'active' | 'soon' | 'paused'>('all');
  const [unit, setUnit] = useState<'month' | 'year'>('month');
  const [query, setQuery] = useState('');
  const [notice, setNotice] = useState(
    zh ? '提示：点击右侧琥珀色开关可实时重算月均支出与预计年省金额。' : 'Tip: Toggle any amber switch to recalculate monthly burn and annual savings live.',
  );

  const activeItems = items.filter((item) => item.active);
  const pausedItems = items.filter((item) => !item.active);
  const soonItems = activeItems.filter((item) => item.dueDays <= 7);

  const monthlyTotal = Math.round(activeItems.reduce((sum, item) => sum + monthlyOf(item), 0));
  const annualTotal = Math.round(activeItems.reduce((sum, item) => sum + yearlyOf(item), 0));
  const due7Total = Math.round(soonItems.reduce((sum, item) => sum + item.amount, 0));
  const savedAnnual = Math.round(pausedItems.reduce((sum, item) => sum + yearlyOf(item), 0));

  const categoryTotals = (Object.keys(categoryMeta) as CategoryKey[]).map((key) => {
    const raw = activeItems
      .filter((item) => item.category === key)
      .reduce((sum, item) => sum + (unit === 'year' ? yearlyOf(item) : monthlyOf(item)), 0);
    return { key, value: Math.round(raw) };
  });
  const chartSum = Math.max(1, categoryTotals.reduce((sum, row) => sum + row.value, 0));
  const circumference = 2 * Math.PI * 38;
  let offsetAcc = 0;

  const visible = items.filter((item) => {
    if (filter === 'active' && !item.active) return false;
    if (filter === 'paused' && item.active) return false;
    if (filter === 'soon' && (!item.active || item.dueDays > 7)) return false;
    if (!query.trim()) return true;
    const q = query.trim().toLowerCase();
    return item.name.zh.toLowerCase().includes(q) || item.name.en.toLowerCase().includes(q) || item.pay.zh.toLowerCase().includes(q);
  });

  function toggleItem(id: string) {
    setItems((prev) => prev.map((item) => {
      if (item.id !== id) return item;
      const next = !item.active;
      const deltaYear = Math.round(yearlyOf(item));
      setNotice(
        next
          ? (zh ? `已恢复「${item.name.zh}」自动续费（年度支出 +¥${deltaYear}）` : `Resumed "${item.name.en}" (+¥${deltaYear}/yr)`)
          : (zh ? `已暂停「${item.name.zh}」自动续费，预计每年多省 ¥${deltaYear}！` : `Paused "${item.name.en}" — projected savings +¥${deltaYear}/yr!`),
      );
      return { ...item, active: next };
    }));
  }

  function addSample() {
    if (items.some((item) => item.id === 'ai-plus')) {
      setItems(initialItems);
      setFilter('all');
      setQuery('');
      setNotice(zh ? '已恢复初始 10 项演示账单。' : 'Restored the default 10-item sample ledger.');
      return;
    }
    const added: SubItem = {
      id: 'ai-plus',
      name: { zh: '海外设计工具包月', en: 'Design Suite Pro' },
      category: 'work',
      pay: { zh: '信用卡', en: 'Credit Card' },
      amount: 48,
      cycle: 'monthly',
      dueDays: 4,
      active: true,
    };
    setItems((prev) => [added, ...prev]);
    setNotice(zh ? '已新增「海外设计工具包月 ¥48/月」（4 天后扣款）。' : 'Added "Design Suite Pro ¥48/mo" (due in 4 days).');
  }

  const hasAdded = items.some((item) => item.id === 'ai-plus');

  return (
    <div className="subtrack-sandbox" data-testid="subtrack-sandbox">
      <div className="subtrack-sandbox__top">
        <div>
          <span className="subtrack-badge">SUBTRACK · OPUS 5.6 UI × GPT-6.3 LOGIC</span>
          <h4>{zh ? `自动续费订阅管家 · 当前 ${activeItems.length} 项续费中` : `Subscription Tracker · ${activeItems.length} active renewals`}</h4>
        </div>
        <div className="subtrack-sandbox__actions">
          <button type="button" className="subtrack-btn subtrack-btn--amber" onClick={addSample}>
            {hasAdded ? (zh ? '恢复演示数据' : 'Reset sample') : (zh ? '+ 新增一笔 ¥48 订阅' : '+ Add ¥48 subscription')}
          </button>
        </div>
      </div>

      <div className="subtrack-kpis">
        <div className="subtrack-kpi subtrack-kpi--highlight">
          <span>{zh ? '每月固定支出' : 'Monthly fixed burn'}</span>
          <strong data-testid="subtrack-monthly">¥{monthlyTotal}</strong>
          <small>{zh ? `折合每年 ¥${annualTotal}` : `¥${annualTotal} annualized`}</small>
        </div>
        <div className="subtrack-kpi">
          <span>{zh ? '近 7 天即将扣款' : 'Due within 7 days'}</span>
          <strong data-testid="subtrack-due7">¥{due7Total}</strong>
          <small>{zh ? `${soonItems.length} 笔自动续费` : `${soonItems.length} upcoming charges`}</small>
        </div>
        <div className="subtrack-kpi">
          <span>{zh ? '正在追踪订阅' : 'Tracked items'}</span>
          <strong>{items.length}</strong>
          <small>{zh ? `${activeItems.length} 项开启 · ${pausedItems.length} 项暂停` : `${activeItems.length} active · ${pausedItems.length} paused`}</small>
        </div>
        <div className="subtrack-kpi subtrack-kpi--saved">
          <span>{zh ? '暂停后预计年省' : 'Projected annual savings'}</span>
          <strong data-testid="subtrack-saved">¥{savedAnnual}</strong>
          <small>{zh ? '按全年折算省下冤枉钱' : 'Annualized paused renewals'}</small>
        </div>
      </div>

      <div className="subtrack-mid">
        <div className="subtrack-chart-card">
          <div className="subtrack-chart-card__head">
            <span>{zh ? '支出分类环形图' : 'Category breakdown'}</span>
            <div className="subtrack-unit-toggle" role="group" aria-label={zh ? '折算周期' : 'Billing view'}>
              <button type="button" aria-pressed={unit === 'month'} onClick={() => setUnit('month')}>{zh ? '按月' : 'Monthly'}</button>
              <button type="button" aria-pressed={unit === 'year'} onClick={() => setUnit('year')}>{zh ? '按年' : 'Yearly'}</button>
            </div>
          </div>
          <div className="subtrack-chart-body">
            <svg viewBox="0 0 100 100" className="subtrack-donut" aria-hidden="true">
              <circle cx="50" cy="50" r="38" fill="none" stroke="#1f2637" strokeWidth="12" />
              {activeItems.length > 0 && categoryTotals.map((row) => {
                if (row.value <= 0) return null;
                const seg = (row.value / chartSum) * circumference;
                const currentOffset = offsetAcc;
                offsetAcc += seg;
                return (
                  <circle
                    key={row.key}
                    cx="50"
                    cy="50"
                    r="38"
                    fill="none"
                    stroke={categoryMeta[row.key].color}
                    strokeWidth="12"
                    strokeDasharray={`${seg} ${circumference - seg}`}
                    strokeDashoffset={-currentOffset}
                    transform="rotate(-90 50 50)"
                  />
                );
              })}
              <text x="50" y="47" textAnchor="middle" fill="#b5bfd1" fontSize="8">{unit === 'year' ? (zh ? '年均' : 'Year') : (zh ? '月均' : 'Month')}</text>
              <text x="50" y="59" textAnchor="middle" fill="#f6f7fb" fontSize="11" fontWeight="700">¥{unit === 'year' ? annualTotal : monthlyTotal}</text>
            </svg>
            <ul className="subtrack-legend">
              {categoryTotals.map((row) => (
                <li key={row.key}>
                  <i style={{ background: categoryMeta[row.key].color }} aria-hidden="true" />
                  <span>{zh ? categoryMeta[row.key].zh : categoryMeta[row.key].en}</span>
                  <strong>¥{row.value}</strong>
                </li>
              ))}
            </ul>
          </div>
        </div>

        <div className="subtrack-list-card">
          <div className="subtrack-toolbar">
            <input
              type="search"
              value={query}
              onChange={(event) => setQuery(event.target.value)}
              placeholder={zh ? '搜索会员或支付方式…' : 'Search service or payment…'}
              aria-label={zh ? '搜索订阅项目' : 'Search subscriptions'}
              className="subtrack-search"
            />
            <div className="subtrack-chips">
              <button type="button" aria-pressed={filter === 'all'} onClick={() => setFilter('all')}>{zh ? '全部' : 'All'} ({items.length})</button>
              <button type="button" aria-pressed={filter === 'active'} onClick={() => setFilter('active')}>{zh ? '续费中' : 'Active'} ({activeItems.length})</button>
              <button type="button" aria-pressed={filter === 'soon'} onClick={() => setFilter('soon')}>{zh ? '7天内到期' : 'Due ≤7d'} ({soonItems.length})</button>
              <button type="button" aria-pressed={filter === 'paused'} onClick={() => setFilter('paused')}>{zh ? '已暂停' : 'Paused'} ({pausedItems.length})</button>
            </div>
          </div>

          <ul className="subtrack-rows">
            {visible.map((item) => (
              <li key={item.id} className={item.active ? 'subtrack-row' : 'subtrack-row subtrack-row--paused'}>
                <div className="subtrack-row__main">
                  <strong>{zh ? item.name.zh : item.name.en}</strong>
                  <small>
                    {zh ? categoryMeta[item.category].zh : categoryMeta[item.category].en} · {zh ? item.pay.zh : item.pay.en} ·{' '}
                    {item.active ? (zh ? `${item.dueDays} 天后扣款` : `Due in ${item.dueDays}d`) : (zh ? '已关闭自动续费' : 'Auto-renew off')}
                  </small>
                </div>
                <div className="subtrack-row__right">
                  <span className="subtrack-price">
                    ¥{item.amount}<small>/{item.cycle === 'yearly' ? (zh ? '年' : 'yr') : (zh ? '月' : 'mo')}</small>
                  </span>
                  <button
                    type="button"
                    role="switch"
                    aria-checked={item.active}
                    aria-label={`${zh ? '切换自动续费' : 'Toggle auto-renewal'} ${zh ? item.name.zh : item.name.en}`}
                    className={item.active ? 'subtrack-switch is-on' : 'subtrack-switch'}
                    onClick={() => toggleItem(item.id)}
                  >
                    <span />
                  </button>
                </div>
              </li>
            ))}
          </ul>
        </div>
      </div>

      <p className="subtrack-notice" aria-live="polite">{notice}</p>
    </div>
  );
}
