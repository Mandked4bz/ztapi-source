import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { RouterProvider } from 'react-router-dom';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { clearAuthSession } from '../../api/client';
import { createZTAPIRouter } from '../../app/router';
import { LocaleProvider } from '../../i18n/locale';
import { managedPublicPricing } from '../home/public-pricing.fixture';
import { publicPricingWithEmbeddings } from './public-models.fixture';
import { modelOfficialDiscount, type ModelPriceDetail } from './pricing';

function jsonResponse(body: unknown, status = 200) {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  });
}

function pricingResponse(data: unknown[]) {
  return jsonResponse({
    success: true,
    data,
    group_ratio: { default: 1.5 },
    usable_group: { default: '默认分组' },
    pricing_version: 'pricing-test-v2',
  });
}

function statusResponse() {
  return jsonResponse({
    success: true,
    data: { quota_per_unit: 250_000 },
  });
}

function renderModels(fetchMock: ReturnType<typeof vi.fn>) {
  vi.stubGlobal('fetch', fetchMock);
  return render(
    <RouterProvider router={createZTAPIRouter(['/models'])} />,
  );
}

function modelArticle(name: string) {
  return screen.getByRole('article', { name });
}

function expandModel(name: string) {
  const existing = screen.queryByRole('dialog');
  if (existing) {
    fireEvent.click(within(existing).getByRole('button', { name: '关闭价格明细' }));
  }
  const article = modelArticle(name);
  fireEvent.click(within(article).getByRole('button', { name: `查看 ${name} 完整价格` }));
  return screen.getByRole('dialog', { name: `${name} 价格明细` });
}

function priceList(container: HTMLElement) {
  return within(container.querySelector('.catalog-model__price-list') as HTMLElement);
}

