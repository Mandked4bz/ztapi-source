export interface AuthUser {
  id: number;
  username: string;
  role: number;
  group: string;
}

export interface AuthSessionData {
  access_token: string;
  expires_in: number;
  user: AuthUser;
  referral_bound?: boolean;
  ephemeral?: boolean;
  page?: 'topup' | 'billing';
}

export interface AuthCredentials {
  username: string;
  password: string;
  email?: string;
  verification_code?: string;
  captcha_id?: string;
  captcha_code?: string;
  invite_code?: string;
}

export * from './referral-contracts';

export interface RegistrationCaptcha {
  captcha_id: string;
  captcha_image: string;
}

export interface ApiSuccess<T> {
  success: true;
  data: T;
}

export interface ApiFailure {
  success: false;
  message: string;
}

export type ApiResponse<T> = ApiSuccess<T> | ApiFailure;

export interface PageEnvelope<T> {
  page: number;
  page_size: number;
  total: number;
  items: T[];
}

export type ModelConnectivityStatus = 'green' | 'standby' | 'yellow' | 'red' | 'gray';

export interface PricingModel {
  supports_vision?: boolean;
  connectivity_status?: ModelConnectivityStatus;
  connectivity_updated_at?: number;
  modality?: UserModelModality;
  provider_family?: string;
  vendor_name?: string;
  input_price_per_million?: string;
  output_price_per_million?: string;
  billing_dimensions?: string[];
  sale_usd?: Record<string, string>;
  official_usd?: Record<string, string>;
  official_reference?: OfficialPriceReference;
  billing_rule?: UserModelCatalogItem['billing_rule'];
  supported_endpoint_types?: UserModelEndpointType[];
  supported_options?: UserModelSupportedOptions;
  pricing_rules?: UserModelPricingRule[];
  token_price_rules?: UserModelTokenPriceRule[];
  order_rounding?: 'token_quota_guard_v1';
  billing_unit?: string;
  image_sale?: ImageSale;
  model_name: string;
  description: string;
  quota_type: 0 | 1;
  model_ratio: number;
  model_price: number;
  owner_by: string;
  completion_ratio: number;
  cache_ratio?: number;
  create_cache_ratio?: number;
  image_ratio?: number;
  audio_ratio?: number;
  audio_completion_ratio?: number;
  enable_groups: string[];
  billing_mode: string;
  billing_expr: string;
}

export interface PricingEnvelope {
  models: PricingModel[];
  group_ratio: Record<string, number>;
  usable_group: Record<string, string>;
  pricing_version: string;
}

export interface RuntimeStatus {
  quota_per_unit: number;
  usd_exchange_rate?: number;
  alipay_topup_cny_per_u?: number;
  alipay_topup_bonus_divisor?: number;
  display_fx?: DisplayFXReference;
}

export interface DisplayFXReference {
  cny_per_unit: string;
  rate_date: string;
  stale: boolean;
}

function displayFXReference(value: unknown): DisplayFXReference | undefined {
  if (!isRecord(value) || value.available !== true || value.source !== 'ecb_usd_cny_reference' ||
    typeof value.cny_per_unit !== 'string' || !/^\d+(?:\.\d+)?$/.test(value.cny_per_unit) ||
    !finiteNumber(Number(value.cny_per_unit)) || Number(value.cny_per_unit) < 1 || Number(value.cny_per_unit) > 20 ||
    typeof value.rate_date !== 'string' || !/^\d{4}-\d{2}-\d{2}$/.test(value.rate_date)) return undefined;
  return { cny_per_unit: value.cny_per_unit, rate_date: value.rate_date, stale: value.stale === true };
}

export interface UserTopUp {
  id: number;
  amount: number;
  money: number;
  trade_no: string;
  payment_provider: string;
  payment_method: string;
  create_time: number;
  complete_time: number;
  status: string;
}

export type PublicModelFamily = 'OpenAI' | 'Claude' | 'Gemini' | 'DeepSeek' | 'GLM' | 'Kimi' | 'Qwen';

export type UserModelProtocol =
  | 'openai_compatible'
  | 'anthropic'
  | 'gemini';

export type UserModelModality = 'text' | 'embedding' | 'image' | 'video';

export type UserModelEndpointType =
  | 'openai'
  | 'openai-response'
  | 'embeddings'
  | 'anthropic'
  | 'gemini'
  | 'images'
  | 'video-tasks';

export interface UserModelAllowedImageRequest {
  image_operation: 'generation' | 'edit';
  size: string;
  quality: string;
  resolution: string;
}

export interface UserModelSupportedOptions {
  sizes?: string[];
  qualities?: string[];
  render_options?: UserModelImageRenderOption[];
  allowed_requests?: readonly UserModelAllowedImageRequest[];
  response_formats?: string[];
  min_count?: number;
  max_count?: number;
  supports_edits?: boolean;
  edit_input?: {
    max_files: number;
    max_bytes: number;
    max_total_bytes: number;
    mime_types: string[];
  };
  resolutions?: string[];
  duration_seconds?: number[];
  supports_video_input?: boolean;
}

export interface UserModelImageRenderOption {
  aspect_ratio: string;
  resolution: string;
  size: string;
  quality: string;
}

export interface UserModelPricingRule {
  id: string;
  conditions: Record<string, string>;
  billing_unit: string;
  sale_usd: Record<string, string>;
  official_usd?: Record<string, string>;
}

export interface UserModelTokenPriceRule {
  conditions: string[];
  sale_usd: Record<string, string>;
  official_usd?: Record<string, string>;
}

export interface OfficialPriceReference {
  url: string;
  checked_at: string;
  kind: 'official_snapshot' | 'supplier_quoted_official';
  note?: string;
  original_currency?: 'USD' | 'CNY';
  original_units_per_usd?: string;
}

export interface ImageSale {
  version: 1 | 2;
  billing_unit: 'usd_per_image';
  base_prices: Record<'1K' | '2K', string> & Partial<Record<'4K', string>>;
  allowed_requests?: readonly { image_operation: 'generation' | 'edit'; size: string; quality: string; resolution: string }[];
  max_prompt_tokens?: number;
  max_reference_images?: number;
  max_images?: number;
  included_prompt_tokens: number;
  prompt_block_tokens: number;
  prompt_block_price: string;
  included_reference_units: number;
  reference_unit_pixels: number;
  reference_unit_price: string;
}

export interface UserModelCatalogItem {
  supports_vision?: boolean;
  connectivity_status?: ModelConnectivityStatus;
  connectivity_updated_at?: number;
  modality: UserModelModality;
  model_name: string;
  provider_family: string;
  provider_name: string;
  protocol: UserModelProtocol;
  enable_groups: string[];
  supported_endpoint_types: UserModelEndpointType[];
  input_price_per_million: string;
  output_price_per_million: string;
  billing_dimensions: string[];
  sale_usd: Record<string, string>;
  official_usd?: Record<string, string>;
  official_reference?: OfficialPriceReference;
  billing_rule: 'token' | 'multi_dimension' | 'input_only' | 'per_image';
  pricing_version: string;
  supported_options?: UserModelSupportedOptions;
  pricing_rules?: UserModelPricingRule[];
  token_price_rules?: UserModelTokenPriceRule[];
  order_rounding?: 'token_quota_guard_v1';
  billing_unit?: string;
  image_sale?: ImageSale;
}

