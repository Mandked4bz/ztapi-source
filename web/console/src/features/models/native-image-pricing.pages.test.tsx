import { fireEvent, render, screen, within } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';
import { afterEach, expect, it, vi } from 'vitest';
import { clearAuthSession, setAuthSession } from '../../api/client';
import { LocaleProvider } from '../../i18n/locale';
import { ModelsPage } from './ModelsPage';
import { SupportedModelsPage } from './SupportedModelsPage';
import { nativeImageAccountCatalog, nativeImagePublicPricing } from './native-image-pricing.fixture';

afterEach(() => {
  clearAuthSession();
  vi.unstubAllGlobals();
});

it.each(['public', 'account'])('shows native image bucket comparisons in the %s model market', async (market) => {
  if (market === 'account') {
    setAuthSession({ access_token: 'offline', expires_in: 900, user: { id: 7, username: 'fixture', role: 1, group: 'default' } });
  }
  vi.stubGlobal('fetch', async (input: RequestInfo | URL) => {
    const path = new URL(String(input), 'http://localhost').pathname;
    const body = path === '/api/pricing' ? nativeImagePublicPricing
      : path === '/api/user/models' ? nativeImageAccountCatalog
        : path === '/api/status' ? { success: true, data: { quota_per_unit: 500_000 } }
          : null;
    if (body === null) throw new Error(`Unexpected offline request: ${path}`);
    return new Response(JSON.stringify(body), { headers: { 'Content-Type': 'application/json' } });
  });
  render(<LocaleProvider><MemoryRouter>{market === 'account' ? <SupportedModelsPage /> : <ModelsPage />}</MemoryRouter></LocaleProvider>);

  const card = await screen.findByRole('article', { name: 'zt-gp-image-2' });
  expect(within(card).getByText('OpenAI')).toBeVisible();
  expect(within(card).getByText('约省 22%')).toBeVisible();
  fireEvent.click(within(card).getByRole('button', { name: '查看 zt-gp-image-2 完整价格' }));

  const dialog = within(screen.getByRole('dialog', { name: 'zt-gp-image-2 价格明细' }));
  const rows = within(dialog.getByRole('list', { name: 'zt-gp-image-2 售价' })).getAllByRole('listitem');
  const expected = [
    ['文本输入', '3.9', '5'],
    ['文本缓存输入', '0.975', '1.25'],
    ['图片输入', '6.24', '8'],
    ['图片缓存输入', '1.56', '2'],
    ['图片输出', '23.4', '30'],
  ];
  expect(rows).toHaveLength(expected.length);
  for (const [bucket, sale, official] of expected) {
    const row = within(rows.find((item) => item.textContent?.includes(bucket))!);
    expect(row.getByText((_, el) => el?.tagName === 'STRONG' && el.textContent === `${sale} U / 1M tokens`)).toBeVisible();
    expect(row.getByText(`${official} U / 1M tokens`)).toBeVisible();
    expect(row.getByText('低于官网 22%')).toBeVisible();
  }
  expect(dialog.getByText('官方 7.8 折')).toBeVisible();
});
