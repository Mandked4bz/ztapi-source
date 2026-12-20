import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, expect, it, vi } from 'vitest';
import { apiClient } from '../../api/client';
import { CNYTopUp, type CNYTopUpConfig } from './CNYTopUp';

const onBalanceChange = () => undefined;
const both: CNYTopUpConfig = { enabled: true, min_cny: '1.00', max_cny: '50.00', cny_per_u: '6.67', methods: ['alipay', 'wxpay'] };
const alipay: CNYTopUpConfig = { enabled: true, min_cny: '1.00', max_cny: '50.00', cny_per_u: '7.30', methods: ['alipay'] };

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
});

it('does not offer CNY payment when new orders are closed', async () => {
  const get = vi.spyOn(apiClient, 'get').mockResolvedValueOnce([]);
  await act(async () => { render(<CNYTopUp method="alipay" config={{ enabled: false }} onBalanceChange={onBalanceChange} />); });
  await waitFor(() => expect(get).toHaveBeenCalledWith('/user/topup/cny/orders'));
  expect(screen.getByText('该支付方式暂不可用。')).toBeVisible();
  expect(screen.queryByLabelText('充值金额')).not.toBeInTheDocument();
});

it('lets a customer enter an arbitrary cent amount and shows the locked order before leaving the site', async () => {
  vi.spyOn(apiClient, 'get').mockResolvedValueOnce([]);
  const post = vi.spyOn(apiClient, 'post').mockResolvedValue({
    order_no: 'CNY-test-order', status: 'pending', method: 'wxpay', amount_cny: '12.37', credit_u: '1.854572', cny_per_u: '6.67',
    checkout_url: 'https://checkout.example.test/order', created_at: Date.now() / 1000,
  });
  render(<CNYTopUp method="wxpay" config={both} onBalanceChange={onBalanceChange} />);
  fireEvent.change(await screen.findByLabelText('充值金额'), { target: { value: '12.37' } });
  fireEvent.click(screen.getByRole('button', { name: '创建充值订单' }));
  expect(await screen.findByText('¥12.37')).toBeVisible();
  expect(screen.getByText('1.854572 U')).toBeVisible();
  expect(screen.getByRole('link', { name: '前往付款' })).toHaveAttribute('href', 'https://checkout.example.test/order');
  expect(post).toHaveBeenCalledWith('/user/topup/cny/orders', { amount_cny: '12.37', method: 'wxpay', idempotency_key: expect.any(String) });
});

it('renders a QR-only checkout as a local QR image without a navigation link', async () => {
  vi.spyOn(apiClient, 'get').mockResolvedValue([{
      order_no: 'CNY-test-qr', status: 'pending', method: 'wxpay', amount_cny: '1.00', credit_u: '0.149925',
      checkout_url: '', checkout_qr: 'weixin://wxpay/bizpayurl/up?pr=fixture', created_at: Date.now() / 1000,
    }]);
  render(<CNYTopUp method="wxpay" config={both} onBalanceChange={onBalanceChange} />);
  const qr = await screen.findByRole('img', { name: '付款二维码' });
  expect(qr.tagName).toBe('svg');
  expect(qr.querySelector('image')).toBeNull();
  expect(screen.queryByRole('link', { name: '前往付款' })).not.toBeInTheDocument();
});

it('does not silently substitute an enabled method for the selected unavailable method', async () => {
  vi.spyOn(apiClient, 'get').mockResolvedValueOnce([]);
  const { rerender } = render(<CNYTopUp method="wxpay" config={alipay} onBalanceChange={onBalanceChange} />);
  expect(await screen.findByText('该支付方式暂不可用。')).toBeVisible();
  expect(screen.queryByRole('button', { name: '创建充值订单' })).not.toBeInTheDocument();
  rerender(<CNYTopUp method="alipay" config={alipay} onBalanceChange={onBalanceChange} />);
  expect(screen.getByLabelText('充值金额')).toBeVisible();
  expect(screen.queryByText('退款请联系平台客服')).not.toBeInTheDocument();
  expect(document.querySelector('a[href*="t.me/gan66"]')).toBeNull();
});

it('keeps an uncertain order retry tied to its original payment method after switching', async () => {
  vi.spyOn(apiClient, 'get').mockResolvedValue([]);
  const post = vi.spyOn(apiClient, 'post').mockRejectedValue(new Error('Order result unknown'));
  const { rerender } = render(<CNYTopUp method="alipay" config={both} onBalanceChange={onBalanceChange} />);
  fireEvent.change(await screen.findByLabelText('充值金额'), { target: { value: '12.37' } });

  async function submit() {
    await act(async () => fireEvent.click(screen.getByRole('button', { name: '创建充值订单' })));
  }

  await submit();
  rerender(<CNYTopUp method="wxpay" config={both} onBalanceChange={onBalanceChange} />);
  await submit();
  rerender(<CNYTopUp method="alipay" config={both} onBalanceChange={onBalanceChange} />);
  await submit();
  const bodies = post.mock.calls.map(([, body]) => body as { idempotency_key: string });
  expect(bodies).toHaveLength(3);
  expect(bodies[0]).toMatchObject({ method: 'alipay', amount_cny: '12.37' });
  expect(bodies[1]).toMatchObject({ method: 'wxpay', amount_cny: '12.37' });
  expect(bodies[1]?.idempotency_key).not.toBe(bodies[0]?.idempotency_key);
  expect(bodies[2]).toEqual(bodies[0]);
});