export interface UserModelCatalogEnvelope {
  models: string[];
  catalog: UserModelCatalogItem[];
  display_cny_per_unit?: number;
  display_fx?: DisplayFXReference;
}

const yunxinNativeImageIDs = new Set([
  'zt-gp-image-2', 'zt-gpt-image-2.5-flare', 'zt-gpt-image-2.5-sunburst',
]);

export const yunxinNativeImageDefaults = { size: '1024x1024', quality: 'low' } as const;

export function defaultYunxinNativeImageRenderOption(options: readonly UserModelImageRenderOption[]) {
  const { size, quality } = yunxinNativeImageDefaults;
  return options.find((option) => option.size === size && option.quality === quality) ??
    options.find((option) => option.quality === quality) ?? options[0];
}

export function isYunxinNativeImageModel(model: {
  model_name?: unknown;
  modality?: unknown;
  billing_unit?: unknown;
} | null | undefined): boolean {
  return model?.modality === 'image' && model.billing_unit === 'usd_per_million_tokens' &&
    typeof model.model_name === 'string' && yunxinNativeImageIDs.has(model.model_name);
}

export interface UserLogItem {
  timestamp: number;
  request_id: string;
  model: string;
  status: 'success' | 'error' | 'info';
  latency: number;
  prompt_tokens: number;
  completion_tokens: number;
  total_tokens: number;
  billed_amount: number;
  error_code?: string;
}

export interface UserLogStat {
  rpm: number;
  tpm: number;
}

export interface UserToken {
  id: number;
  status: number;
  name: string;
  created_time: number;
  accessed_time: number;
  expired_time: number;
  remain_quota: number;
  unlimited_quota: boolean;
  model_limits_enabled: boolean;
  model_limits: string;
  allow_ips: string;
  key_prefix: string;
  /** False for keys created before keys were stored encrypted. */
  key_copyable: boolean;
}

export interface CreatedToken {
  id: number;
  key: string;
  key_prefix: string;
  key_copyable: boolean;
}

export interface USDTTopUpInfo {
  enabled: boolean;
  network: 'tron-mainnet';
  asset: 'USDT';
  minimum_top_up: number;
  order_ttl_seconds: number;
}

export type USDTTopUpOrderStatus =
  | 'pending'
  | 'confirming'
  | 'settled'
  | 'expired'
  | 'manual_review';

export interface USDTTopUpOrder {
  id: number;
  trade_no: string;
  credit_units: number;
  bonus_credit_units: string;
  total_credit_units: string;
  pay_amount: string;
  receiving_address: string;
  network: 'tron-mainnet';
  asset: 'USDT';
  expires_at: number;
  status: USDTTopUpOrderStatus;
  tx_id?: string;
  settled_at?: number;
  review_reason?: string;
}

export class DataContractError extends Error {
  constructor() {
    super('Unexpected API response.');
    this.name = 'DataContractError';
  }
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value);
}

function finiteNumber(value: unknown): value is number {
  return typeof value === 'number' && Number.isFinite(value);
}

function integer(value: unknown): value is number {
  return finiteNumber(value) && Number.isInteger(value);
}

function nonNegativeInteger(value: unknown): value is number {
  return integer(value) && value >= 0;
}

function requiredString(value: unknown): value is string {
  return typeof value === 'string' && value.trim().length > 0;
}

function positiveDecimalString(value: unknown): value is string {
  return (
    typeof value === 'string' &&
    /^(?:0|[1-9]\d*)(?:\.\d+)?$/.test(value) &&
    Number.isFinite(Number(value)) &&
    Number(value) > 0
  );
}

function canonicalDecimalString(value: string) {
  const [integerPart, fractionPart = ''] = value.split('.');
  const trimmedFraction = fractionPart.replace(/0+$/, '');
  return trimmedFraction.length > 0
    ? `${integerPart}.${trimmedFraction}`
    : integerPart;
}

function parseRequiredStringArray(value: unknown): string[] {
  if (
    !Array.isArray(value) ||
    value.length === 0 ||
    value.some((item) => !requiredString(item))
  ) {
    throw new DataContractError();
  }
  return [...value];
}

function parseStringArray(value: unknown): string[] {
  if (!Array.isArray(value) || value.some((item) => !requiredString(item))) {
    throw new DataContractError();
  }
  return [...value];
}

function parseRequiredStringRecord(value: unknown): Record<string, string> {
  if (!isRecord(value)) {
    throw new DataContractError();
  }
  const result: Record<string, string> = {};
  for (const [key, entry] of Object.entries(value)) {
    if (!requiredString(key) || !requiredString(entry)) {
      throw new DataContractError();
    }
    result[key] = entry;
  }
  return result;
}

function parseDecimalStringRecord(value: unknown, explicitlyFreeDimension?: string): Record<string, string> {
  if (!isRecord(value)) {
    throw new DataContractError();
  }

  const result: Record<string, string> = {};
  for (const [key, entry] of Object.entries(value)) {
    const explicitZero = key === explicitlyFreeDimension && typeof entry === 'string' && /^0(?:\.0+)?$/.test(entry);
    if (!requiredString(key) || (!positiveDecimalString(entry) && !explicitZero)) {
      throw new DataContractError();
    }
    result[key] = entry;
  }
  return result;
}

function parseOfficialPriceReference(value: unknown): OfficialPriceReference | undefined {
  if (value === undefined) return undefined;
  if (!isRecord(value) || !requiredString(value.url) || !requiredString(value.checked_at) ||
    !['official_snapshot', 'supplier_quoted_official'].includes(String(value.kind)) ||
    (value.note !== undefined && typeof value.note !== 'string') ||
    !/^\d{4}-\d{2}-\d{2}(?:T.*)?$/.test(value.checked_at) || !Number.isFinite(Date.parse(value.checked_at))) {
    throw new DataContractError();
  }
  let url: URL;
  try { url = new URL(value.url); } catch { throw new DataContractError(); }
  if (url.protocol !== 'https:' || url.username || url.password) throw new DataContractError();
  const hasOriginalCurrency = value.original_currency !== undefined || value.original_units_per_usd !== undefined;
  const validOriginalCurrency = hasOriginalCurrency &&
    ['USD', 'CNY'].includes(String(value.original_currency)) && positiveDecimalString(value.original_units_per_usd) &&
    (value.original_currency !== 'USD' || Number(value.original_units_per_usd) === 1);
  return {
    url: value.url,
    checked_at: value.checked_at,
    kind: value.kind as OfficialPriceReference['kind'],
    ...(typeof value.note === 'string' ? { note: value.note } : {}),
    ...(validOriginalCurrency ? {
      original_currency: value.original_currency as 'USD' | 'CNY',
      original_units_per_usd: value.original_units_per_usd as string,
    } : {}),
  };
}

