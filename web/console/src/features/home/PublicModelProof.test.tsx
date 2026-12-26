import { cleanup, render, screen, within } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { PublicModelProof } from './PublicModelProof';
import { managedPublicPricing } from './public-pricing.fixture';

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
    pricing_version: 'homepage-proof-v1',
  });
}

function statusResponse() {
  return jsonResponse({
    success: true,
    data: { quota_per_unit: 250_000 },
  });
}

const models = [
  {
    model_name: 'gpt-home',
    description: 'OpenAI 通用模型',
    quota_type: 0,
    model_ratio: 1.25,
    model_price: 0,
    owner_by: 'OpenAI',
    completion_ratio: 4,
    enable_groups: ['default'],
    billing_mode: 'ratio',
    billing_expr: '',
  },
  {
    model_name: 'claude-home',
    description: 'Claude 复杂任务模型',
    quota_type: 1,
    model_ratio: 0,
    model_price: 0.2,
    owner_by: 'Anthropic',
    completion_ratio: 0,
    enable_groups: ['default'],
    billing_mode: 'fixed',
    billing_expr: '',
  },
  {
    model_name: 'gemini-home',
    description: 'Gemini 多模态模型',
    quota_type: 0,
    model_ratio: 0.5,
    model_price: 0,
    owner_by: 'Google',
    completion_ratio: 2,
    enable_groups: ['default'],
    billing_mode: 'ratio',
    billing_expr: '',
  },
];

function renderProof(fetchMock: ReturnType<typeof vi.fn>) {
  vi.stubGlobal('fetch', fetchMock);
  return render(
    <MemoryRouter>
      <PublicModelProof />
    </MemoryRouter>,
  );
}

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