afterEach(() => {
  cleanup();
  clearAuthSession();
  Reflect.deleteProperty(navigator, 'clipboard');
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

describe('ZTAPI public model pricing', () => {
  it.each(['zh-CN', 'en'])('discloses both bonuses only when public status proves Alipay at 5%% (%s)', async locale => {
    localStorage.setItem('ztapi.locale', locale);
    try {
      for (const bonus of [undefined, 0, 20]) {
        vi.stubGlobal('fetch', vi.fn(async (input: RequestInfo | URL) => input.toString().endsWith('/api/status')
          ? jsonResponse({ success: true, data: { quota_per_unit: 250000, alipay_topup_cny_per_u: 7, alipay_topup_bonus_divisor: bonus } })
          : jsonResponse(managedPublicPricing)));
        const view = render(<LocaleProvider><RouterProvider router={createZTAPIRouter(['/models'])} /></LocaleProvider>);
        await screen.findByText(managedPublicPricing.data[0].model_name);
        const note = screen.getByText(locale === 'en' ? /Published rates exclude/ : /所有公示单价均未计入/);
        expect(note).toHaveTextContent(/USDT.*5%/);
        expect(note.textContent?.includes(locale === 'en' ? 'Alipay' : '支付宝')).toBe(bonus === 20);
        view.unmount();
      }
    } finally { localStorage.removeItem('ztapi.locale'); }
  });
  it('only discloses per-request rounding for prices that publish that rule', async () => {
    const original = managedPublicPricing.data[0];
    const guarded = { ...original, model_name: 'zt-claude-haiku-5.5', order_rounding: 'token_quota_guard_v1' };
    renderModels(vi.fn(async (input: RequestInfo | URL) => input.toString().endsWith('/api/status')
      ? statusResponse() : jsonResponse({ ...managedPublicPricing, data: [original, guarded] })));
    await screen.findByText(guarded.model_name);
    expect(within(expandModel(guarded.model_name)).getByText(/0\.000002 U/)).toBeVisible();
    expect(within(expandModel(original.model_name)).queryByText(/0\.000002 U/)).toBeNull();
  });

  it('shows an exact comparable official discount and keeps full prices in model details', async () => {
    const item = {
      ...managedPublicPricing.data[0],
      input_price_per_million: '8',
      output_price_per_million: '16',
      sale_usd: { input_tokens: '8', output_tokens: '16' },
      official_usd: { input_tokens: '10', output_tokens: '20' },
      billing_dimensions: ['input_tokens', 'output_tokens'],
      billing_rule: 'token',
    };
    renderModels(vi.fn(async (input: RequestInfo | URL) => input.toString().endsWith('/api/status')
      ? statusResponse() : jsonResponse({ ...managedPublicPricing, data: [item] })));

    expect(await screen.findByText('逐项查看实际售价与官网参考')).toBeVisible();
    expect(screen.queryByText('综合优惠约 20%')).not.toBeInTheDocument();
    const model = screen.getByRole('article', { name: item.model_name });
    expect(within(model).getByText('约省 20%')).toBeVisible();
    const detail = expandModel(item.model_name);
    expect(within(detail).getByText('官方 8 折')).toBeVisible();
    expect(within(detail).getAllByText('8 U / 1M tokens')[0]).toBeVisible();
    expect(within(detail).getByText('10 U / 1M tokens')).toBeVisible();
    expect(within(detail).getAllByText('低于官网 20%')).toHaveLength(2);
    expect(within(detail).getByText('单次调用成本速算')).toBeVisible();
  });

  it('discloses upstream resources and shows mixed official comparisons without a blanket discount', async () => {
    const item = {
      ...managedPublicPricing.data[0], model_name: 'zt-mixed-reference',
      input_price_per_million: '6', output_price_per_million: '24', billing_rule: 'multi_dimension',
      billing_dimensions: ['input_tokens', 'output_tokens', 'cache_read'],
      sale_usd: { input_tokens: '6', output_tokens: '24', cache_read: '1' },
      official_usd: { input_tokens: '10', output_tokens: '20' },
    };
    renderModels(vi.fn(async (input: RequestInfo | URL) => input.toString().endsWith('/api/status')
      ? statusResponse() : jsonResponse({ ...managedPublicPricing, data: [item] })));
    expect(screen.getByText('部分模型使用上游反代资源，并非全部为原厂 API 直连')).toBeVisible();
    expect(screen.getByRole('link', { name: '了解资源来源与价格说明' })).toHaveAttribute('href', '/docs/resource-disclosure');
    await screen.findByText(item.model_name);
    const model = expandModel(item.model_name);
    expect(within(model).getByText('高于官网 20%')).toBeVisible();
    expect(within(model).getByText('低于官网 40%')).toBeVisible();
    expect(within(model).getByText('暂无官网参考')).toBeVisible();
    expect(within(model).queryByText(/官方 .* 折/)).not.toBeInTheDocument();
    expect(model).not.toHaveTextContent('原厂直连认证');
  });

  it.each(['official_snapshot', 'supplier_quoted_official'])('links and qualifies the model-level %s reference', async (kind) => {
    const item = {
      ...managedPublicPricing.data[0],
      input_price_per_million: '6', output_price_per_million: '12', billing_rule: 'token',
      billing_dimensions: ['input_tokens', 'output_tokens'],
      sale_usd: { input_tokens: '6', output_tokens: '12' },
      official_usd: { input_tokens: '10', output_tokens: '20' },
      official_reference: { kind, url: 'https://example.com/pricing', checked_at: '2026-11-07', note: '固定高峰基准，非高峰官网价格减半。' },
    };
    renderModels(vi.fn(async (input: RequestInfo | URL) => input.toString().endsWith('/api/status')
      ? statusResponse() : jsonResponse({ ...managedPublicPricing, data: [item] })));
    await screen.findByText(item.model_name);
    const model = expandModel(item.model_name);
    const link = within(model).getByRole('link', { name: kind === 'official_snapshot' ? '官网价格参考' : '报价表官网基准' });
    expect(link).toHaveAttribute('href', 'https://example.com/pricing');
    expect(within(model).getByText('2026-11-07')).toBeVisible();
    expect(model).toHaveTextContent('固定高峰基准，非高峰官网价格减半。');
    if (kind === 'supplier_quoted_official') {
      expect(model).toHaveTextContent('供应商报价基准，不代表当前官网价格已独立核验。');
      expect(within(model).getAllByText('低于报价基准 40%')).toHaveLength(2);
      expect(within(model).queryByText(/官方 .* 折/)).not.toBeInTheDocument();
    }
  });

  it('does not claim an official discount without a comparable reference', async () => {
    const item = {
      ...managedPublicPricing.data[0], model_name: 'zt-partial-price',
      input_price_per_million: '8', output_price_per_million: '16',
      sale_usd: { input_tokens: '8', output_tokens: '16' },
      billing_dimensions: ['input_tokens', 'output_tokens'],
      billing_rule: 'token',
    };
    renderModels(vi.fn(async (input: RequestInfo | URL) => input.toString().endsWith('/api/status')
      ? statusResponse() : jsonResponse({ ...managedPublicPricing, data: [item] })));
    const model = await screen.findByRole('article', { name: item.model_name });
    expect(within(model).queryByText(/官方 .* 折|省 \d+%/)).not.toBeInTheDocument();
    expect(within(model).getAllByText('8 U / 1M tokens')[0]).toBeVisible();
  });

  it('copies a model ID in one click without opening the detail modal and switches between list and grid views', async () => {
    let copied = '';
    Object.defineProperty(navigator, 'clipboard', {
      configurable: true,
      value: { writeText: async (text: string) => { copied = text; } },
    });
    const item = {
      ...managedPublicPricing.data[0],
      model_name: 'zt-claude-sonnet-5',
      supported_endpoint_types: ['openai', 'anthropic'],
    };
    renderModels(vi.fn(async (input: RequestInfo | URL) => input.toString().endsWith('/api/status')
      ? statusResponse() : jsonResponse({ ...managedPublicPricing, data: [item] })));
    const model = await screen.findByRole('article', { name: item.model_name });
    expect(within(model).getByText('OpenAI /v1')).toBeVisible();
    expect(within(model).getByText('Anthropic')).toBeVisible();
    fireEvent.click(within(model).getByRole('button', { name: `复制 ${item.model_name}` }));
    await waitFor(() => expect(copied).toBe('zt-claude-sonnet-5'));
    expect(screen.queryByRole('dialog')).toBeNull();
    fireEvent.click(screen.getByRole('button', { name: '网格视图' }));
    expect(document.querySelector('.market-grid')).not.toBeNull();
    fireEvent.click(screen.getByRole('button', { name: '列表视图' }));
    expect(document.querySelector('.market-rows')).not.toBeNull();
  });

  it('filters the public list by vendor tab, modality, and cross-vendor search without changing prices', async () => {
    renderModels(vi.fn(async (input: RequestInfo | URL) => input.toString().endsWith('/api/status')
      ? statusResponse() : jsonResponse(publicPricingWithEmbeddings)));
    await screen.findByText('zt-text-embedding-ada-002');
    const vendorTabs = screen.getByRole('tablist', { name: '厂商分类' });
    expect(within(vendorTabs).getByRole('tab', { name: /全部厂商/ })).toHaveAttribute('aria-selected', 'true');
    expect(screen.getByText('zt-claude-haiku-4.5')).toBeVisible();

    fireEvent.click(within(vendorTabs).getByRole('tab', { name: /OpenAI/ }));
    expect(screen.queryByText('zt-claude-haiku-4.5')).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole('button', { name: /向量模型/ }));
    expect(screen.getByText('显示 2 / 37')).toBeVisible();
    expect(document.querySelectorAll('.catalog-model')).toHaveLength(2);
    fireEvent.change(screen.getByRole('searchbox', { name: '搜索模型' }), { target: { value: 'haiku-4.5' } });
    expect(screen.getByText('跨厂商搜索：显示 1 / 37')).toBeVisible();
    expect(modelArticle('zt-claude-haiku-4.5')).toBeVisible();
    fireEvent.change(screen.getByRole('searchbox', { name: '搜索模型' }), { target: { value: 'ada-002' } });
    expect(screen.getByText('跨厂商搜索：显示 1 / 37')).toBeVisible();
    expect(modelArticle('zt-text-embedding-ada-002')).toHaveTextContent('0.13 U / 1M tokens');
    fireEvent.change(screen.getByRole('searchbox', { name: '搜索模型' }), { target: { value: 'not-a-model' } });
    expect(screen.getByText('没有符合筛选条件的模型。')).toBeVisible();
  });

  it('shows live counts beside vendor and modality filters with All Vendors selected by default', async () => {
    renderModels(vi.fn(async (input: RequestInfo | URL) => input.toString().endsWith('/api/status')
      ? statusResponse() : jsonResponse(publicPricingWithEmbeddings)));

    await screen.findByText('zt-text-embedding-ada-002');
    const vendorTabs = screen.getByRole('tablist', { name: '厂商分类' });
    expect(within(vendorTabs).getByRole('tab', { name: /全部厂商/ })).toHaveAttribute('aria-selected', 'true');
    expect(within(vendorTabs).getByRole('tab', { name: /OpenAI/ })).toHaveAttribute('aria-selected', 'false');
    expect(within(vendorTabs).getByRole('tab', { name: /Claude/ })).toHaveAttribute('aria-selected', 'false');
    expect(screen.getByRole('button', { name: /全部类型/ })).toBeVisible();
    expect(screen.getByRole('button', { name: /向量模型/ })).toHaveTextContent('2');
  });

  it('counts only server-verified vision models and searches vision aliases without exposing zero-count modalities', async () => {
    const rows = [
      { ...managedPublicPricing.data[0], model_name: 'confirmed-chat', supports_vision: true },
      { ...managedPublicPricing.data[0], model_name: 'plain-chat', supports_vision: 'true' },
    ];
    renderModels(vi.fn(async (input: RequestInfo | URL) => input.toString().endsWith('/api/status')
      ? statusResponse() : jsonResponse({ ...managedPublicPricing, data: rows })));
    const confirmed = await screen.findByRole('article', { name: 'confirmed-chat' });
    expect(within(confirmed).getByText('视觉理解')).toBeVisible();
    expect(within(modelArticle('plain-chat')).queryByText('视觉理解')).toBeNull();
    const filters = within(screen.getByRole('group', { name: '模型类型' }));
    expect(filters.getByRole('button', { name: /全部类型/ })).toHaveTextContent('2');
    expect(filters.getByRole('button', { name: /视觉理解/ })).toHaveTextContent('1');
    expect(filters.getByRole('button', { name: /纯文本/ })).toHaveTextContent('1');
    expect(filters.queryByRole('button', { name: /图片生成|视频生成|向量模型/ })).toBeNull();
    fireEvent.click(filters.getByRole('button', { name: /视觉理解/ }));
    expect(screen.queryByRole('article', { name: 'plain-chat' })).toBeNull();
    fireEvent.click(filters.getByRole('button', { name: /全部类型/ }));
    for (const alias of ['Vision', '看图', '图像理解']) {
      fireEvent.change(screen.getByRole('searchbox', { name: '搜索模型' }), { target: { value: alias } });
      expect(modelArticle('confirmed-chat')).toBeVisible();
      expect(screen.queryByRole('article', { name: 'plain-chat' })).toBeNull();
    }
  });

  it('translates media pricing buckets into customer-facing descriptions', async () => {
    const item = {
      ...managedPublicPricing.data[0],
      model_name: 'zt-image-readable-tiers',
      modality: 'image',
      supported_endpoint_types: ['images'],
      input_price_per_million: '',
      output_price_per_million: '',
      billing_rule: 'multi_dimension',
      billing_dimensions: [],
      sale_usd: {},
      billing_unit: 'usd_per_million_tokens',
      supported_options: {
        sizes: ['1024x1024'],
        qualities: ['standard'],
        response_formats: ['url'],
        min_count: 1,
        max_count: 1,
      },
      pricing_rules: [{
        id: 'gt_200k',
        conditions: { prompt_tokens_tier: 'gt_200k' },
        billing_unit: 'usd_per_million_tokens',
        sale_usd: { input_tokens: '8' },
        official_usd: { input_tokens: '10' },
      }],
    };
    renderModels(vi.fn(async (input: RequestInfo | URL) => input.toString().endsWith('/api/status')
      ? statusResponse() : jsonResponse({ ...managedPublicPricing, data: [item] })));

    await screen.findByText(item.model_name);
    const row = expandModel(item.model_name);
    expect(priceList(row).getByText('输入（输入超过 200K）')).toBeVisible();
    expect(row).not.toHaveTextContent('gt_200k');
  });

  it.each([managedPublicPricing, publicPricingWithEmbeddings])('renders every managed public model across vendor tabs ($data.length rows)', async (fixture) => {
    renderModels(vi.fn(async (input: RequestInfo | URL) => input.toString().endsWith('/api/status')
      ? statusResponse() : jsonResponse(fixture)));
    const vendorTabs = await screen.findByRole('tablist', { name: '厂商分类' });
    const tabs = within(vendorTabs).getAllByRole('tab');
    const seen = new Set<string>();
    for (const tab of tabs) {
      fireEvent.click(tab);
      for (const node of document.querySelectorAll('.catalog-model__identity code')) {
        expect(node).toBeVisible();
        if (node.textContent) seen.add(node.textContent);
      }
    }
    expect([...seen].sort()).toEqual(fixture.data.map(item => item.model_name).sort());
    expect(screen.queryByText('当前没有可展示的公开模型。')).not.toBeInTheDocument();
    fireEvent.click(within(vendorTabs).getByRole('tab', { name: /Claude/ }));
    const claude = expandModel('zt-claude-haiku-4.5');
    expect(within(claude).getAllByText('1.3 U / 1M tokens')[0]).toBeVisible();
    expect(within(claude).getAllByText('6.5 U / 1M tokens')[0]).toBeVisible();
    expect(priceList(claude).getByText('0.13 U / 1M tokens')).toBeVisible();
    expect(priceList(claude).getByText('缓存读取')).toBeVisible();
    expect(within(claude).getAllByRole('listitem')).toHaveLength(6);
    expect(within(claude).queryByText('按规则计费')).not.toBeInTheDocument();
  }, 15_000);

  it('lists every tier of a model priced by tier instead of a missing single rate', async () => {
    const tiered = {
      ...managedPublicPricing,
      data: [{
        ...managedPublicPricing.data[0],
        model_name: 'zt-gpt-5.6-sol',
        input_price_per_million: '',
        output_price_per_million: '',
        sale_usd: {},
        billing_dimensions: ['input_tokens', 'output_tokens'],
        billing_rule: 'token',
        token_price_rules: [
          { conditions: ['输入长度≤272K'], sale_usd: { input_tokens: '3.9000000000', output_tokens: '19.5000000000' } },
          { conditions: ['输入长度>272K'], sale_usd: { input_tokens: '7.8000000000', output_tokens: '29.2500000000' } },
        ],
      }],
    };
    renderModels(vi.fn(async (input: RequestInfo | URL) => input.toString().endsWith('/api/status')
      ? statusResponse() : jsonResponse(tiered)));

    await screen.findByText('zt-gpt-5.6-sol');
    const row = expandModel('zt-gpt-5.6-sol');
    expect(priceList(row).getByText('输入（输入长度≤272K）')).toBeVisible();
    expect(priceList(row).getByText('3.9 U / 1M tokens')).toBeVisible();
    expect(priceList(row).getByText('输出（输入长度>272K）')).toBeVisible();
    expect(priceList(row).getByText('29.25 U / 1M tokens')).toBeVisible();
    expect(within(row).getAllByRole('listitem')).toHaveLength(4);
    expect(within(row).queryByText('按规则计费')).not.toBeInTheDocument();
  });

  it('shows only exact input prices for both embeddings, with no output or legacy ratio price', async () => {
    renderModels(vi.fn(async (input: RequestInfo | URL) => input.toString().endsWith('/api/status')
      ? statusResponse() : jsonResponse(publicPricingWithEmbeddings)));
    await screen.findByText('zt-text-embedding-ada-002');
    for (const [name, price] of [['zt-text-embedding-ada-002', '0.13 U / 1M tokens'], ['zt-text-embedding-3-small', '0.026 U / 1M tokens']]) {
      const row = expandModel(name);
      expect(within(row).getByText((_, el) => el?.tagName === 'STRONG' && el.textContent === price)).toBeVisible();
      expect(within(row).getAllByRole('listitem')).toHaveLength(1);
      expect(priceList(row).getByText('输入')).toBeVisible();
      expect(priceList(row).queryByText('输出')).not.toBeInTheDocument();
      expect(row).not.toHaveTextContent('0 U /');
      expect(row).not.toHaveTextContent('按规则计费');
    }
  });

  it('groups by the authoritative API provider even when model name and legacy owner disagree', async () => {
    const fixture = { ...managedPublicPricing, data: [{ ...managedPublicPricing.data[0],
      model_name: 'gpt-misleading', owner_by: 'OpenAI', provider_family: 'qwen', vendor_name: 'Qwen',
    }] };
    renderModels(vi.fn(async (input: RequestInfo | URL) => input.toString().endsWith('/api/status')
      ? statusResponse() : jsonResponse(fixture)));
    await screen.findByText('gpt-misleading');
    const vendorTabs = screen.getByRole('tablist', { name: '厂商分类' });
    expect(within(vendorTabs).getByRole('tab', { name: /Qwen/ })).toBeVisible();
    expect(within(vendorTabs).queryByRole('tab', { name: /OpenAI/ })).not.toBeInTheDocument();
  });

  it('uses runtime and group pricing while labeling tiered rows as dynamic', async () => {
    const rows = [
      {
        model_name: 'gpt-static',
        description: 'Static token pricing',
        quota_type: 0,
        model_ratio: 1.25,
        model_price: 0,
        owner_by: 'OpenAI',
        completion_ratio: 4,
        enable_groups: ['default'],
        billing_mode: 'ratio',
      },
      {
        model_name: 'gpt-tiered',
        description: 'Tiered pricing',
        quota_type: 0,
        model_ratio: 99,
        model_price: 0,
        owner_by: 'OpenAI',
        completion_ratio: 99,
        enable_groups: ['default'],
        billing_mode: 'tiered_expr',
        billing_expr: 'if(tokens>1000, 2, 1)',
      },
      {
        model_name: 'gpt-multimodal',
        description: 'Additional image pricing dimension',
        quota_type: 0,
        model_ratio: 1,
        model_price: 0,
        owner_by: 'OpenAI',
        completion_ratio: 2,
        image_ratio: 3,
        enable_groups: ['default'],
      },
      {
        model_name: 'claude-fixed',
        description: 'Fixed request pricing',
        quota_type: 1,
        model_ratio: 0,
        model_price: 0.2,
        owner_by: 'Anthropic',
        completion_ratio: 0,
        enable_groups: ['default'],
      },
    ];
    const fetchMock = vi.fn(async (input: RequestInfo | URL) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url.endsWith('/api/status')) {
        return statusResponse();
      }
      if (url.endsWith('/api/pricing')) {
        return pricingResponse(rows);
      }
      return jsonResponse({ success: false, message: 'unexpected' }, 500);
    });
    renderModels(fetchMock);

    await screen.findByText('gpt-static');
    const staticRow = modelArticle('gpt-static');
    expect(within(staticRow).getAllByText('7.5 U / 1M tokens')[0]).toBeVisible();
    expect(within(staticRow).getAllByText('30 U / 1M tokens')[0]).toBeVisible();

    const tieredRow = expandModel('gpt-tiered');
    expect(
      priceList(tieredRow).getAllByText('按规则计费'),
    ).toHaveLength(2);
    expect(tieredRow).not.toHaveTextContent('198 U');

    const multimodalRow = expandModel('gpt-multimodal');
    expect(
      priceList(multimodalRow).getAllByText('按规则计费'),
    ).toHaveLength(2);

    fireEvent.click(screen.getByRole('tab', { name: /Claude/ }));
    const fixedRow = expandModel('claude-fixed');
    expect(
      priceList(fixedRow).getAllByText('0.3 U / 次'),
    ).toHaveLength(2);
  });

  it.each([
    {
      caseName: 'unsupported quota type',
      overrides: { quota_type: 2 },
    },
    {
      caseName: 'string quota type',
      overrides: { quota_type: '0' },
    },
    {
      caseName: 'boolean quota type',
      overrides: { quota_type: false },
    },
    {
      caseName: 'null quota type',
      overrides: { quota_type: null },
    },
    {
      caseName: 'negative base ratio',
      overrides: { model_ratio: -1 },
    },
    {
      caseName: 'negative optional ratio',
      overrides: { cache_ratio: -0.5 },
    },
  ])('rejects $caseName pricing data', async ({ overrides }) => {
    const malformedRow = {
      model_name: 'gpt-malformed',
      description: 'Malformed pricing',
      quota_type: 0,
      model_ratio: 1,
      model_price: 0,
      owner_by: 'OpenAI',
      completion_ratio: 1,
      enable_groups: ['default'],
      ...overrides,
    };
    const fetchMock = vi.fn(async (input: RequestInfo | URL) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url.endsWith('/api/status')) {
        return statusResponse();
      }
      if (url.endsWith('/api/pricing')) {
        return pricingResponse([malformedRow]);
      }
      return jsonResponse({ success: false, message: 'unexpected' }, 500);
    });
    renderModels(fetchMock);

    expect(
      await screen.findByText('模型价格加载失败，请稍后重试。'),
    ).toBeVisible();
    expect(screen.queryByText('gpt-malformed')).not.toBeInTheDocument();
  });
});

