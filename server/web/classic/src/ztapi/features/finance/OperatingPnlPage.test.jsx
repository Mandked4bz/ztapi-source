import React from 'react';
import { cleanup, fireEvent, render, screen, within } from '@testing-library/react';
import AdminApp from '../../AdminApp.jsx';
import { adminRequest, clearAdminSession, setAdminSession } from '../../auth/admin-session.js';

vi.mock('../../auth/admin-session.js', async (importOriginal) => ({
  ...await importOriginal(),
  adminRequest: vi.fn(),
}));

function useRole(role, path = '/finance/overview') {
  window.history.pushState({}, '', path);
  setAdminSession({ access_token: 'fixture', expires_in: 3600, user: { id: 1, username: 'operator', role } });
}

beforeEach(() => {
  vi.resetAllMocks();
  useRole(100);
});

afterEach(() => {
  cleanup();
  clearAdminSession();
});

it('reads all-period operating figures and distinguishes unverified from zero', async () => {
  adminRequest.mockImplementation(async ({ url }) => {
    if (url !== '/api/admin/operating-pnl?period=all') return null;
    return {
      currency: 'U',
      totals: { cash_in_u: 25, paid_earned_u: 18, supplier_actual_cost_u: null,
        quoted_cost_u: 0, quoted_contribution_u: 3, quoted_contribution_cny: '21.75',
        quoted_gross_margin_pct: '25', quoted_coverage_pct: '50', quoted_count: 1, settled_count: 2,
        gross_u: null, gross_margin_pct: null, cny_per_u: '7.25' },
      daily_series: [{ date: '2026-12-09', paid_earned_u: 18 }],
      by_model: [{ model: 'example-model', gross_u: null }],
      by_channel: null,
      coverage: null,
    };
  });
  render(<AdminApp />);
  const totals = await screen.findByRole('region', { name: '经营总表' });
  expect(within(totals).getByText('0 U')).toBeVisible();
  expect(within(totals).getByText('3 U')).toBeVisible();
  expect(within(totals).getByText('≈ ¥21.75')).toBeVisible();
  expect(within(totals).getByText('25%')).toBeVisible();
  expect(within(totals).getByText('报价覆盖 1/2（50%）')).toBeVisible();
  expect(within(totals).queryByText('供应商实际成本')).toBeNull();
  expect(screen.getByText('2026-12-09')).toBeVisible();
  expect(screen.getByText('example-model')).toBeVisible();
  expect(screen.getByRole('region', { name: '按渠道' })).toHaveTextContent('未核');
});

it('reports a failed read without falling back to a financial snapshot or zero', async () => {
  adminRequest.mockImplementation(async ({ url }) => {
    if (url === '/api/admin/operating-pnl?period=all') throw new Error('unavailable');
    return null;
  });
  render(<AdminApp />);
  expect(await screen.findByRole('alert')).toHaveTextContent('经营盈亏加载失败');
  expect(screen.queryByRole('region', { name: '经营总表' })).toBeNull();
  expect(adminRequest.mock.calls.some(([request]) => request.url.includes('/finance-reporting/'))).toBe(false);
  fireEvent.click(screen.getByRole('button', { name: '刷新经营盈亏' }));
  expect(adminRequest.mock.calls.filter(([request]) => request.url.includes('/operating-pnl'))).toHaveLength(2);
});

it('shows concise money and percent labels with the exact original values on hover', async () => {
  adminRequest.mockResolvedValue({
    currency: 'U',
    totals: {
      quoted_contribution_u: '934.2276887972', quoted_contribution_cny: '6195.930887725436',
      quoted_gross_margin_pct: '27.061124', quoted_count: 5, settled_count: 10, quoted_coverage_pct: '50',
    },
    by_model: [{ model: 'example-model', quoted_cost_u: '0.00001234567', quoted_gross_margin_pct: '53.158196' }],
  });
  render(<AdminApp />);
  const totals = within(await screen.findByRole('region', { name: '经营总表' }));
  expect(totals.getByText('934.23 U')).toHaveAttribute('title', '934.2276887972 U');
  expect(totals.getByText('≈ ¥6,195.93')).toHaveAttribute('title', '6195.930887725436 CNY');
  expect(totals.getByText('27.06%')).toHaveAttribute('title', '27.061124%');
  const models = within(screen.getByRole('region', { name: '按模型' }));
  expect(models.getByText('0.00001235 U')).toHaveAttribute('title', '0.00001234567 U');
  expect(models.getByText('53.16%')).toHaveAttribute('title', '53.158196%');
});