function parseImageSale(value: unknown): ImageSale | undefined {
  if (value === undefined) return undefined;
  if (isRecord(value) && value.version === 2) {
    const { allowed_requests: requests, max_prompt_tokens, max_reference_images, max_images, ...base } = value;
    if (!isRecord(base.base_prices) || Object.keys(base.base_prices).length !== 2 ||
      !['1K', '2K'].every((key) => positiveDecimalString((base.base_prices as Record<string, unknown>)[key]) && canonicalDecimalString((base.base_prices as Record<string, string>)[key]) === '0.3') ||
      max_prompt_tokens !== 2000 || max_reference_images !== 1 || max_images !== 1 ||
      !Array.isArray(requests) || requests.length === 0 || requests.some((r) => !isRecord(r) ||
        Object.keys(r).length !== 4 || r.quality !== 'low' ||
        !((r.size === '1024x1024' && r.resolution === '1K' && ['generation', 'edit'].includes(String(r.image_operation))) ||
          (r.size === '1152x2048' && r.resolution === '2K' && r.image_operation === 'generation'))) ||
      new Set(requests.map((r) => `${r.image_operation}/${r.size}/${r.quality}/${r.resolution}`)).size !== requests.length) throw new DataContractError();
    const legacy = parseImageSale({ ...base, version: 1, base_prices: { ...base.base_prices, '4K': '0.60' } })!;
    if (legacy.included_prompt_tokens !== 2000 || legacy.included_reference_units !== 1 || legacy.reference_unit_pixels !== 4194304) throw new DataContractError();
    return { ...legacy, version: 2, base_prices: { '1K': '0.30', '2K': '0.30' },
      allowed_requests: requests, max_prompt_tokens, max_reference_images, max_images };
  }
  const fields = ['version', 'billing_unit', 'base_prices', 'included_prompt_tokens',
    'prompt_block_tokens', 'prompt_block_price', 'included_reference_units',
    'reference_unit_pixels', 'reference_unit_price'];
  const basePrices = isRecord(value) ? value.base_prices : undefined;
  if (!isRecord(value) || Object.keys(value).length !== fields.length ||
    Object.keys(value).some((key) => !fields.includes(key)) || value.version !== 1 ||
    value.billing_unit !== 'usd_per_image' || !isRecord(basePrices) ||
    Object.keys(basePrices).length !== 3 ||
    !['1K', '2K', '4K'].every((resolution) => positiveDecimalString(basePrices[resolution])) ||
    !integer(value.included_prompt_tokens) || value.included_prompt_tokens <= 0 ||
    !integer(value.prompt_block_tokens) || value.prompt_block_tokens <= 0 ||
    !positiveDecimalString(value.prompt_block_price) ||
    !integer(value.included_reference_units) || value.included_reference_units < 0 ||
    !integer(value.reference_unit_pixels) || value.reference_unit_pixels <= 0 ||
    !positiveDecimalString(value.reference_unit_price)) {
    throw new DataContractError();
  }
  return {
    version: 1, billing_unit: 'usd_per_image',
    base_prices: { '1K': basePrices['1K'] as string, '2K': basePrices['2K'] as string, '4K': basePrices['4K'] as string },
    included_prompt_tokens: value.included_prompt_tokens,
    prompt_block_tokens: value.prompt_block_tokens,
    prompt_block_price: value.prompt_block_price,
    included_reference_units: value.included_reference_units,
    reference_unit_pixels: value.reference_unit_pixels,
    reference_unit_price: value.reference_unit_price,
  };
}

function parseModelConnectivity(value: Record<string, unknown>) {
  const status = value.connectivity_status === undefined ? 'gray' : value.connectivity_status;
  const updatedAt = value.connectivity_updated_at;
  if (!['green', 'standby', 'yellow', 'red', 'gray'].includes(status as string) ||
    (updatedAt !== undefined && (typeof updatedAt !== 'number' || !Number.isSafeInteger(updatedAt) || updatedAt < 0))) {
    throw new DataContractError();
  }
  return {
    connectivity_status: status as ModelConnectivityStatus,
    ...(updatedAt !== undefined ? { connectivity_updated_at: updatedAt as number } : {}),
  };
}

