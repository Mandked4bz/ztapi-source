import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { readFileSync } from 'node:fs';
import { MemoryRouter } from 'react-router-dom';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { clearAuthSession, setAuthSession } from '../../api/client';
import { parsePricingEnvelope, parseUserModelCatalog, type PricingEnvelope, type PricingModel } from '../../api/contracts';
import { LocaleProvider } from '../../i18n/locale';
import { PlaygroundPage } from '../playground/PlaygroundPage';
import { publicImageItem } from './image-sale.fixture';
import { ModelsPage } from './ModelsPage';
import { modelOfficialDiscount, modelPriceDetails, modelSavingsBadge } from './pricing';
import { SupportedModelsPage } from './SupportedModelsPage';

const emptyEnvelope: PricingEnvelope = {
  models: [],
  group_ratio: { default: 1 },
  usable_group: { default: 'Default' },
  pricing_version: 's89-offline',
};

const googleRef = (fragment: string) => ({
  url: `https://aistudio.google.com/docs/pricing#${fragment}`,
  checked_at: '2027-01-01',
  kind: 'official_snapshot' as const,
  original_currency: 'USD' as const,
  original_units_per_usd: '1',
});

afterEach(() => {
  cleanup();
  clearAuthSession();
  localStorage.clear();
  vi.unstubAllGlobals();
});

