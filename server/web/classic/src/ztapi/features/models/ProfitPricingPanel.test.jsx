import React from 'react';
import { render, screen, fireEvent, waitFor } from '@testing-library/react';
import { vi, expect, it } from 'vitest';
import ProfitPricingPanel from './ProfitPricingPanel.jsx';
import { adminRequest } from '../../auth/admin-session.js';

vi.mock('../../auth/admin-session.js', () => ({ adminRequest: vi.fn() }));

it('blocks under-floor prices and commits only the exact optimistic preview on explicit save', async () => {
  const model = {
    id: 17,
    version: 9,
    published: true,
    public_name: 'zt-demo',
    allowed_channel_ids: [13],
    profit_buckets: [
      {
        key: 'demo/openai/channel:13/tier:1/input_tokens',
        cost_u: '1',
        sale_u: '2',
        min_sale_u: '1.17273845',
        profit_pct: '44.29',
        meets_floor: true,
      },
    ],
  };
  adminRequest.mockResolvedValue({
    models: { 17: [{ ...model.profit_buckets[0], sale_u: '1.2' }] },
  });
  render(
    <ProfitPricingPanel
      models={[model]}
      allModels={[model]}
      basis={{
        fx_policy_id: 4,
        fx_cny_per_u: '6.63',
        net_cny_per_100_paid_u: '624.85',
        net_u_per_credit: '0.8975795446383682',
      }}
      onDetail={() => {}}
      canWrite
    />,
  );
  const input = screen.getByLabelText('zt-demo 净赚比例');
  fireEvent.change(input, { target: { value: '4.99' } });
  expect(input).toHaveAttribute('aria-invalid', 'true');
  expect(screen.getByRole('button', { name: '核算全部分桶' })).toBeDisabled();
  fireEvent.change(input, { target: { value: '5' } });
  expect(input).toHaveAttribute('aria-invalid', 'false');
  fireEvent.click(screen.getByRole('button', { name: '核算全部分桶' }));
  await waitFor(() => expect(adminRequest).toHaveBeenCalledTimes(1));
  const req = adminRequest.mock.calls[0][0];
  expect(req.url).toBe('/api/models/ztapi/profit-pricing/preview');
  expect(JSON.parse(req.body)).toEqual({
    fx_policy_id: 4,
    targets: [
      { model_config_id: 17, expected_version: 9, target_profit_pct: '5' },
    ],
  });
  await waitFor(() => expect(screen.getByRole('button', { name: '保存新售价' })).toBeEnabled());
  fireEvent.click(screen.getByRole('button', { name: '保存新售价' }));
  await waitFor(() => expect(adminRequest).toHaveBeenCalledTimes(2));
  expect(adminRequest.mock.calls[1][0].url).toBe('/api/models/ztapi/profit-pricing/apply');
  expect(adminRequest.mock.calls[1][0].body).toBe(req.body);
});