it('separates supplier balance, cash conversion, runway and quote-only totals without showing finance write controls', async () => {
  useRole(3);
  adminRequest.mockImplementation(async ({ url }) => url.includes('/operating-pnl') ? {
    currency: 'U',
    totals: { quoted_contribution_u: '3.1', supplier_sample_cost_u: '1.1', gross_cny: null },
    supplier_balances: [
      { supplier: 'yunxin', currency: 'CNY', balance: '720', observed_at: '2026-12-10T03:00:00Z',
        cash_balance_u: '100', estimated_days: '2.5' },
      { supplier: 'xcloud', currency: 'credits', balance: '135', cash_balance_u: null, estimated_days: null },
    ],
    coverage: { xcloud_cash_factor: null, supplier_balance_fresh: false },
  } : undefined);
  render(<AdminApp />);
  const table = within(await screen.findByRole('region', { name: '供应商余额水位' }));
  expect(table.getByText('720 CNY')).toBeVisible();
  expect(table.getByText('100 U')).toBeVisible();
  expect(table.getByText('2.5 天')).toBeVisible();
  expect(table.getAllByText('未核')).toHaveLength(3);
  expect(screen.getByText('3.1 U')).toBeVisible();
  expect(screen.getByText('1.1 U')).not.toBeVisible();
  expect(screen.queryByRole('button', { name: '编辑 Xcloud 折算系数' })).toBeNull();
  expect(screen.queryByRole('button', { name: '登记余额快照' })).toBeNull();
});

it.each(['/finance/overview', '/overview'])('switches to a Beijing calendar range on %s', async (path) => {
  vi.setSystemTime(new Date('2026-12-10T16:30:00Z'));
  try {
    useRole(100, path);
    adminRequest.mockImplementation(async ({ url }) => url.includes('/operating-pnl') ? {
      currency: 'U', totals: {},
    } : { requests: { total: 0, success: 0, failure: 0 } });
    render(<AdminApp />);
    await screen.findByRole('region', { name: '经营总表' });
    fireEvent.click(screen.getByRole('button', { name: '昨日' }));
    expect(screen.getByRole('button', { name: '昨日' })).toHaveAttribute('aria-pressed', 'true');
    expect(adminRequest).toHaveBeenCalledWith(expect.objectContaining({
      url: '/api/admin/operating-pnl?from=2026-12-10&to=2026-12-10',
    }));
    await screen.findByRole('region', { name: '经营总表' });
  } finally {
    vi.useRealTimers();
  }
});

it.each(['/finance/overview', '/overview'])('pre-fills supplier amounts on %s without writing until saved', async (path) => {
  useRole(100, path);
  adminRequest.mockImplementation(async ({ method }) => method === 'PUT' ? {} : {
    currency: 'U', totals: {}, manual_supplier_draft: { yunxin_points: '121.5', xcloud_nominal_usd: '18.25' },
  });
  render(<AdminApp />);
  const panel = await screen.findByRole('region', { name: '供应商余额水位' });
  fireEvent.click(within(panel).getByRole('button', { name: '登记余额快照' }));
  const dialog = screen.getByRole('dialog', { name: '登记供应商余额' });
  expect(within(dialog).getByLabelText('云信剩余积分')).toHaveValue('121.5');
  expect(within(dialog).getByLabelText('Xcloud 剩余名义美元')).toHaveValue('18.25');
  expect(adminRequest.mock.calls.filter(([r]) => r.method === 'PUT')).toHaveLength(0);
  fireEvent.click(within(dialog).getByRole('button', { name: '保存快照' }));
  expect(await screen.findByText('供应商余额快照已保存。')).toBeVisible();
  expect(adminRequest).toHaveBeenCalledWith(expect.objectContaining({
    method: 'PUT', url: '/api/admin/operating-pnl/supplier-balances',
    body: JSON.stringify({ yunxin_points: '121.5', xcloud_nominal_usd: '18.25', expected_revision: '' }),
  }));
});

it('does not expose the homepage balance editor to finance readers', async () => {
  useRole(3, '/overview');
  adminRequest.mockResolvedValue({ currency: 'U', totals: {} });
  render(<AdminApp />);
  const panel = await screen.findByRole('region', { name: '供应商余额水位' });
  expect(within(panel).queryByRole('button', { name: '登记余额快照' })).toBeNull();
});