function parseUserModelCatalogItem(value: unknown): UserModelCatalogItem {
  if (!isRecord(value)) {
    throw new DataContractError();
  }

  const forbiddenFields = [
    'source_model',
    'channel_id',
    'channel_ids',
    'price_source_id',
    'evidence_id',
  ];
  if (forbiddenFields.some((field) => field in value)) {
    throw new DataContractError();
  }

  const protocol = value.protocol;
  const endpointTypes = parseRequiredStringArray(value.supported_endpoint_types);
  const enableGroups = parseRequiredStringArray(value.enable_groups);
  const modality = value.modality ?? 'text';
  const media = modality === 'image' || modality === 'video';
  const billingDimensions = media
    ? parseStringArray(value.billing_dimensions)
    : parseRequiredStringArray(value.billing_dimensions);
  const saleUSD = parseDecimalStringRecord(value.sale_usd);
  const officialUSD = value.official_usd === undefined ? {} : parseDecimalStringRecord(value.official_usd);
  const officialReference = parseOfficialPriceReference(value.official_reference);
  const hasTokenTiers = value.token_price_rules !== undefined;
  const imageSale = parseImageSale(value.image_sale);
  const inputPrice = value.input_price_per_million === undefined && imageSale ? '' : value.input_price_per_million;
  const outputPrice = value.output_price_per_million === undefined && imageSale ? '' : value.output_price_per_million;
  const billingRule = value.billing_rule;
  const isEmbedding = modality === 'embedding';
  const allowedEndpoints: Record<UserModelProtocol, UserModelEndpointType[]> = {
    openai_compatible: ['openai', 'openai-response', 'embeddings', 'images', 'video-tasks'],
    anthropic: ['anthropic'],
    gemini: ['gemini'],
  };
  const allowedForModality = modality === 'text' && protocol === 'openai_compatible'
    ? ['openai', 'openai-response', 'anthropic']
    : allowedEndpoints[protocol as UserModelProtocol];
  if (
    !requiredString(value.model_name) ||
    !requiredString(value.provider_family) ||
    !requiredString(value.provider_name) ||
    !['openai_compatible', 'anthropic', 'gemini'].includes(String(protocol)) ||
    endpointTypes.some((endpoint) => !allowedForModality.includes(endpoint as UserModelEndpointType)) ||
    (modality === 'text' && protocol === 'openai_compatible' && endpointTypes.includes('anthropic') && !endpointTypes.includes('openai')) ||
    new Set(endpointTypes).size !== endpointTypes.length ||
    !['text', 'embedding', 'image', 'video'].includes(String(modality)) ||
    (endpointTypes.includes('embeddings') !== isEmbedding) ||
    (isEmbedding && (endpointTypes.length !== 1 || endpointTypes[0] !== 'embeddings')) ||
    (modality === 'image' && (endpointTypes.length !== 1 || endpointTypes[0] !== 'images')) ||
    (modality === 'video' && (endpointTypes.length !== 1 || endpointTypes[0] !== 'video-tasks')) ||
    ((modality === 'text' || isEmbedding) && endpointTypes.some((endpoint) => endpoint === 'images' || endpoint === 'video-tasks')) ||
    typeof inputPrice !== 'string' ||
    (media || hasTokenTiers ? inputPrice !== '' : !positiveDecimalString(inputPrice)) ||
    typeof outputPrice !== 'string' ||
    (media || hasTokenTiers ? outputPrice !== '' : isEmbedding ? !/^0(?:\.0+)?$/.test(outputPrice) : !positiveDecimalString(outputPrice)) ||
    (imageSale && modality !== 'image') ||
    !(imageSale ? billingRule === 'per_image' : ['token', 'multi_dimension', 'input_only'].includes(String(billingRule))) ||
    !requiredString(value.pricing_version)
  ) {
    throw new DataContractError();
  }

  if (media) {
    if (
      hasTokenTiers ||
      (imageSale
        ? billingDimensions.length !== 1 || billingDimensions[0] !== 'images' ||
          Object.keys(saleUSD).length !== 1 || !saleUSD.images ||
          canonicalDecimalString(saleUSD.images) !== canonicalDecimalString(imageSale.base_prices['1K']) ||
          value.billing_unit !== imageSale.billing_unit
        : billingDimensions.length !== 0 || Object.keys(saleUSD).length !== 0 || billingRule !== 'multi_dimension') ||
      !requiredString(value.billing_unit) ||
      !isRecord(value.supported_options) ||
      !Array.isArray(value.pricing_rules) ||
      value.pricing_rules.length === 0
    ) {
      throw new DataContractError();
    }
    const options = value.supported_options;
    const supportedOptions: UserModelSupportedOptions = {};
    if (modality === 'image') {
      supportedOptions.sizes = parseRequiredStringArray(options.sizes);
      supportedOptions.qualities = parseRequiredStringArray(options.qualities);
      if (options.render_options !== undefined) {
        const separateQuality = isYunxinNativeImageModel(value);
        const seenDisplayOptions = new Set<string>();
        const seenUpstreamOptions = new Set<string>();
        if (!Array.isArray(options.render_options) || options.render_options.length === 0 || options.render_options.some((option) => {
          if (!isRecord(option) || !requiredString(option.aspect_ratio) || !requiredString(option.resolution) || !requiredString(option.size) || !requiredString(option.quality)) {
            return true;
          }
          if (!supportedOptions.sizes?.includes(option.size) || !supportedOptions.qualities?.includes(option.quality)) {
            return true;
          }
          const displayKey = `${option.aspect_ratio}\u0000${option.resolution}`;
          const upstreamKey = `${option.size}\u0000${option.quality}`;
          // Native images choose quality independently of the display size.
          if ((!separateQuality && seenDisplayOptions.has(displayKey)) || seenUpstreamOptions.has(upstreamKey)) {
            return true;
          }
          seenDisplayOptions.add(displayKey);
          seenUpstreamOptions.add(upstreamKey);
          return false;
        })) {
          throw new DataContractError();
        }
        supportedOptions.render_options = options.render_options.map((option) => ({
          aspect_ratio: String((option as Record<string, unknown>).aspect_ratio),
          resolution: String((option as Record<string, unknown>).resolution),
          size: String((option as Record<string, unknown>).size),
          quality: String((option as Record<string, unknown>).quality),
        }));
      }
      supportedOptions.response_formats = parseRequiredStringArray(options.response_formats);
      if (!integer(options.min_count) || !integer(options.max_count) || options.min_count < 1 || options.max_count < options.min_count || options.max_count > 10) {
        throw new DataContractError();
      }
      if ('resolutions' in options || 'duration_seconds' in options || 'supports_video_input' in options || (options.supports_edits !== undefined && typeof options.supports_edits !== 'boolean')) {
        throw new DataContractError();
      }
      supportedOptions.min_count = options.min_count;
      supportedOptions.max_count = options.max_count;
      const supportsEdits = options.supports_edits === true;
      if (options.edit_input !== undefined && (!supportsEdits || !isRecord(options.edit_input))) {
        throw new DataContractError();
      }
      if (supportsEdits) {
        if (!isRecord(options.edit_input) || !integer(options.edit_input.max_files) || options.edit_input.max_files < 1 || options.edit_input.max_files > 15 || !integer(options.edit_input.max_bytes) || options.edit_input.max_bytes <= 0 || !integer(options.edit_input.max_total_bytes) || options.edit_input.max_total_bytes < options.edit_input.max_bytes || !Array.isArray(options.edit_input.mime_types) || options.edit_input.mime_types.length === 0 || options.edit_input.mime_types.some((mime) => !requiredString(mime))) {
          throw new DataContractError();
        }
        supportedOptions.supports_edits = true;
        supportedOptions.edit_input = {
          max_files: options.edit_input.max_files,
          max_bytes: options.edit_input.max_bytes,
          max_total_bytes: options.edit_input.max_total_bytes,
          mime_types: [...options.edit_input.mime_types],
        };
      }
      if (options.allowed_requests !== undefined) {
        if (!Array.isArray(options.allowed_requests) || options.allowed_requests.length === 0) {
          throw new DataContractError();
        }
        const parsedAllowed: UserModelAllowedImageRequest[] = options.allowed_requests.map((entry) => {
          if (
            !isRecord(entry) ||
            (entry.image_operation !== 'generation' && entry.image_operation !== 'edit') ||
            !requiredString(entry.size) ||
            !requiredString(entry.quality) ||
            !requiredString(entry.resolution) ||
            !supportedOptions.sizes?.includes(entry.size) ||
            !supportedOptions.qualities?.includes(entry.quality) ||
            (entry.image_operation === 'edit' && !supportsEdits)
          ) {
            throw new DataContractError();
          }
          if (
            supportedOptions.render_options &&
            !supportedOptions.render_options.some(
              (ro) => ro.size === entry.size && ro.quality === entry.quality && ro.resolution === entry.resolution,
            )
          ) {
            throw new DataContractError();
          }
          return {
            image_operation: entry.image_operation,
            size: entry.size,
            quality: entry.quality,
            resolution: entry.resolution,
          };
        });
        supportedOptions.allowed_requests = parsedAllowed;
      }
    } else {
      supportedOptions.resolutions = parseRequiredStringArray(options.resolutions);
      if (!Array.isArray(options.duration_seconds) || options.duration_seconds.length === 0 || options.duration_seconds.some((duration) => !integer(duration) || duration <= 0) || typeof options.supports_video_input !== 'boolean') {
        throw new DataContractError();
      }
      if ('sizes' in options || 'qualities' in options || 'render_options' in options || 'response_formats' in options || 'min_count' in options || 'max_count' in options) {
        throw new DataContractError();
      }
      supportedOptions.duration_seconds = [...options.duration_seconds];
      supportedOptions.supports_video_input = options.supports_video_input;
    }
    if (imageSale?.version === 2) {
      const approved = imageSale.allowed_requests!;
      supportedOptions.sizes = supportedOptions.sizes?.filter((size) => approved.some((r) => r.size === size));
      supportedOptions.qualities = supportedOptions.qualities?.filter((quality) => approved.some((r) => r.quality === quality));
      supportedOptions.render_options = supportedOptions.render_options?.filter((o) => approved.some((r) => r.size === o.size && r.quality === o.quality && r.resolution === o.resolution));
      supportedOptions.min_count = supportedOptions.max_count = 1;
      if (supportedOptions.edit_input) supportedOptions.edit_input.max_files = 1;
      if (!approved.some((r) => r.image_operation === 'edit')) {
        supportedOptions.supports_edits = false;
        delete supportedOptions.edit_input;
      }
    }
    const pricingRules = value.pricing_rules.map((rule): UserModelPricingRule => {
      if (!isRecord(rule) || !requiredString(rule.id) || !requiredString(rule.billing_unit)) {
        throw new DataContractError();
      }
      const conditions = parseRequiredStringRecord(rule.conditions);
      const ruleSaleUSD = parseDecimalStringRecord(rule.sale_usd);
      const ruleOfficialUSD = rule.official_usd === undefined ? {} : parseDecimalStringRecord(rule.official_usd);
      if (
        Object.keys(conditions).length === 0 ||
        Object.keys(ruleSaleUSD).length === 0 ||
        Object.keys(ruleOfficialUSD).some((dimension) => !(dimension in ruleSaleUSD)) ||
        (value.billing_unit !== 'mixed' && rule.billing_unit !== value.billing_unit)
      ) {
        throw new DataContractError();
      }
      return { id: rule.id, conditions, billing_unit: rule.billing_unit, sale_usd: ruleSaleUSD,
        ...(rule.official_usd !== undefined ? { official_usd: ruleOfficialUSD } : {}) };
    });
    if (imageSale) {
      const expectedConditions: Record<string, string>[] = imageSale.version === 2
        ? imageSale.allowed_requests!.map((allowed) => ({ ...allowed }))
        : Object.keys(imageSale.base_prices).map((resolution) => ({ resolution }));
      const conditionKey = (conditions: Record<string, string>) => JSON.stringify(Object.entries(conditions).sort(([a], [b]) => a.localeCompare(b)));
      const approvedConditions = new Set(expectedConditions.map(conditionKey));
      if (pricingRules.length !== approvedConditions.size ||
      new Set(pricingRules.map((rule) => conditionKey(rule.conditions))).size !== approvedConditions.size ||
      pricingRules.some((rule) => {
        const resolution = rule.conditions.resolution;
        return !approvedConditions.has(conditionKey(rule.conditions)) ||
          !Object.prototype.hasOwnProperty.call(imageSale.base_prices, resolution) ||
          Object.keys(rule.sale_usd).length !== 1 || !rule.sale_usd.images ||
          canonicalDecimalString(rule.sale_usd.images) !== canonicalDecimalString(imageSale.base_prices[resolution as keyof ImageSale['base_prices']]!);
      })) {
        throw new DataContractError();
      }
    }
    return {
      ...parseModelConnectivity(value),
      ...(typeof value.supports_vision === 'boolean' ? { supports_vision: value.supports_vision } : {}),
      modality: modality as UserModelModality,
      model_name: value.model_name,
      provider_family: value.provider_family,
      provider_name: value.provider_name,
      protocol: protocol as UserModelProtocol,
      enable_groups: enableGroups,
      supported_endpoint_types: endpointTypes as UserModelEndpointType[],
      input_price_per_million: inputPrice,
      output_price_per_million: outputPrice,
      billing_dimensions: billingDimensions,
      sale_usd: saleUSD,
      ...(value.official_usd !== undefined ? { official_usd: officialUSD } : {}),
      ...(officialReference ? { official_reference: officialReference } : {}),
      billing_rule: billingRule as UserModelCatalogItem['billing_rule'],
      pricing_version: value.pricing_version,
      supported_options: supportedOptions,
      pricing_rules: pricingRules,
      billing_unit: value.billing_unit,
      ...(imageSale ? { image_sale: imageSale } : {}),
    };
  }

  const dimensionSet = new Set(billingDimensions);
  const saleDimensions = Object.keys(saleUSD);
  const officialDimensions = Object.keys(officialUSD);
  if (hasTokenTiers && (isEmbedding || !Array.isArray(value.token_price_rules) || value.token_price_rules.length === 0)) {
    throw new DataContractError();
  }
  const tokenPriceRules: UserModelTokenPriceRule[] | undefined = hasTokenTiers
    ? (value.token_price_rules as unknown[]).map((rule, _index, tiers) => {
      if (!isRecord(rule) || ![2, 3].includes(Object.keys(rule).length) ||
        Object.keys(rule).some((key) => !['conditions', 'sale_usd', 'official_usd'].includes(key)) ||
        !Object.prototype.hasOwnProperty.call(rule, 'conditions') ||
        !Object.prototype.hasOwnProperty.call(rule, 'sale_usd')) {
        throw new DataContractError();
      }
      const conditions = parseStringArray(rule.conditions);
      const freeDimension = value.model_name === 'zt-glm-5.2' && value.provider_family === 'glm' &&
        protocol === 'openai_compatible' && tiers.length === 1 && conditions.length === 0 ? 'cache_write_5m' : undefined;
      const ruleSaleUSD = parseDecimalStringRecord(rule.sale_usd, freeDimension);
      const ruleOfficialUSD = rule.official_usd === undefined ? {} : parseDecimalStringRecord(rule.official_usd);
      if (
        new Set(conditions).size !== conditions.length ||
        Object.keys(ruleSaleUSD).length !== dimensionSet.size ||
        Object.keys(ruleSaleUSD).some((dimension) => !dimensionSet.has(dimension)) ||
        Object.keys(ruleOfficialUSD).some((dimension) => !dimensionSet.has(dimension))
      ) {
        throw new DataContractError();
      }
      return { conditions, sale_usd: ruleSaleUSD,
        ...(rule.official_usd !== undefined ? { official_usd: ruleOfficialUSD } : {}) };
    })
    : undefined;
  if (tokenPriceRules && new Set(tokenPriceRules.map((rule) => JSON.stringify([...rule.conditions].sort()))).size !== tokenPriceRules.length) {
    throw new DataContractError();
  }
  const expectedBillingRule =
    isEmbedding ? 'input_only' : billingDimensions.length === 2 &&
    billingDimensions[0] === 'input_tokens' &&
    billingDimensions[1] === 'output_tokens'
      ? 'token'
      : 'multi_dimension';
  if (
    (isEmbedding && (billingDimensions.length !== 1 || billingDimensions[0] !== 'input_tokens')) ||
    dimensionSet.size !== billingDimensions.length ||
    officialDimensions.some((dimension) => !dimensionSet.has(dimension)) ||
    (hasTokenTiers ? saleDimensions.length !== 0 :
      saleDimensions.length !== dimensionSet.size ||
      saleDimensions.some((dimension) => !dimensionSet.has(dimension)) ||
      !saleUSD.input_tokens ||
      (!isEmbedding && !saleUSD.output_tokens) ||
      canonicalDecimalString(inputPrice) !== canonicalDecimalString(saleUSD.input_tokens) ||
      (!isEmbedding && canonicalDecimalString(outputPrice) !== canonicalDecimalString(saleUSD.output_tokens))) ||
    billingRule !== expectedBillingRule
  ) {
    throw new DataContractError();
  }

  return {
    ...parseModelConnectivity(value),
    ...(typeof value.supports_vision === 'boolean' ? { supports_vision: value.supports_vision } : {}),
    modality: modality as UserModelModality,
    model_name: value.model_name,
    provider_family: value.provider_family,
    provider_name: value.provider_name,
    protocol: protocol as UserModelProtocol,
    enable_groups: enableGroups,
    supported_endpoint_types: endpointTypes as UserModelEndpointType[],
    input_price_per_million: inputPrice,
    output_price_per_million: outputPrice,
    billing_dimensions: billingDimensions,
    sale_usd: saleUSD,
    ...(value.official_usd !== undefined ? { official_usd: officialUSD } : {}),
    ...(officialReference ? { official_reference: officialReference } : {}),
    billing_rule: billingRule as UserModelCatalogItem['billing_rule'],
    pricing_version: value.pricing_version,
    token_price_rules: tokenPriceRules,
    ...(modality === 'text' && value.order_rounding === 'token_quota_guard_v1'
      ? { order_rounding: value.order_rounding } as const : {}),
  };
}