it('does not enforce a retail maximum when the server omits it', async () => {
  vi.spyOn(apiClient, 'get').mockResolvedValueOnce([]);
  render(<CNYTopUp method="alipay" config={{ enabled: true, min_cny: '0.01', cny_per_u: '7', methods: ['alipay'] }} onBalanceChange={onBalanceChange} />);
  fireEvent.change(await screen.findByLabelText('充值金额'), { target: { value: '600.00' } });
  expect(screen.getByRole('button', { name: '创建充值订单' })).toBeEnabled();
});

it('renders an Alipay QR and jump link while keeping disabled history read-only', async () => {
  vi.spyOn(apiClient, 'get').mockResolvedValue([{
    order_no: 'CNY-alipay', method: 'alipay', status: 'pending', amount_cny: '10.00', credit_u: '1.369863',
    checkout_url: 'https://mclient.alipay.com/pay', checkout_qr: 'https://qr.alipay.com/pay', created_at: Date.now()/1000,
  }]);
  const { rerender } = render(<CNYTopUp method="alipay" config={alipay} onBalanceChange={onBalanceChange} />);
  expect(await screen.findByRole('img', { name: '付款二维码' })).toBeVisible();
  expect(screen.getByRole('link', { name: '打开收银台页面' })).toHaveAttribute('href', 'https://mclient.alipay.com/pay');
  rerender(<CNYTopUp method="alipay" config={{ enabled: false }} historyOnly onBalanceChange={onBalanceChange} />);
  expect(await screen.findByText('人民币充值记录')).toBeVisible();
  expect(screen.getByText('¥10.00')).toBeVisible();
  expect(screen.queryByRole('link', { name: '打开收银台页面' })).not.toBeInTheDocument();
  expect(screen.queryByRole('img', { name: '付款二维码' })).not.toBeInTheDocument();
});

it('offers exact integer-U presets within the limits and floors the estimated quota', async () => {
  vi.spyOn(apiClient, 'get').mockResolvedValue([]);
  const config: CNYTopUpConfig = { enabled: true, min_cny: '10.00', max_cny: '140.00', cny_per_u: '7', methods: ['alipay'] };
  const { rerender } = render(<CNYTopUp method="alipay" config={config} quotaPerUnit={500000} onBalanceChange={onBalanceChange} />);
  await screen.findByRole('button', { name: '¥70 (10 U)' });
  expect(screen.getByRole('button', { name: '¥14 (2 U)' })).toBeVisible();
  expect(screen.queryByRole('button', { name: '¥350 (50 U)' })).not.toBeInTheDocument();
  fireEvent.click(screen.getByRole('button', { name: '¥70 (10 U)' }));
  expect(screen.getByLabelText('充值金额')).toHaveValue('70.00');
  expect(screen.getByText('支付 ¥70.00，实际到账 10.00 U')).toBeVisible();
  fireEvent.change(screen.getByLabelText('充值金额'), { target: { value: '10.00' } });
  expect(screen.getByText('支付 ¥10.00，实际到账 1.42857 U')).toBeVisible();
  rerender(<CNYTopUp method="alipay" config={{ ...config, cny_per_u: '7.333' }} quotaPerUnit={500000} onBalanceChange={onBalanceChange} />);
  expect(screen.queryByRole('button', { name: '¥14.666 (2 U)' })).not.toBeInTheDocument();
  expect(screen.getByRole('button', { name: '¥73.33 (10 U)' })).toBeVisible();
});

it('previews both frozen buckets exactly and never adds a bonus to a legacy checkout', async () => {
  const now = Date.now() / 1000;
  vi.spyOn(apiClient, 'get').mockResolvedValue([
    { order_no: 'CNY-legacy', method: 'alipay', status: 'pending', amount_cny: '70.00', credit_u: '10.000000', bonus_u: '0.000000', created_at: now },
    { order_no: 'CNY-new', method: 'alipay', status: 'paid', amount_cny: '70.00', credit_u: '10.500000', bonus_u: '0.500000', created_at: now - 60 },
  ]);
  render(<CNYTopUp method="alipay" config={{ enabled: true, min_cny: '0.01', cny_per_u: '7', methods: ['alipay'], bonus_divisor: 20 }} quotaPerUnit={500000} onBalanceChange={onBalanceChange} />);
  fireEvent.click(await screen.findByRole('button', { name: '¥70 (10 U)' }));
  expect(screen.getByText('支付宝充值额外赠送 5%')).toBeVisible();
  expect(screen.getByText('支付 ¥70.00，实际到账 10.50 U（含赠送 0.50 U）')).toBeVisible();
  expect(await screen.findByText('10.000000 U')).toBeVisible();
  expect(screen.getByText('10.500000 U')).toBeVisible();
  expect(screen.getByText('其中赠送 0.500000 U')).toBeVisible();
  fireEvent.change(screen.getByLabelText('充值金额'), { target: { value: '10.00' } });
  expect(screen.getByText('支付 ¥10.00，实际到账 1.499998 U（含赠送 0.071428 U）')).toBeVisible();
});