describe('public homepage model proof', () => {
  it('links actual model prices without an unsupported global saving', async () => {
    renderProof(vi.fn(async (input: RequestInfo | URL) => input.toString().endsWith('/api/status')
      ? statusResponse() : jsonResponse(managedPublicPricing)));

    expect(await screen.findByText('逐项查看实际售价与官网参考')).toBeVisible();
    expect(screen.queryByText('综合优惠约 20%')).not.toBeInTheDocument();
    expect(screen.getByRole('link', { name: '查看价格对比' })).toHaveAttribute('href', '/models');
  });

  it('shows published token tiers instead of a blank or reservation price for a featured model', async () => {
    const first = managedPublicPricing.data.find((item) => item.model_name === 'zt-gpt-5.6-sol');
    expect(first).toBeDefined();
    const tiered = {
      ...first!, input_price_per_million: '', output_price_per_million: '', sale_usd: {},
      token_price_rules: [
        { conditions: ['输入 ≤272K'], sale_usd: { input_tokens: '3.9', output_tokens: '19.5' } },
        { conditions: ['输入 >272K'], sale_usd: { input_tokens: '7.8', output_tokens: '29.25' } },
      ],
      billing_dimensions: ['input_tokens', 'output_tokens'], billing_rule: 'token',
    };
    renderProof(vi.fn(async (input: RequestInfo | URL) => input.toString().endsWith('/api/status')
      ? statusResponse() : jsonResponse({ ...managedPublicPricing, data: [tiered] })));
    expect(await screen.findByText('1 个实时公开模型')).toBeVisible();
    const card = screen.getByText('zt-gpt-5.6-sol').closest('article') as HTMLElement;
    expect(within(card).getByText('输入 ≤272K')).toBeVisible();
    expect(within(card).getByText('3.9 U / 1M tokens')).toBeVisible();
    expect(within(card).getByText('输入 >272K')).toBeVisible();
    expect(within(card).getByText('29.25 U / 1M tokens')).toBeVisible();
    expect(within(card).queryByText('13 U / 1M tokens')).not.toBeInTheDocument();
  });

  it('labels a single unconditional public rule as the default price', async () => {
    const first = managedPublicPricing.data.find((item) => item.model_name === 'zt-gpt-5.6-sol');
    expect(first).toBeDefined();
    const item = { ...first!, input_price_per_million: '', output_price_per_million: '',
      billing_dimensions: ['input_tokens', 'output_tokens'], billing_rule: 'token', sale_usd: {},
      token_price_rules: [{ conditions: [], sale_usd: { input_tokens: '3.9', output_tokens: '19.5' } }],
    };
    renderProof(vi.fn(async (input: RequestInfo | URL) => input.toString().endsWith('/api/status')
      ? statusResponse() : jsonResponse({ ...managedPublicPricing, data: [item] })));
    expect(await screen.findByText('1 个实时公开模型')).toBeVisible();
    const card = screen.getByText('zt-gpt-5.6-sol').closest('article') as HTMLElement;
    expect(within(card).getByText('默认价格')).toBeVisible();
  });

  it('prefers zt-gpt-6.3-astra and zt-claude-opus-5.6 with exact non-truncated CNY and U prices when available', async () => {
    const gptBase = managedPublicPricing.data.find((item) => item.model_name === 'zt-gpt-5.6-sol')!;
    const claudeBase = managedPublicPricing.data.find((item) => item.model_name === 'zt-claude-sonnet-5')!;
    const gpt63 = {
      ...gptBase,
      model_name: 'zt-gpt-6.3-astra',
      input_price_per_million: '',
      output_price_per_million: '',
      sale_usd: {},
      billing_dimensions: ['cache_read', 'cache_write', 'input_tokens', 'output_tokens'],
      billing_rule: 'multi_dimension',
      token_price_rules: [
        { conditions: ['输入长度≤272K'], sale_usd: { cache_read: '0.2546000000', cache_write: '6.3637000000', input_tokens: '5.0910000000', output_tokens: '25.4546000000' } },
        { conditions: ['输入长度>272K'], sale_usd: { cache_read: '0.5092000000', cache_write: '12.7274000000', input_tokens: '10.1820000000', output_tokens: '54.5456000000' } },
      ],
    };
    const opus56 = {
      ...claudeBase,
      model_name: 'zt-claude-opus-5.6',
      input_price_per_million: '',
      output_price_per_million: '',
      sale_usd: {},
      billing_dimensions: ['cache_read', 'cache_write_1h', 'cache_write_5m', 'input_tokens', 'output_tokens'],
      billing_rule: 'multi_dimension',
      token_price_rules: [
        { conditions: [], sale_usd: { cache_read: '0.1560000000', cache_write_1h: '6.2400000000', cache_write_5m: '3.9000000000', input_tokens: '3.1200000000', output_tokens: '15.6000000000' } },
      ],
    };
    renderProof(vi.fn(async (input: RequestInfo | URL) => input.toString().endsWith('/api/status')
      ? jsonResponse({ success: true, data: { quota_per_unit: 250_000, usd_exchange_rate: 7 } })
      : jsonResponse({ ...managedPublicPricing, data: [gptBase, claudeBase, gpt63, opus56] })));

    expect(await screen.findByText('4 个实时公开模型')).toBeVisible();
    expect(screen.queryByText('zt-gpt-5.6-sol')).not.toBeInTheDocument();
    expect(screen.queryByText('zt-claude-sonnet-5')).not.toBeInTheDocument();

    const gptCard = screen.getByText('zt-gpt-6.3-astra').closest('article') as HTMLElement;
    expect(within(gptCard).getByText('35.637 元 / 1M tokens')).toBeVisible();
    expect(within(gptCard).getByText('178.1822 元 / 1M tokens')).toBeVisible();
    expect(within(gptCard).getByText('381.8192 元 / 1M tokens')).toBeVisible();

    const opusCard = screen.getByText('zt-claude-opus-5.6').closest('article') as HTMLElement;
    expect(within(opusCard).getByText('21.84 元 / 1M tokens')).toBeVisible();
    expect(within(opusCard).getByText('109.2 元 / 1M tokens')).toBeVisible();
  });

  it('counts all 35 managed models across seven providers and shows authoritative featured prices', async () => {
    renderProof(vi.fn(async (input: RequestInfo | URL) => input.toString().endsWith('/api/status')
      ? statusResponse() : jsonResponse(managedPublicPricing)));
    expect(await screen.findByText('35 个实时公开模型')).toBeVisible();
    expect(screen.queryByText(/模型目录正在配置/)).not.toBeInTheDocument();
    expect(document.querySelectorAll('.model-proof__grid article')).toHaveLength(3);
    for (const [name, vendor, input, output] of [
      ['zt-gpt-5.6-sol', 'OpenAI', '13 U / 1M tokens', '58.5 U / 1M tokens'],
      ['zt-claude-sonnet-5', 'Claude', '2.6 U / 1M tokens', '13 U / 1M tokens'],
      ['zt-gemini-3.5-flash', 'Gemini', '2.05 U / 1M tokens', '12.3 U / 1M tokens'],
    ]) {
      const row = screen.getByText(name).closest('article') as HTMLElement;
      expect(within(row).getByText(vendor)).toBeVisible();
      expect(within(row).getByText(input)).toBeVisible();
      expect(within(row).getByText(output)).toBeVisible();
      expect(within(row).queryByText('按规则计费')).not.toBeInTheDocument();
    }
  });

  it('counts and displays an input-only embedding without inventing output pricing', async () => {
    const row = { ...managedPublicPricing.data[0], model_name: 'zt-text-embedding-3-small',
      provider_family: 'openai', vendor_name: 'OpenAI', supported_endpoint_types: ['embeddings'],
      input_price_per_million: '0.0260000000', output_price_per_million: '0.0000000000',
      billing_dimensions: ['input_tokens'], sale_usd: { input_tokens: '0.0260000000' }, billing_rule: 'input_only',
    };
    renderProof(vi.fn(async (input: RequestInfo | URL) => input.toString().endsWith('/api/status')
      ? statusResponse() : jsonResponse({ ...managedPublicPricing, data: [row] })));
    expect(await screen.findByText('1 个实时公开模型')).toBeVisible();
    const card = screen.getByText(row.model_name).closest('article') as HTMLElement;
    expect(within(card).getByText('0.026 U / 1M tokens')).toBeVisible();
    expect(within(card).queryByText('输出')).not.toBeInTheDocument();
  });

  it('counts media products and advertises the three supported capability types', async () => {
    const media = {
      ...managedPublicPricing.data[0], model_name: 'zt-gp-image-2',
      provider_family: 'openai', vendor_name: 'OpenAI', modality: 'image',
      supported_endpoint_types: ['images'], input_price_per_million: '', output_price_per_million: '',
      billing_dimensions: [], sale_usd: {}, billing_rule: 'multi_dimension',
      supported_options: { sizes: ['1024x1024'], qualities: ['standard'], response_formats: ['url'], min_count: 1, max_count: 1 },
      pricing_rules: [{ id: 'image_output', conditions: { token_bucket: 'image_output' }, billing_unit: 'usd_per_million_tokens', sale_usd: { image_output: '39' } }],
      billing_unit: 'usd_per_million_tokens',
    };
    renderProof(vi.fn(async (input: RequestInfo | URL) => input.toString().endsWith('/api/status')
      ? statusResponse() : jsonResponse({ ...managedPublicPricing, data: [media] })));
    expect(await screen.findByText('1 个实时公开模型')).toBeVisible();
    expect(screen.getByText('文本模型')).toBeVisible();
    expect(screen.getByText('图片生成')).toBeVisible();
    expect(screen.getByText('视频生成')).toBeVisible();
    const card = screen.getByText('zt-gp-image-2').closest('article') as HTMLElement;
    expect(within(card).getByText('按规格计费')).toBeVisible();
  });

  it('shows only live public models and calculated prices', async () => {
    const fetchMock = vi.fn(async (input: RequestInfo | URL) => {
      const url = input.toString();
      if (url.endsWith('/api/status')) return statusResponse();
      if (url.endsWith('/api/pricing')) return pricingResponse(models);
      return jsonResponse({ success: false }, 500);
    });

    renderProof(fetchMock);

    expect(await screen.findByText('3 个实时公开模型')).toBeVisible();
    expect(screen.getByText('gpt-home')).toBeVisible();
    expect(screen.getByText('claude-home')).toBeVisible();
    expect(screen.getByText('gemini-home')).toBeVisible();

    const openAiCard = screen.getByText('gpt-home').closest('article');
    expect(openAiCard).not.toBeNull();
    expect(within(openAiCard as HTMLElement).getByText('7.5 U / 1M tokens')).toBeVisible();
    expect(screen.getByRole('link', { name: '查看全部模型与价格' })).toHaveAttribute(
      'href',
      '/models',
    );
  });

  it('shows an actionable error instead of invented fallback data', async () => {
    renderProof(vi.fn(async () => jsonResponse({ success: false }, 503)));

    expect(await screen.findByRole('alert')).toHaveTextContent(
      '暂时无法读取实时模型',
    );
    expect(screen.queryByText(/99\.9|500\+|<250ms/)).not.toBeInTheDocument();
  });
});