export function parseUserModelCatalog(value: unknown): UserModelCatalogEnvelope {
  if (!isRecord(value) || value.success !== true || !Array.isArray(value.data)) {
    throw new DataContractError();
  }

  const models = value.data.map((model) => {
    if (!requiredString(model)) {
      throw new DataContractError();
    }
    return model;
  });
  if (!Array.isArray(value.catalog)) {
    throw new DataContractError();
  }
  const catalog = value.catalog.map(parseUserModelCatalogItem);
  const modelNames = new Set(models);
  const catalogNames = new Set(catalog.map((item) => item.model_name));
  if (
    modelNames.size !== models.length ||
    catalogNames.size !== catalog.length ||
    modelNames.size !== catalogNames.size ||
    [...modelNames].some((model) => !catalogNames.has(model))
  ) {
    throw new DataContractError();
  }

  return { models, catalog,
    ...(displayFXReference(value.display_fx) ? { display_fx: displayFXReference(value.display_fx) } : {}),
    ...(finiteNumber(value.display_cny_per_unit) && value.display_cny_per_unit >= 0.000001 && value.display_cny_per_unit <= 1_000_000
      ? { display_cny_per_unit: value.display_cny_per_unit } : {}),
  };
}

export function parseAuthUser(value: unknown): AuthUser {
  if (!isRecord(value)) {
    throw new DataContractError();
  }

  if (
    !integer(value.id) ||
    value.id <= 0 ||
    !requiredString(value.username) ||
    !integer(value.role) ||
    typeof value.group !== 'string'
  ) {
    throw new DataContractError();
  }

  return {
    id: value.id,
    username: value.username,
    role: value.role,
    group: value.group,
  };
}