describe('public model catalog ordering', () => {
  it('leads each vendor with its current generation and keeps vendors in a fixed order', async () => {
    const base = managedPublicPricing.data[0];
    const fixture = {
      ...managedPublicPricing,
      data: [
        { ...base, model_name: 'zt-glm-5.2', provider_family: 'glm', vendor_name: 'GLM' },
        { ...base, model_name: 'zt-gpt-5.6-sol', provider_family: 'openai', vendor_name: 'OpenAI' },
        { ...base, model_name: 'zt-glm-5.3', provider_family: 'glm', vendor_name: 'GLM' },
        { ...base, model_name: 'zt-gpt-4.1', provider_family: 'openai', vendor_name: 'OpenAI' },
        { ...base, model_name: 'zt-gpt-6-astra', provider_family: 'openai', vendor_name: 'OpenAI' },
      ],
    };
    renderModels(vi.fn(async (input: RequestInfo | URL) => input.toString().endsWith('/api/status')
      ? statusResponse() : jsonResponse(fixture)));

    await screen.findByText('zt-gpt-6-astra');
    const vendorTabs = screen.getByRole('tablist', { name: '厂商分类' });
    expect(within(vendorTabs).getAllByRole('tab').map((tab) => tab.textContent)).toEqual([
      '全部厂商5',
      'OpenAI3',
      'GLM2',
    ]);
    fireEvent.click(within(vendorTabs).getByRole('tab', { name: /OpenAI/ }));
    const openaiRows = [...document.querySelectorAll('.catalog-model')].map(
      (row) => row.querySelector('.catalog-model__identity code')?.textContent?.trim(),
    );
    expect(openaiRows).toEqual([
      'zt-gpt-6-astra',
      'zt-gpt-5.6-sol',
      'zt-gpt-4.1',
    ]);
    fireEvent.click(within(vendorTabs).getByRole('tab', { name: /GLM/ }));
    const glmRows = [...document.querySelectorAll('.catalog-model')].map(
      (row) => row.querySelector('.catalog-model__identity code')?.textContent?.trim(),
    );
    expect(glmRows).toEqual(['zt-glm-5.3', 'zt-glm-5.2']);
  });
});

describe('official discount display', () => {
  it('requires every price dimension and uses a conservative tenth of a fold', () => {
    const base: ModelPriceDetail = { key: 'input', dimension: 'input_tokens', label: '输入', price: '7.8 U', officialPrice: '10 U', officialDiscount: 7.8 };
    expect(modelOfficialDiscount([base])).toBe('7.8');
    expect(modelOfficialDiscount([base, { ...base, key: 'output', officialDiscount: 8.1 }])).toBe('7.8–8.1');
    expect(modelOfficialDiscount([base, { ...base, key: 'output', officialDiscount: undefined }])).toBeNull();
    expect(modelOfficialDiscount([])).toBeNull();
  });
});