describe('S-89 official price comparison and honest image-output savings', () => {
  it('computes 60% input/output savings for Hydrogen, Helium, and Neon identically in CNY and U', () => {
    for (const [name, slug, saleIn, saleOut, offIn, offOut] of [
      ['zt-gemini-4-hydrogen', 'gemini-4-hydrogen', '0.6', '3', '1.5', '7.5'],
      ['zt-gemini-helium', 'gemini-helium', '0.6', '3', '1.5', '7.5'],
      ['zt-gemini-4-neon', 'gemini-4-neon', '1.2', '6', '3', '15'],
    ] as const) {
      const model = {
        model_name: name,
        description: '',
        quota_type: 0,
        model_ratio: 0.3,
        model_price: 0,
        owner_by: '',
        completion_ratio: 5,
        enable_groups: ['default'],
        billing_mode: 'ratio',
        billing_expr: '',
        connectivity_status: 'green',
        supports_vision: true,
        provider_family: 'google',
        vendor_name: 'Gemini',
        modality: 'text',
        billing_rule: 'token',
        billing_dimensions: ['input_tokens', 'output_tokens'],
        input_price_per_million: saleIn,
        output_price_per_million: saleOut,
        sale_usd: { input_tokens: saleIn, output_tokens: saleOut },
        official_usd: { input_tokens: offIn, output_tokens: offOut },
        official_reference: googleRef(slug),
      } as PricingModel;

      for (const display of [
        { currency: 'U' as const, cnyPerUnit: 7 },
        { currency: 'CNY' as const, cnyPerUnit: 7 },
      ]) {
        const prices = modelPriceDetails(model, emptyEnvelope, 500_000, display);
        expect(prices).toHaveLength(2);
        expect(prices.map((p) => p.savingsPercent)).toEqual([60, 60]);
        expect(modelOfficialDiscount(prices)).toBe('4');
        expect(modelSavingsBadge(prices, { hasOfficialReference: true })).toEqual({
          kind: 'official_savings',
          percent: 60,
          minPercent: 60,
          maxPercent: 60,
          officialDiscount: '4',
        });
      }
    }
  });

  it('formats per-image official output prices in 张/image and never emits positive savings when sale >= official or unverified', () => {
    const buildNano = (name: string, slug: string, sale: string, official?: string, extraUnverifiedTier = false): PricingModel => ({
      model_name: name,
      description: '',
      quota_type: 0,
      model_ratio: 0,
      model_price: 0,
      owner_by: '',
      completion_ratio: 0,
      enable_groups: ['default'],
      billing_mode: 'ratio',
      billing_expr: '',
      connectivity_status: 'green',
      provider_family: 'google',
      vendor_name: 'Gemini',
      modality: 'image',
      billing_rule: 'multi_dimension',
      billing_unit: 'usd_per_image',
      billing_dimensions: [],
      input_price_per_million: '',
      output_price_per_million: '',
      sale_usd: {},
      ...(official ? { official_reference: googleRef(slug) } : {}),
      pricing_rules: [
        {
          id: 'nano_1k_square',
          conditions: { aspect_ratio: '1:1', resolution: '1K' },
          billing_unit: 'usd_per_image',
          sale_usd: { image: sale },
          ...(official ? { official_usd: { image: official } } : {}),
        },
        ...(extraUnverifiedTier
          ? [{
              id: 'nano_2k_unverified',
              conditions: { aspect_ratio: '9:16', resolution: '2K' },
              billing_unit: 'usd_per_image',
              sale_usd: { image: sale },
            }]
          : []),
      ],
    });

    // 1. Nano Banana Pro 1K: 0.08 U (0.56 元) vs $0.134 (0.938 元) -> ~40% image output savings
    const proCny = modelPriceDetails(
      buildNano('zt-nano-banana-pro', 'gemini-3-pro-image', '0.08', '0.134'),
      emptyEnvelope,
      500_000,
      { currency: 'CNY', cnyPerUnit: 7 },
    );
    expect(proCny[0]).toMatchObject({
      price: '0.56 元 / 张',
      officialPrice: '0.938 元 / 张',
      savingsPercent: 40,
    });
    expect(modelSavingsBadge(proCny, { modality: 'image', hasOfficialReference: true })).toEqual({
      kind: 'image_output_savings',
      percent: 40,
      minPercent: 40,
      maxPercent: 40,
    });

    // 2. Nano Banana 2 sustainable 1K: 0.06 U (0.42 元) vs $0.067 (0.469 元) -> ~10% image output savings
    const nano2Sustainable = modelPriceDetails(
      buildNano('zt-nano-banana-2', 'gemini-3.1-flash-image', '0.06', '0.067'),
      emptyEnvelope,
      500_000,
      { currency: 'CNY', cnyPerUnit: 7 },
    );
    expect(nano2Sustainable[0]).toMatchObject({
      price: '0.42 元 / 张',
      officialPrice: '0.469 元 / 张',
      savingsPercent: 10,
    });
    expect(modelSavingsBadge(nano2Sustainable, { modality: 'image', hasOfficialReference: true })).toEqual({
      kind: 'image_output_savings',
      percent: 10,
      minPercent: 10,
      maxPercent: 10,
    });

    // 3. Nano Banana 2 old 0.08 U (0.56 元) > $0.067 (0.469 元) -> +19.4% above official, MUST NOT show savings badge
    const nano2Above = modelPriceDetails(
      buildNano('zt-nano-banana-2', 'gemini-3.1-flash-image', '0.08', '0.067'),
      emptyEnvelope,
      500_000,
      { currency: 'CNY', cnyPerUnit: 7 },
    );
    expect(nano2Above[0].officialPrice).toBe('0.469 元 / 张');
    expect(nano2Above[0].savingsPercent).toBeUndefined();
    expect(nano2Above[0].officialDifferencePercent).toBeGreaterThan(19);
    expect(modelSavingsBadge(nano2Above, { modality: 'image', hasOfficialReference: true })).toBeNull();

    // 3b. Nano Banana 3 sustainable 1K: 0.05 U (0.35 元) > Google official $0.0336 (0.2352 元) -> +48.8% above official, MUST NEVER claim savings!
    for (const display of [
      { currency: 'CNY' as const, cnyPerUnit: 7 },
      { currency: 'U' as const, cnyPerUnit: 7 },
    ]) {
      const nano3Honest = modelPriceDetails(
        buildNano('zt-nano-banana-3', 'gemini-nano-banana-3', '0.05', '0.0336'),
        emptyEnvelope,
        500_000,
        display,
      );
      expect(nano3Honest[0].savingsPercent).toBeUndefined();
      expect(nano3Honest[0].officialDiscount).toBeUndefined();
      expect(nano3Honest[0].officialDifferencePercent).toBeCloseTo(48.8095238, 4);
      expect(modelSavingsBadge(nano3Honest, { modality: 'image', hasOfficialReference: true })).toBeNull();
    }

    // 4. Equal to official (0.067 U vs $0.067) -> 0%, MUST NOT show savings badge
    const nano2Equal = modelPriceDetails(
      buildNano('zt-nano-banana-2', 'gemini-3.1-flash-image', '0.067', '0.067'),
      emptyEnvelope,
      500_000,
      { currency: 'U', cnyPerUnit: 7 },
    );
    expect(nano2Equal[0].officialDifferencePercent).toBe(0);
    expect(modelSavingsBadge(nano2Equal, { modality: 'image', hasOfficialReference: true })).toBeNull();

    // 5. Partial unverified 2K tier or missing official price -> MUST NOT show model-wide savings badge
    const partialUnverified = modelPriceDetails(
      buildNano('zt-nano-banana-pro', 'gemini-3-pro-image', '0.08', '0.134', true),
      emptyEnvelope,
      500_000,
      { currency: 'U', cnyPerUnit: 7 },
    );
    expect(partialUnverified[1].officialPrice).toBeUndefined();
    expect(modelSavingsBadge(partialUnverified, { modality: 'image', hasOfficialReference: true })).toBeNull();
  });

  it('enables imageSale official output comparison only when official_reference and same-resolution usd_per_image rules exist', () => {
    const base = publicImageItem();
    const verified = {
      ...base,
      official_reference: googleRef('gemini-3-pro-image'),
      pricing_rules: [
        { id: '1k', conditions: { resolution: '1K' }, billing_unit: 'usd_per_image', sale_usd: { images: '0.30' }, official_usd: { images: '0.50' } },
        { id: '2k', conditions: { resolution: '2K' }, billing_unit: 'usd_per_image', sale_usd: { images: '0.30' }, official_usd: { images: '0.50' } },
        { id: '4k', conditions: { resolution: '4K' }, billing_unit: 'usd_per_image', sale_usd: { images: '0.60' }, official_usd: { images: '1.00' } },
      ],
    } as unknown as PricingModel;
    const prices = modelPriceDetails(verified, emptyEnvelope, 500_000, { currency: 'CNY', cnyPerUnit: 7 });
    expect(prices.map((p) => p.officialPrice)).toEqual(['3.50 元 / 张', '3.50 元 / 张', '7.00 元 / 张']);
    expect(modelSavingsBadge(prices, { imageSale: true, modality: 'image', hasOfficialReference: true })).toEqual({
      kind: 'image_output_savings',
      percent: 40,
      minPercent: 40,
      maxPercent: 40,
    });
  });

  it('links aspect_ratio <-> resolution per spec and snaps edit back to verified edit ratios in PlaygroundPage', async () => {
    setAuthSession({ access_token: 'offline', expires_in: 900, user: { id: 9, username: 'ratio-user', role: 1, group: 'default' } });
    const multiSpecNano = {
      modality: 'image',
      supports_vision: false,
      model_name: 'zt-nano-banana-2',
      provider_family: 'google',
      provider_name: 'Gemini',
      protocol: 'openai_compatible',
      enable_groups: ['default'],
      supported_endpoint_types: ['images'],
      input_price_per_million: '',
      output_price_per_million: '',
      billing_dimensions: [],
      sale_usd: {},
      billing_rule: 'multi_dimension',
      billing_unit: 'usd_per_image',
      pricing_version: 'ztapi-snapshot-901',
      official_reference: googleRef('gemini-3.1-flash-image'),
      pricing_rules: [
        { id: 'nano_1k_1', conditions: { resolution: '1K' }, billing_unit: 'usd_per_image', sale_usd: { image: '0.06' }, official_usd: { image: '0.067' } },
        { id: 'nano_2k_2', conditions: { aspect_ratio: '9:16', resolution: '2K' }, billing_unit: 'usd_per_image', sale_usd: { image: '0.08' }, official_usd: { image: '0.101' } },
      ],
      supported_options: {
        sizes: ['1024x1024', '768x1376', '1376x768', '1536x2752'],
        qualities: ['standard'],
        response_formats: ['b64_json'],
        min_count: 1,
        max_count: 1,
        supports_edits: true,
        edit_input: { max_files: 1, max_bytes: 3145728, max_total_bytes: 3145728, mime_types: ['image/jpeg', 'image/png'] },
        render_options: [
          { aspect_ratio: '1:1', resolution: '1K', size: '1024x1024', quality: 'standard' },
          { aspect_ratio: '9:16', resolution: '1K', size: '768x1376', quality: 'standard' },
          { aspect_ratio: '16:9', resolution: '1K', size: '1376x768', quality: 'standard' },
          { aspect_ratio: '9:16', resolution: '2K', size: '1536x2752', quality: 'standard' },
        ],
        allowed_requests: [
          { image_operation: 'generation', size: '1024x1024', quality: 'standard', resolution: '1K' },
          { image_operation: 'generation', size: '768x1376', quality: 'standard', resolution: '1K' },
          { image_operation: 'generation', size: '1376x768', quality: 'standard', resolution: '1K' },
          { image_operation: 'generation', size: '1536x2752', quality: 'standard', resolution: '2K' },
          { image_operation: 'edit', size: '1024x1024', quality: 'standard', resolution: '1K' },
        ],
      },
    };
    const parsed = parseUserModelCatalog({ success: true, data: ['zt-nano-banana-2'], catalog: [multiSpecNano], display_cny_per_unit: 7 });
    const details = modelPriceDetails(
      { ...multiSpecNano, vendor_name: 'Gemini', description: '', quota_type: 0, model_ratio: 0, model_price: 0, owner_by: '', completion_ratio: 0, billing_mode: 'ratio', billing_expr: '' } as unknown as PricingModel,
      emptyEnvelope,
      500_000,
      { currency: 'CNY', cnyPerUnit: 7 },
    );
    expect(modelSavingsBadge(details, { modality: 'image', hasOfficialReference: true })).toEqual({
      kind: 'image_output_savings',
      percent: 21,
      minPercent: 10,
      maxPercent: 21,
    });
    expect(parsed.catalog[0]?.supported_options?.allowed_requests).toHaveLength(5);

    vi.stubGlobal('fetch', vi.fn(async (input: RequestInfo | URL) => {
      const url = String(input);
      if (url === '/api/user/models') return Response.json({ success: true, data: ['zt-nano-banana-2'], catalog: [multiSpecNano] });
      if (url.startsWith('/api/token/')) {
        return Response.json({ success: true, data: { page: 1, page_size: 100, total: 1, items: [{ id: 1, user_id: 9, status: 1, name: 'test', created_time: 1, accessed_time: 0, expired_time: -1, remain_quota: 100, unlimited_quota: true, model_limits_enabled: false, model_limits: '', allow_ips: '', key_prefix: 'sk-zt-offline...' }] } });
      }
      throw new Error('unexpected fetch ' + url);
    }));
    const close = vi.fn();
    vi.stubGlobal('createImageBitmap', vi.fn().mockResolvedValue({ width: 512, height: 512, close }));

    render(<LocaleProvider><MemoryRouter><PlaygroundPage initialMode="image" workbench /></MemoryRouter></LocaleProvider>);
    const ratioSelect = await screen.findByLabelText('图片比例');
    const resSelect = screen.getByLabelText('图片分辨率');

    // On 1:1, only 1K is supported -> 2K is not offered.
    expect(within(ratioSelect).getAllByRole('option').map((o) => o.textContent)).toEqual(['1:1', '9:16', '16:9']);
    expect(within(resSelect).getAllByRole('option').map((o) => o.textContent)).toEqual(['1K']);

    // Switching to 9:16 unlocks both 1K (768x1376) and 2K (1536x2752).
    fireEvent.change(ratioSelect, { target: { value: '9:16' } });
    expect(within(resSelect).getAllByRole('option').map((o) => o.textContent)).toEqual(['1K', '2K']);
    expect(screen.getByText('原生输出像素：768 × 1376')).toBeVisible();
    fireEvent.change(resSelect, { target: { value: '2K' } });
    expect(screen.getByText('原生输出像素：1536 × 2752')).toBeVisible();

    // Attaching a reference image restricts controls to verified edit specs (1:1 · 1K = 1024 × 1024).
    const file = new File(['offline'], 'ref.png', { type: 'image/png' });
    await act(async () => {
      fireEvent.change(screen.getByLabelText('上传参考图'), { target: { files: [file] } });
    });
    await screen.findByAltText('参考图 1');
    await waitFor(() => expect(screen.getByLabelText('图片比例')).toHaveValue('1:1'));
    expect(within(screen.getByLabelText('图片比例')).getAllByRole('option').map((o) => o.textContent)).toEqual(['1:1']);
    expect(within(screen.getByLabelText('图片分辨率')).getAllByRole('option').map((o) => o.textContent)).toEqual(['1K']);
    expect(screen.getByText('原生输出像素：1024 × 1024')).toBeVisible();
  });

  const fixturePath = process.env.S89_SAVINGS_FIXTURE;
  it.skipIf(!fixturePath)('renders Go HTTP wire fixture across public and account pages with exact official savings labels', async () => {
    const fixture = JSON.parse(readFileSync(fixturePath!, 'utf8'));
    parsePricingEnvelope(fixture.catalogs['/api/pricing']);
    parsePricingEnvelope(fixture.catalogs['/api/market/models']);
    parseUserModelCatalog(fixture.catalogs['/api/user/models']);

    for (const mode of ['public', 'account'] as const) {
      cleanup();
      if (mode === 'account') {
        setAuthSession({ access_token: 'offline', expires_in: 900, user: { id: 9, username: 'fixture', role: 1, group: 'default' } });
      }
      vi.stubGlobal('fetch', async (input: RequestInfo | URL) => {
        const url = new URL(String(input), 'http://localhost').pathname;
        const body = url === '/api/status'
          ? { success: true, data: { quota_per_unit: 500_000, usd_exchange_rate: 7 } }
          : fixture.catalogs[url];
        if (!body) throw new Error('unexpected route: ' + url);
        return Response.json(body);
      });

      render(
        <LocaleProvider>
          <MemoryRouter>{mode === 'public' ? <ModelsPage /> : <SupportedModelsPage />}</MemoryRouter>
        </LocaleProvider>,
      );

      const helium = await screen.findByRole('article', { name: 'zt-gemini-helium' });
      expect(within(helium).getByText('约省 60%')).toBeVisible();
      expect(within(helium).getByText('视觉理解')).toBeVisible();

      const pro = await screen.findByRole('article', { name: 'zt-nano-banana-pro' });
      expect(within(pro).getByText('图像输出约省 40%')).toBeVisible();
      fireEvent.click(within(pro).getByRole('button', { name: '查看 zt-nano-banana-pro 完整价格' }));
      const proDialog = screen.getByRole('dialog', { name: 'zt-nano-banana-pro 价格明细' });
      expect(within(proDialog).getByText('较官方标准 API 图像输出价约省 40%')).toBeVisible();
      expect(within(proDialog).getByText('较官方标准 API 图像输出价约省 40.3%')).toBeVisible();
      expect(proDialog).not.toHaveTextContent('官方 5.98 折');
      fireEvent.click(within(proDialog).getByRole('button', { name: '关闭价格明细' }));

      const nano2 = await screen.findByRole('article', { name: 'zt-nano-banana-2' });
      expect(within(nano2).getByText('图像输出约省 10%')).toBeVisible();
      expect(nano2).toHaveTextContent('0.42 元 / 张');
    }
  });
});