it('shows all supplier watermarks and saves only the edited balance at the opened revision', async () => {
  useRole(100, '/overview');
  adminRequest.mockImplementation(async ({ method }) => method === 'PUT' ? {} : {
    currency: 'U', totals: {},
    manual_supplier_snapshot: {
      yunxin_points: '125224.63', xcloud_nominal_usd: '1053.38',
      qianxing_nominal_usd: '499.59', revision: 'captured-revision',
    },
    supplier_balances: [
      { supplier: 'yunxin', currency: 'CNY_POINT', balance: '125224.63' },
      { supplier: 'xcloud', currency: 'USD_CREDIT', balance: '1053.38' },
      { supplier: 'qianxing', currency: 'USD_CREDIT', balance: '499.59', cash_balance_u: '75.35', estimated_days: null,
        runway_basis: 'quote_7_closed_days', daily_quote_u: null },
    ],
  });
  render(<AdminApp />);
  const panel = within(await screen.findByRole('region', { name: '供应商余额水位' }));
  for (const name of ['云信', 'Xcloud', '乾行']) expect(panel.getByRole('heading', { name })).toBeVisible();
  expect(panel.getByText('499.59 面板美元')).toBeVisible();
  expect(panel.getByText('75.35 U')).toBeVisible();
  expect(panel.getByText(/缺报价成本/)).toBeVisible();
  expect(panel.queryByText(/NaN|Infinity/)).toBeNull();
  fireEvent.click(panel.getByRole('button', { name: '登记余额快照' }));
  const dialog = within(screen.getByRole('dialog', { name: '登记供应商余额' }));
  expect(dialog.getByLabelText('乾行面板美元')).toHaveValue('499.59');
  expect(dialog.getByRole('button', { name: '保存快照' })).toBeDisabled();
  fireEvent.change(dialog.getByLabelText('乾行面板美元'), { target: { value: '498.1' } });
  fireEvent.click(dialog.getByRole('button', { name: '保存快照' }));
  expect(await screen.findByText('供应商余额快照已保存。')).toBeVisible();
  expect(adminRequest).toHaveBeenCalledWith(expect.objectContaining({
    method: 'PUT', url: '/api/admin/operating-pnl/supplier-balances',
    body: JSON.stringify({ qianxing_nominal_usd: '498.1', expected_revision: 'captured-revision' }),
  }));
});

it.each([['0.35', '0.35'], [null, '']])('sends the authoritative expected factor %s and re-reads the report', async (before, expected) => {
  let factor = before;
  adminRequest.mockImplementation(async ({ url, method }) => {
    if (method === 'PUT') {
      factor = '0.46';
      return { xcloud_cash_factor: factor };
    }
    if (url.includes('/operating-pnl')) return { currency: 'U', totals: {}, coverage: { xcloud_cash_factor: factor } };
  });
  render(<AdminApp />);
  fireEvent.click(await screen.findByRole('button', { name: '编辑 Xcloud 折算系数' }));
  fireEvent.change(screen.getByLabelText('Xcloud 现金折算系数'), { target: { value: '0.46' } });
  fireEvent.click(screen.getByRole('button', { name: '保存折算系数' }));
  await screen.findByText('0.46');
  fireEvent.click(screen.getByText('实扣、返利与核验口径'));
  expect(screen.getByText('0.46')).toBeVisible();
  expect(adminRequest).toHaveBeenCalledWith(expect.objectContaining({
    method: 'PUT', url: '/api/admin/operating-pnl/xcloud-factor',
    body: JSON.stringify({ value: '0.46', expected_value: expected }),
  }));
});

it('fails closed after a concurrent factor change and does not auto-retry the write', async () => {
  adminRequest.mockImplementation(async ({ url, method }) => {
    if (method === 'PUT') throw Object.assign(new Error('conflict'), { status: 409 });
    if (url.includes('/operating-pnl')) return { currency: 'U', totals: {}, coverage: { xcloud_cash_factor: '0.35' } };
  });
  render(<AdminApp />);
  fireEvent.click(await screen.findByRole('button', { name: '编辑 Xcloud 折算系数' }));
  fireEvent.change(screen.getByLabelText('Xcloud 现金折算系数'), { target: { value: '0.46' } });
  fireEvent.click(screen.getByRole('button', { name: '保存折算系数' }));
  expect(await screen.findByRole('alert')).toHaveTextContent('系数已变更');
  expect(screen.getByRole('button', { name: '保存折算系数' })).toBeDisabled();
  expect(adminRequest.mock.calls.filter(([request]) => request.method === 'PUT')).toHaveLength(1);
});

it('does not fetch financial evidence or link support into finance from overview', async () => {
  useRole(2, '/overview');
  adminRequest.mockImplementation(async ({ url }) => url.startsWith('/api/admin/overview?')
    ? { requests: { total: 0, success: 0, failure: 0 } } : null);
  render(<AdminApp />);
  await screen.findByText('所选范围内暂无运营记录。');
  expect(screen.queryByRole('link', { name: '查看经营总表' })).toBeNull();
  expect(screen.queryByRole('link', { name: '财务与毛利' })).toBeNull();
  expect(adminRequest.mock.calls.some(([request]) => request.url.includes('/operating-pnl'))).toBe(false);
});
