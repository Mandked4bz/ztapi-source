import { cleanup, render, screen } from '@testing-library/react';
import { afterEach, expect, it, vi } from 'vitest';
import { TopUpHistory } from './TopUpHistory';

afterEach(() => { cleanup(); vi.unstubAllGlobals(); });

it('shows CNY cash orders separately from account credit and grants', async () => {
  const base = { create_time: 1_900_000_000, complete_time: 1_900_000_001, status: 'success' };
  vi.stubGlobal('fetch', vi.fn(async () => new Response(JSON.stringify({
    success: true, data: { page: 1, page_size: 5, total: 2, items: [
      { ...base, id: 1, trade_no: 'cny-order', amount: 10, money: 72.5, payment_provider: 'epay', payment_method: 'alipay' },
      { ...base, id: 2, trade_no: 'grant-order', amount: 5, money: 0, payment_provider: 'balance', payment_method: 'balance' },
    ] },
  }), { headers: { 'Content-Type': 'application/json' } })));
  render(<TopUpHistory />);
  expect(await screen.findByText('72.50 CNY')).toBeVisible();
  expect(screen.getByText('10.00 U')).toBeVisible();
  expect(screen.getAllByText('5.00 U')).toHaveLength(2);
});