export function parseUSDTTopUpInfo(value: unknown): USDTTopUpInfo {
  if (
    !isRecord(value) ||
    typeof value.enable_usdt_trc20_topup !== 'boolean' ||
    value.usdt_trc20_network !== 'tron-mainnet' ||
    value.usdt_trc20_asset !== 'USDT' ||
    !integer(value.usdt_trc20_min_topup) ||
    value.usdt_trc20_min_topup < 1 ||
    !integer(value.usdt_trc20_order_ttl_seconds) ||
    value.usdt_trc20_order_ttl_seconds < 1
  ) {
    throw new DataContractError();
  }

  return {
    enabled: value.enable_usdt_trc20_topup,
    network: value.usdt_trc20_network,
    asset: value.usdt_trc20_asset,
    minimum_top_up: value.usdt_trc20_min_topup,
    order_ttl_seconds: value.usdt_trc20_order_ttl_seconds,
  };
}

export function parseUSDTTopUpOrder(value: unknown): USDTTopUpOrder {
  if (!isRecord(value)) {
    throw new DataContractError();
  }

  const status = value.status;
  const txID = value.tx_id;
  const settledAt = value.settled_at;
  const reviewReason = value.review_reason;
  if (
    !integer(value.id) ||
    value.id < 1 ||
    !requiredString(value.trade_no) ||
    !integer(value.credit_units) ||
    value.credit_units < 1 ||
    typeof value.bonus_credit_units !== 'string' ||
    !/^\d+\.\d{2}$/.test(value.bonus_credit_units) ||
    typeof value.total_credit_units !== 'string' ||
    !/^\d+\.\d{2}$/.test(value.total_credit_units) ||
    typeof value.pay_amount !== 'string' ||
    !/^\d+\.\d{2}$/.test(value.pay_amount) ||
    !requiredString(value.receiving_address) ||
    value.network !== 'tron-mainnet' ||
    value.asset !== 'USDT' ||
    !integer(value.expires_at) ||
    value.expires_at < 1 ||
    !['pending', 'confirming', 'settled', 'expired', 'manual_review'].includes(String(status)) ||
    (txID !== undefined && typeof txID !== 'string') ||
    (settledAt !== undefined && (!integer(settledAt) || settledAt < 1)) ||
    (reviewReason !== undefined && typeof reviewReason !== 'string')
  ) {
    throw new DataContractError();
  }

  return {
    id: value.id,
    trade_no: value.trade_no,
    credit_units: value.credit_units,
    bonus_credit_units: value.bonus_credit_units,
    total_credit_units: value.total_credit_units,
    pay_amount: value.pay_amount,
    receiving_address: value.receiving_address,
    network: value.network,
    asset: value.asset,
    expires_at: value.expires_at,
    status: status as USDTTopUpOrderStatus,
    ...(typeof txID === 'string' ? { tx_id: txID } : {}),
    ...(typeof settledAt === 'number' ? { settled_at: settledAt } : {}),
    ...(typeof reviewReason === 'string' ? { review_reason: reviewReason } : {}),
  };
}

export function getPublicModelFamily(
  modelName: string,
  ownerBy = '',
  providerFamily?: string,
): PublicModelFamily | null {
  const families = new Map<string, PublicModelFamily>([
    ['openai', 'OpenAI'], ['anthropic', 'Claude'], ['claude', 'Claude'],
    ['google', 'Gemini'], ['gemini', 'Gemini'], ['deepseek', 'DeepSeek'],
    ['glm', 'GLM'], ['zhipu', 'GLM'], ['moonshot', 'Kimi'], ['kimi', 'Kimi'],
    ['qwen', 'Qwen'], ['alibaba', 'Qwen'],
  ]);
  const publishedFamily = providerFamily?.trim().toLowerCase();
  if (publishedFamily) return families.get(publishedFamily) ?? null;
  const name = modelName.trim().toLowerCase().replace(/^zt-/, '');
  if (/^(?:gpt|chatgpt|dall-e|gp-image|text-embedding)-|^o[134](?:-|$)/.test(name)) return 'OpenAI';
  if (/^claude(?:-|$)/.test(name)) return 'Claude';
  if (/^gemini(?:-|$)/.test(name)) return 'Gemini';
  if (/^deepseek(?:-|$)/.test(name)) return 'DeepSeek';
  if (/^glm(?:-|$)/.test(name)) return 'GLM';
  if (/^(?:kimi|moonshot)(?:-|$)/.test(name)) return 'Kimi';
  if (/^qwen(?:[0-9-]|$)/.test(name)) return 'Qwen';
  const owner = ownerBy.trim().toLowerCase();
  if (families.has(owner)) return families.get(owner) ?? null;
  return null;
}

