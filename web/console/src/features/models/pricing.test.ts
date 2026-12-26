import { describe, expect, it } from 'vitest';
import { parsePricingEnvelope, type PricingModel } from '../../api/contracts';
import { managedPublicPricing } from '../home/public-pricing.fixture';
import { modelOfficialDiscount, modelPriceDetails, modelSavingsBadge } from './pricing';

function details(overrides: Partial<PricingModel>) {
  const pricing = parsePricingEnvelope(managedPublicPricing);
  return modelPriceDetails({ ...pricing.models[0], ...overrides }, pricing, 250_000);
}

describe('public price comparisons', () => {
  it('shows conservative two-decimal folds for the reduced GPT prices', () => {
    const prices = details({ billing_dimensions: ['input_tokens'], sale_usd: { input_tokens: '0.7013' }, official_usd: { input_tokens: '2' } });
    expect(prices[0].officialDiscount).toBe(3.51);
    expect(modelOfficialDiscount(prices)).toBe('3.51');
  });
  it('keeps above-official and equal references without advertising a model-wide discount', () => {
    const prices = details({
      billing_dimensions: ['input_tokens', 'output_tokens', 'cache_read'],
      sale_usd: { input_tokens: '6', output_tokens: '24', cache_read: '1' },
      official_usd: { input_tokens: '10', output_tokens: '20', cache_read: '1' },
    });
    expect(prices[0]).toMatchObject({ officialPrice: '10 U / 1M tokens', officialDiscount: 6 });
    expect(prices[1]).toMatchObject({ officialPrice: '20 U / 1M tokens', officialDifferencePercent: 20 });
    expect(prices[2]).toMatchObject({ officialDifferencePercent: 0 });
    expect(modelOfficialDiscount(prices)).toBeNull();
  });

  it('compares each tier and cache dimension only against its own published reference', () => {
    const prices = details({
      official_usd: { input_tokens: '999', cache_read: '999' },
      token_price_rules: [
        { conditions: ['输入 ≤200K'], sale_usd: { input_tokens: '6', cache_read: '0.5' }, official_usd: { input_tokens: '10' } },
        { conditions: ['输入 >200K'], sale_usd: { input_tokens: '12', cache_read: '2' }, official_usd: { input_tokens: '20', cache_read: '1' } },
      ],
    });
    expect(prices.map(({ label, officialPrice, officialDifferencePercent }) => ({ label, officialPrice, officialDifferencePercent }))).toEqual([
      { label: '输入（输入 ≤200K）', officialPrice: '10 U / 1M tokens', officialDifferencePercent: -40 },
      { label: '缓存读取（输入 ≤200K）', officialPrice: undefined, officialDifferencePercent: undefined },
      { label: '输入（输入 >200K）', officialPrice: '20 U / 1M tokens', officialDifferencePercent: -40 },
      { label: '缓存读取（输入 >200K）', officialPrice: '1 U / 1M tokens', officialDifferencePercent: 100 },
    ]);
    expect(modelOfficialDiscount(prices)).toBeNull();
  });

  it('retains media billing dimensions as well as the rule conditions', () => {
    const prices = details({
      pricing_rules: [{
        id: 'image-tier', conditions: { prompt_tokens_tier: 'gt_200k' }, billing_unit: 'usd_per_million_tokens',
        sale_usd: { input_tokens: '6', output_tokens: '24' }, official_usd: { input_tokens: '10', output_tokens: '20' },
      }],
    });
    expect(prices.map((price) => price.label)).toEqual(['输入（输入超过 200K）', '输出（输入超过 200K）']);
    expect(prices[1]).toMatchObject({ officialDifferencePercent: 20 });
  });

  it('shows published zero references but never divides by them or invents missing references', () => {
    const prices = details({
      billing_dimensions: ['input_tokens', 'output_tokens', 'cache_read'],
      sale_usd: { input_tokens: '0', output_tokens: '1', cache_read: '1' },
      official_usd: { input_tokens: '10', output_tokens: '0' },
    });
    expect(prices[0]).toMatchObject({ officialPrice: '10 U / 1M tokens', officialDifferencePercent: -100 });
    expect(prices[1].officialPrice).toBe('0 U / 1M tokens');
    expect(prices[1].officialDifferencePercent).toBeUndefined();
    expect(prices[2].officialPrice).toBeUndefined();
    expect(modelOfficialDiscount(prices)).toBeNull();
  });

  it('does not round a slight saving into an advertised official 10-fold discount', () => {
    const prices = details({ billing_dimensions: ['input_tokens'], sale_usd: { input_tokens: '9.999' }, official_usd: { input_tokens: '10' } });
    expect(modelOfficialDiscount(prices)).toBeNull();
  });

  it('computes exact savings badges for GPT 6.3 Astra, Claude 5.6, and 5-bucket Kimi K3', () => {
    const astra63 = details({
      token_price_rules: [
        {
          conditions: ['输入长度≤272K'],
          sale_usd: { input_tokens: '5.0910000000', output_tokens: '25.4546000000', cache_read: '0.2546000000', cache_write: '6.3637000000' },
          official_usd: { input_tokens: '8', output_tokens: '40', cache_read: '0.4', cache_write: '10' },
        },
        {
          conditions: ['输入长度>272K'],
          sale_usd: { input_tokens: '10.1820000000', output_tokens: '38.1819000000', cache_read: '0.5092000000', cache_write: '12.7274000000' },
          official_usd: { input_tokens: '16', output_tokens: '60', cache_read: '0.8', cache_write: '20' },
        },
      ],
    });
    expect(modelSavingsBadge(astra63, { quoted: true })).toEqual({
      kind: 'quoted_savings',
      percent: 36,
      minPercent: 36,
      maxPercent: 36,
    });

    const opus56 = details({
      token_price_rules: [{
        conditions: [],
        sale_usd: { input_tokens: '3.1200000000', output_tokens: '15.6000000000', cache_read: '0.1560000000', cache_write_5m: '3.9000000000', cache_write_1h: '6.2400000000' },
        official_usd: { input_tokens: '4', output_tokens: '20', cache_read: '0.2', cache_write_5m: '5', cache_write_1h: '8' },
      }],
    });
    expect(modelSavingsBadge(opus56, { quoted: true })).toEqual({
      kind: 'quoted_savings',
      percent: 22,
      minPercent: 22,
      maxPercent: 22,
    });

    const kimiK3 = details({
      official_reference: {
        url: 'https://www.kimi.com/resources/kimi-k3-1-pro-pricing',
        checked_at: '2026-12-10',
        kind: 'official_snapshot',
        original_currency: 'CNY',
        original_units_per_usd: '6.63',
      },
      token_price_rules: [{
        conditions: [],
        sale_usd: { input_tokens: '2.7450980392', output_tokens: '13.7254901961', cache_read: '0.2745098039', cache_write_5m: '2.7450980392', cache_write_1h: '5.4901960784' },
        official_usd: { input_tokens: '3.0165912519', output_tokens: '15.0829562594', cache_read: '0.3016591252', cache_write_5m: '3.0165912519', cache_write_1h: '6.0331825038' },
      }],
    });
    expect(modelSavingsBadge(kimiK3)).toEqual({
      kind: 'official_savings',
      percent: 9,
      minPercent: 9,
      maxPercent: 9,
      officialDiscount: '9.1',
    });
  });
});
