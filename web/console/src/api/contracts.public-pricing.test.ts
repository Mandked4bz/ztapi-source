import { describe, expect, it } from 'vitest';
import { getPublicModelFamily, parsePricingEnvelope, parseUserModelCatalog } from './contracts';
import { managedPublicPricing } from '../features/home/public-pricing.fixture';
import { nativeImagePublicPricing } from '../features/models/native-image-pricing.fixture';

describe('managed anonymous pricing projection', () => {
  it('preserves all five native image token buckets and generation-only capabilities', () => {
    const [model] = parsePricingEnvelope(nativeImagePublicPricing).models;
    expect(model).toMatchObject({
      model_name: 'zt-gp-image-2',
      modality: 'image',
      provider_family: 'openai',
      vendor_name: 'OpenAI',
      supported_endpoint_types: ['images'],
      billing_rule: 'multi_dimension',
      billing_unit: 'usd_per_million_tokens',
      sale_usd: {},
    });
    expect(model.pricing_rules).toEqual(nativeImagePublicPricing.data[0].pricing_rules);
    expect(model.supported_options).toEqual({
      sizes: ['1024x1024'],
      qualities: ['low'],
      response_formats: ['b64_json'],
      min_count: 1,
      max_count: 1,
    });
    expect(model.image_sale).toBeUndefined();
  });

  it.each([true, false, undefined, 'true', 1])('preserves only a boolean vision capability (%j)', (supports_vision) => {
    const row = { ...managedPublicPricing.data[0], supports_vision };
    const account = { ...row, provider_name: row.vendor_name, protocol: 'openai_compatible', modality: 'text' };
    const expected = typeof supports_vision === 'boolean' ? supports_vision : undefined;
    expect(parsePricingEnvelope({ ...managedPublicPricing, data: [row] }).models[0].supports_vision).toBe(expected);
    expect(parseUserModelCatalog({ success: true, data: [row.model_name], catalog: [account] }).catalog[0].supports_vision).toBe(expected);
  });

  it.each(['official_snapshot', 'supplier_quoted_official'])('preserves optional %s reference metadata in public and authenticated catalogs', (kind) => {
    const official_reference = { url: 'https://example.com/pricing', checked_at: '2026-11-07', kind, note: '固定高峰基准' };
    const row = { ...managedPublicPricing.data[0], official_reference };
    expect(parsePricingEnvelope({ ...managedPublicPricing, data: [row] }).models[0]).toHaveProperty('official_reference', official_reference);
    const account = { ...row, provider_name: row.vendor_name, protocol: 'openai_compatible', modality: 'text' };
    expect(parseUserModelCatalog({ success: true, data: [row.model_name], catalog: [account] }).catalog[0]).toHaveProperty('official_reference', official_reference);
  });

  it.each(['javascript:alert(1)', 'data:text/html,test', 'https://key:secret@example.com/pricing'])('rejects unsafe public reference links: %s', (url) => {
    const row = { ...managedPublicPricing.data[0], official_reference: { url, checked_at: '2026-11-07', kind: 'official_snapshot', note: '' } };
    expect(() => parsePricingEnvelope({ ...managedPublicPricing, data: [row] })).toThrow();
  });

  it('preserves API family and exact dimensional prices for the actual 35-model schema', () => {
    const result = parsePricingEnvelope(managedPublicPricing);
    expect(result.models).toHaveLength(35);
    expect(result.models[0]).toMatchObject({
      provider_family: 'anthropic', vendor_name: 'Claude', owner_by: '',
      input_price_per_million: '1.3000000000', output_price_per_million: '6.5000000000',
      sale_usd: managedPublicPricing.data[0].sale_usd,
      billing_dimensions: managedPublicPricing.data[0].billing_dimensions,
    });
  });

  it('prefers API family over misleading model names and legacy owner fields', () => {
    expect(getPublicModelFamily('gpt-misleading', 'openai', 'anthropic')).toBe('Claude');
    expect(getPublicModelFamily('zt-gpt-public', '', 'openai')).toBe('OpenAI');
    expect(getPublicModelFamily('zt-gemini-public', '', 'google')).toBe('Gemini');
    expect(getPublicModelFamily('gpt-misleading', 'openai', 'qwen')).toBe('Qwen');
    expect(getPublicModelFamily('zt-gp-image-2', '')).toBe('OpenAI');
    expect(getPublicModelFamily('zt-deepseek-v4', '')).toBe('DeepSeek');
    expect(getPublicModelFamily('zt-kimi-k3', '')).toBe('Kimi');
    expect(getPublicModelFamily('zt-glm-5', '')).toBe('GLM');
  });

  it.each([
    { vendor_name: '' }, { provider_family: '' }, { input_price_per_million: '999' },
    { sale_usd: { input_tokens: '1.3' } }, { billing_dimensions: ['input_tokens'] },
    { output_price_per_million: '0' }, { supported_endpoint_types: ['unknown'] },
  ])('rejects incomplete managed prices rather than falling back to legacy ratios: %j', (overrides) => {
    expect(() => parsePricingEnvelope({ ...managedPublicPricing, data: [{ ...managedPublicPricing.data[0], ...overrides }] })).toThrow();
  });

  it('accepts the anonymous embedding schema without requiring a nonexistent modality field', () => {
    const row = { ...managedPublicPricing.data[0], model_name: 'zt-text-embedding-3-small',
      provider_family: 'openai', vendor_name: 'OpenAI', supported_endpoint_types: ['embeddings'],
      input_price_per_million: '0.0260000000', output_price_per_million: '0.0000000000',
      billing_dimensions: ['input_tokens'], sale_usd: { input_tokens: '0.0260000000' }, billing_rule: 'input_only',
    };
    expect(parsePricingEnvelope({ ...managedPublicPricing, data: [row] }).models[0]).toMatchObject({
      provider_family: 'openai', billing_dimensions: ['input_tokens'], sale_usd: { input_tokens: '0.0260000000' },
    });
  });

  it('accepts a published text model with both OpenAI and Anthropic endpoints', () => {
    const row = {
      ...managedPublicPricing.data[0],
      supported_endpoint_types: ['openai', 'anthropic'],
    };
    const publicModel = parsePricingEnvelope({ ...managedPublicPricing, data: [row] }).models[0];
    expect(publicModel.supported_endpoint_types).toEqual(['openai', 'anthropic']);

    const accountModel = {
      ...row, provider_name: row.vendor_name, protocol: 'openai_compatible', modality: 'text',
    };
    expect(parseUserModelCatalog({ success: true, data: [row.model_name], catalog: [accountModel] }).catalog[0].supported_endpoint_types)
      .toEqual(['openai', 'anthropic']);
  });

  it('still rejects unknown or media endpoints on text models', () => {
    for (const endpoint of ['unknown', 'images', 'video-tasks', 'embeddings']) {
      const row = { ...managedPublicPricing.data[0], supported_endpoint_types: ['openai', endpoint] };
      expect(() => parsePricingEnvelope({ ...managedPublicPricing, data: [row] })).toThrow();
    }
  });
});