export function parsePricingModels(value: unknown): PricingModel[] {
  if (!Array.isArray(value)) {
    throw new DataContractError();
  }

  return value.map((item) => {
    if (
      !isRecord(item) ||
      !requiredString(item.model_name) ||
      (item.description !== undefined && typeof item.description !== 'string') ||
      (item.quota_type !== 0 && item.quota_type !== 1) ||
      !finiteNumber(item.model_ratio) ||
      item.model_ratio < 0 ||
      !finiteNumber(item.model_price) ||
      item.model_price < 0 ||
      typeof item.owner_by !== 'string' ||
      !finiteNumber(item.completion_ratio) ||
      item.completion_ratio < 0 ||
      !Array.isArray(item.enable_groups) ||
      item.enable_groups.some((group) => !requiredString(group)) ||
      (item.billing_mode !== undefined &&
        typeof item.billing_mode !== 'string') ||
      (item.billing_expr !== undefined && typeof item.billing_expr !== 'string')
    ) {
      throw new DataContractError();
    }

    let managed: Partial<PricingModel> = {};
    if (['provider_family', 'vendor_name', 'sale_usd', 'billing_dimensions', 'image_sale'].some((key) => key in item)) {
      const endpoints = parseRequiredStringArray(item.supported_endpoint_types);
      // Anonymous pricing uses the same managed prices, but omits protocol and modality.
      const catalog = parseUserModelCatalogItem({
        ...item,
        provider_name: item.vendor_name,
        protocol: endpoints[0] === 'anthropic' ? 'anthropic' : endpoints[0] === 'gemini' ? 'gemini' : 'openai_compatible',
        modality: item.modality ?? (endpoints.includes('embeddings') ? 'embedding' : endpoints.includes('images') ? 'image' : endpoints.includes('video-tasks') ? 'video' : 'text'),
      });
      managed = {
        provider_family: catalog.provider_family,
        vendor_name: catalog.provider_name,
        input_price_per_million: catalog.input_price_per_million,
        output_price_per_million: catalog.output_price_per_million,
        billing_dimensions: catalog.billing_dimensions,
        sale_usd: catalog.sale_usd,
        ...(catalog.official_usd ? { official_usd: catalog.official_usd } : {}),
        ...(catalog.official_reference ? { official_reference: catalog.official_reference } : {}),
        billing_rule: catalog.billing_rule,
        supported_endpoint_types: catalog.supported_endpoint_types,
        modality: catalog.modality,
        supported_options: catalog.supported_options,
        pricing_rules: catalog.pricing_rules,
        token_price_rules: catalog.token_price_rules,
        ...(catalog.order_rounding ? { order_rounding: catalog.order_rounding } : {}),
        billing_unit: catalog.billing_unit,
        ...(catalog.image_sale ? { image_sale: catalog.image_sale } : {}),
      };
    }

    const optionalRatio = (ratio: unknown) => {
      if (ratio === undefined) {
        return undefined;
      }
      if (!finiteNumber(ratio) || ratio < 0) {
        throw new DataContractError();
      }
      return ratio;
    };

    return {
      ...parseModelConnectivity(item),
      ...(typeof item.supports_vision === 'boolean' ? { supports_vision: item.supports_vision } : {}),
      model_name: item.model_name,
      description: item.description ?? '',
      quota_type: item.quota_type,
      model_ratio: item.model_ratio,
      model_price: item.model_price,
      owner_by: item.owner_by,
      completion_ratio: item.completion_ratio,
      cache_ratio: optionalRatio(item.cache_ratio),
      create_cache_ratio: optionalRatio(item.create_cache_ratio),
      image_ratio: optionalRatio(item.image_ratio),
      audio_ratio: optionalRatio(item.audio_ratio),
      audio_completion_ratio: optionalRatio(item.audio_completion_ratio),
      enable_groups: [...item.enable_groups],
      billing_mode: item.billing_mode ?? 'ratio',
      billing_expr: item.billing_expr ?? '',
      ...managed,
    };
  });
}

function parseNumberRecord(value: unknown): Record<string, number> {
  if (!isRecord(value)) {
    throw new DataContractError();
  }

  const result: Record<string, number> = {};
  for (const [key, entry] of Object.entries(value)) {
    if (!requiredString(key) || !finiteNumber(entry) || entry < 0) {
      throw new DataContractError();
    }
    result[key] = entry;
  }
  return result;
}

function parseStringRecord(value: unknown): Record<string, string> {
  if (!isRecord(value)) {
    throw new DataContractError();
  }

  const result: Record<string, string> = {};
  for (const [key, entry] of Object.entries(value)) {
    if (!requiredString(key) || typeof entry !== 'string') {
      throw new DataContractError();
    }
    result[key] = entry;
  }
  return result;
}

export function parsePricingEnvelope(value: unknown): PricingEnvelope {
  if (
    !isRecord(value) ||
    value.success !== true ||
    !requiredString(value.pricing_version)
  ) {
    throw new DataContractError();
  }

  return {
    models: parsePricingModels(value.data),
    group_ratio: parseNumberRecord(value.group_ratio),
    usable_group: parseStringRecord(value.usable_group),
    pricing_version: value.pricing_version,
  };
}

export function parseRegistrationCaptcha(value: unknown): RegistrationCaptcha {
  if (
    !isRecord(value) ||
    !requiredString(value.captcha_id) ||
    !requiredString(value.captcha_image) ||
    !value.captcha_image.startsWith('data:image/png;base64,')
  ) {
    throw new DataContractError();
  }

  return { captcha_id: value.captcha_id, captcha_image: value.captcha_image };
}

export function parseRuntimeStatus(value: unknown): RuntimeStatus {
  if (
    !isRecord(value) ||
    !finiteNumber(value.quota_per_unit) ||
    value.quota_per_unit <= 0
  ) {
    throw new DataContractError();
  }

  return {
    quota_per_unit: value.quota_per_unit,
    ...(displayFXReference(value.display_fx) ? { display_fx: displayFXReference(value.display_fx) } : {}),
    ...(finiteNumber(value.usd_exchange_rate) && value.usd_exchange_rate > 0
      ? { usd_exchange_rate: value.usd_exchange_rate } : {}),
    ...(finiteNumber(value.alipay_topup_cny_per_u) && value.alipay_topup_cny_per_u >= 0.01 && value.alipay_topup_cny_per_u <= 100
      ? { alipay_topup_cny_per_u: value.alipay_topup_cny_per_u } : {}),
    ...(value.alipay_topup_bonus_divisor === 20 || value.alipay_topup_bonus_divisor === 0
      ? { alipay_topup_bonus_divisor: value.alipay_topup_bonus_divisor } : {}),
  };
}

export function parseAccountQuota(value: unknown): number {
  if (!isRecord(value) || !integer(value.quota) || !Number.isSafeInteger(value.quota)) {
    throw new DataContractError();
  }
  return value.quota;
}

export function parseUserTopUpPage(value: unknown): PageEnvelope<UserTopUp> {
  if (!isRecord(value)) {
    throw new DataContractError();
  }
  return parsePageEnvelope(value, (item) => {
    if (
      !isRecord(item) || !nonNegativeInteger(item.id) ||
      !nonNegativeInteger(item.amount) || !Number.isSafeInteger(item.amount) ||
      !finiteNumber(item.money) || item.money < 0 ||
      !requiredString(item.trade_no) || typeof item.payment_provider !== 'string' ||
      typeof item.payment_method !== 'string' || !requiredString(item.status) ||
      !nonNegativeInteger(item.create_time) || !nonNegativeInteger(item.complete_time)
    ) {
      throw new DataContractError();
    }
    return {
      id: item.id, amount: item.amount, money: item.money, trade_no: item.trade_no,
      payment_provider: item.payment_provider, payment_method: item.payment_method,
      create_time: item.create_time, complete_time: item.complete_time, status: item.status,
    };
  });
}

function parsePageEnvelope<T>(
  value: unknown,
  parseItem: (item: unknown) => T,
): PageEnvelope<T> {
  if (
    !isRecord(value) ||
    !integer(value.page) ||
    value.page < 1 ||
    !nonNegativeInteger(value.page_size) ||
    !nonNegativeInteger(value.total) ||
    !Array.isArray(value.items)
  ) {
    throw new DataContractError();
  }

  return {
    page: value.page,
    page_size: value.page_size,
    total: value.total,
    items: value.items.map(parseItem),
  };
}

function parseUserLogItem(value: unknown): UserLogItem {
  if (!isRecord(value)) {
    throw new DataContractError();
  }

  const allowedKeys = new Set([
    'timestamp',
    'request_id',
    'model',
    'status',
    'latency',
    'prompt_tokens',
    'completion_tokens',
    'total_tokens',
    'billed_amount',
    'error_code',
  ]);
  if (Object.keys(value).some((key) => !allowedKeys.has(key))) {
    throw new DataContractError();
  }
  if (
    !nonNegativeInteger(value.timestamp) ||
    typeof value.request_id !== 'string' ||
    typeof value.model !== 'string' ||
    !['success', 'error', 'info'].includes(String(value.status)) ||
    !nonNegativeInteger(value.latency) ||
    !nonNegativeInteger(value.prompt_tokens) ||
    !nonNegativeInteger(value.completion_tokens) ||
    !nonNegativeInteger(value.total_tokens) ||
    !finiteNumber(value.billed_amount) ||
    value.billed_amount < 0 ||
    (value.error_code !== undefined &&
      (typeof value.error_code !== 'string' ||
        value.error_code.length === 0 ||
        value.error_code.length > 64 ||
        !/^[A-Za-z0-9_.:-]+$/.test(value.error_code)))
  ) {
    throw new DataContractError();
  }

  return {
    timestamp: value.timestamp,
    request_id: value.request_id,
    model: value.model,
    status: value.status as UserLogItem['status'],
    latency: value.latency,
    prompt_tokens: value.prompt_tokens,
    completion_tokens: value.completion_tokens,
    total_tokens: value.total_tokens,
    billed_amount: value.billed_amount,
    ...(value.error_code === undefined ? {} : { error_code: value.error_code }),
  };
}

export function parseUserLogPage(value: unknown): PageEnvelope<UserLogItem> {
  return parsePageEnvelope(value, parseUserLogItem);
}

export interface UserLogOverview {
  request_count: number;
  settled_tokens: number;
  settled_charge: number;
  recent: UserLogItem[];
}

export function parseUserLogOverview(value: unknown): UserLogOverview {
  if (
    !isRecord(value) ||
    !nonNegativeInteger(value.request_count) ||
    !nonNegativeInteger(value.settled_tokens) ||
    !finiteNumber(value.settled_charge) ||
    value.settled_charge < 0 ||
    !Array.isArray(value.recent) ||
    value.recent.length > 5 ||
    value.recent.length > value.request_count
  ) {
    throw new DataContractError();
  }
  const recent = value.recent.map(parseUserLogItem);
  if (
    recent.some(
      (log) =>
        log.status === 'info' ||
        ![log.timestamp, log.prompt_tokens, log.completion_tokens, log.total_tokens].every(Number.isSafeInteger) ||
        log.total_tokens !== log.prompt_tokens + log.completion_tokens,
    )
  ) {
    throw new DataContractError();
  }
  return {
    request_count: value.request_count,
    settled_tokens: value.settled_tokens,
    settled_charge: value.settled_charge,
    recent,
  };
}

export function parseUserLogStat(value: unknown): UserLogStat {
  if (
    !isRecord(value) ||
    !nonNegativeInteger(value.rpm) ||
    !nonNegativeInteger(value.tpm) ||
    !finiteNumber(value.quota)
  ) {
    throw new DataContractError();
  }

  return {
    rpm: value.rpm,
    tpm: value.tpm,
  };
}

function parseUserToken(value: unknown): UserToken {
  if (!isRecord(value) || 'key' in value || 'key_hash' in value) {
    throw new DataContractError();
  }

  const allowIPs = value.allow_ips;
  if (
    !integer(value.id) ||
    value.id <= 0 ||
    !integer(value.status) ||
    !requiredString(value.name) ||
    !nonNegativeInteger(value.created_time) ||
    !nonNegativeInteger(value.accessed_time) ||
    !integer(value.expired_time) ||
    !nonNegativeInteger(value.remain_quota) ||
    typeof value.unlimited_quota !== 'boolean' ||
    typeof value.model_limits_enabled !== 'boolean' ||
    typeof value.model_limits !== 'string' ||
    (allowIPs !== null && allowIPs !== undefined && typeof allowIPs !== 'string') ||
    typeof value.key_prefix !== 'string' ||
    !value.key_prefix.startsWith('sk-zt-') ||
    !value.key_prefix.endsWith('...')
  ) {
    throw new DataContractError();
  }

  return {
    id: value.id,
    status: value.status,
    name: value.name,
    created_time: value.created_time,
    accessed_time: value.accessed_time,
    expired_time: value.expired_time,
    remain_quota: value.remain_quota,
    unlimited_quota: value.unlimited_quota,
    model_limits_enabled: value.model_limits_enabled,
    model_limits: value.model_limits,
    allow_ips: typeof allowIPs === 'string' ? allowIPs : '',
    key_prefix: value.key_prefix,
    key_copyable: value.key_copyable === true,
  };
}

export function parseUserTokenPage(value: unknown): PageEnvelope<UserToken> {
  return parsePageEnvelope(value, parseUserToken);
}

export function parseUserTokenResponse(value: unknown): UserToken {
  return parseUserToken(value);
}

export function parseCreatedToken(value: unknown): CreatedToken {
  if (
    !isRecord(value) ||
    !integer(value.id) ||
    value.id <= 0 ||
    !requiredString(value.key) ||
    !value.key.startsWith('sk-zt-') ||
    !requiredString(value.key_prefix) ||
    !value.key_prefix.startsWith('sk-zt-') ||
    value.key_prefix.endsWith('...')
  ) {
    throw new DataContractError();
  }

  return {
    id: value.id,
    key: value.key,
    key_prefix: value.key_prefix,
    key_copyable: value.key_copyable === true,
  };
}

export function parseRevealedTokenKey(value: unknown): string {
  if (
    !isRecord(value) ||
    !requiredString(value.key) ||
    !value.key.startsWith('sk-zt-')
  ) {
    throw new DataContractError();
  }
  return value.key;
}
