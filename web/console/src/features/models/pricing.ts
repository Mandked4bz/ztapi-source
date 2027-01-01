import type {
  ImageSale,
  OfficialPriceReference,
  PricingEnvelope,
  PricingModel,
  UserModelCatalogItem,
} from '../../api/contracts';

export interface PriceDisplay {
  currency: 'CNY' | 'U';
  cnyPerUnit?: number | null;
  cnyLabel?: '元' | 'CNY';
  referenceDate?: string;
  referenceStale?: boolean;
}

export function isValidDisplayRate(rate: unknown): rate is number {
  return typeof rate === 'number' && Number.isFinite(rate) && rate >= 0.000001 && rate <= 1_000_000;
}

export function priceDisplayFactor(display?: PriceDisplay) {
  const rate = display?.cnyPerUnit;
  return display?.currency === 'CNY' && isValidDisplayRate(rate) ? rate : 1;
}

function isCNYDisplay(display?: PriceDisplay) {
  const rate = display?.cnyPerUnit;
  return display?.currency === 'CNY' && isValidDisplayRate(rate);
}

// Preserve catalog digits without changing the numeric quote/discount comparisons.
function decimalParts(value: string) {
  const parts = /^(\d+)(?:\.(\d+))?(?:e([+-]?\d+))?$/i.exec(value);
  if (!parts || value.length > 256 || Math.abs(Number(parts[3] ?? 0)) > 324) throw new RangeError('Invalid decimal price');
  const fraction = parts[2] ?? '';
  return { digits: BigInt(parts[1] + fraction), scale: fraction.length - Number(parts[3] ?? 0) };
}

export function exactPrice(rawSaleU: string, multiplier = 1, minimumDecimals = 0) {
  const value = decimalParts(rawSaleU);
  const rate = decimalParts(String(multiplier));
  const scale = value.scale + rate.scale;
  const digits = (value.digits * rate.digits).toString().padStart(scale + 1, '0');
  const integer = scale > 0 ? digits.slice(0, -scale) : digits + '0'.repeat(-scale);
  const fraction = (scale > 0 ? digits.slice(-scale).replace(/0+$/, '') : '').padEnd(minimumDecimals, '0');
  const whole = new Intl.NumberFormat('en-US').format(BigInt(integer));
  return fraction ? whole + '.' + fraction : whole;
}

// Native official references can be normalized from a repeating decimal.
const unitPriceFormatter = new Intl.NumberFormat('en-US', { maximumSignificantDigits: 6 });

const dimensionDetails: Record<string, { label: string; unit: string }> = {
  input_tokens: { label: '输入', unit: '1M tokens' },
  output_tokens: { label: '输出', unit: '1M tokens' },
  cache_read: { label: '缓存读取', unit: '1M tokens' },
  cache_write: { label: '缓存写入', unit: '1M tokens' },
  cache_write_5m: { label: '5 分钟缓存写入', unit: '1M tokens' },
  cache_write_1h: { label: '1 小时缓存写入', unit: '1M tokens' },
  image: { label: '图片', unit: '计费单位' },
  audio: { label: '音频', unit: '计费单位' },
  request: { label: '请求', unit: '次' },
};
const dimensionOrder = Object.keys(dimensionDetails);

export interface ModelPriceDetail {
  key: string;
  dimension: string;
  label: string;
  price: string;
  unit?: string;
  rawSaleU?: string;
  rawOfficialU?: string;
  secondaryPrice?: string;
  officialPrice?: string;
  savingsPercent?: number;
  officialDiscount?: number;
  officialDifferencePercent?: number;
}

export function formatSecondaryPrice(rawU: string | undefined, display?: PriceDisplay) {
  if (typeof rawU !== 'string' || rawU.trim() === '') return undefined;
  const numeric = Number(rawU);
  if (!Number.isFinite(numeric) || numeric < 0) return undefined;
  if (isCNYDisplay(display)) {
    return `${exactPrice(rawU)} U`;
  }
  const rate = display?.cnyPerUnit;
  if (isValidDisplayRate(rate)) {
    return `≈ ${exactPrice(rawU, rate)} ${display?.cnyLabel ?? '元'}`;
  }
  return undefined;
}

function rankDimension(dimension: string) {
  const index = dimensionOrder.indexOf(dimension);
  return index < 0 ? dimensionOrder.length : index;
}

function orderedDimensions(dimensions: string[]) {
  return [...dimensions].sort(
    (a, b) => rankDimension(a) - rankDimension(b) || a.localeCompare(b),
  );
}

export function formatUnitPrice(value: string, unit: string, display?: PriceDisplay) {
  return `${exactPrice(value, priceDisplayFactor(display))} ${isCNYDisplay(display) ? display?.cnyLabel ?? '元' : 'U'} / ${unit}`;
}

export function formatImageUnitPrice(value: string, display?: PriceDisplay, unit = display?.cnyLabel === 'CNY' ? 'image' : '张') {
  return `${exactPrice(value, priceDisplayFactor(display), 2)} ${isCNYDisplay(display) ? display?.cnyLabel ?? '元' : 'U'} / ${unit}`;
}

export function hasVerifiedImageSaleOfficialReference(officialReference?: OfficialPriceReference) {
  return Boolean(
    officialReference &&
      officialReference.kind === 'official_snapshot' &&
      (officialReference.original_currency === 'USD' || officialReference.original_currency === 'CNY'),
  );
}

function sameSpecImageSaleOfficialUSD(
  resolution: '1K' | '2K' | '4K',
  rules?: ReadonlyArray<{ conditions: Record<string, string>; billing_unit: string; official_usd?: Record<string, string> }>,
  officialReference?: OfficialPriceReference,
) {
  if (!hasVerifiedImageSaleOfficialReference(officialReference) || !rules || rules.length === 0) return undefined;
  const matched = rules.filter(
    (rule) => rule.billing_unit === 'usd_per_image' && rule.conditions.resolution === resolution,
  );
  if (matched.length === 0) return undefined;
  const values = matched.map((rule) => rule.official_usd?.images ?? rule.official_usd?.image);
  if (values.some((val) => typeof val !== 'string' || val.trim() === '')) return undefined;
  const unique = new Set(values as string[]);
  return unique.size === 1 ? values[0] : undefined;
}

export function imageSalePriceDetails(
  sale: ImageSale,
  display?: PriceDisplay,
  rules?: ReadonlyArray<{ conditions: Record<string, string>; billing_unit: string; official_usd?: Record<string, string> }>,
  officialReference?: OfficialPriceReference,
): ModelPriceDetail[] {
  const verifiedRef = hasVerifiedImageSaleOfficialReference(officialReference);
  return (sale.version === 2 ? ['1K', '2K'] as const : ['1K', '2K', '4K'] as const).map((resolution) => {
    const rawSaleU = sale.base_prices[resolution]!;
    const rawOfficialU = sameSpecImageSaleOfficialUSD(resolution, rules, officialReference);
    return {
      key: `image-${resolution}`,
      dimension: 'images',
      label: resolution,
      price: formatImageUnitPrice(rawSaleU, display),
      ...(verifiedRef && rawOfficialU ? {
        unit: 'usd_per_image',
        rawSaleU,
        rawOfficialU,
        secondaryPrice: formatSecondaryPrice(rawSaleU, display),
        ...comparisonFields(rawSaleU, rawOfficialU, 'usd_per_image', display, officialReference),
      } : {}),
    };
  });
}

function formatSalePrice(value: string | undefined, unit: string, display?: PriceDisplay) {
  if (typeof value !== 'string' || value === '') return null;
  if (unit === 'usd_per_image') return formatImageUnitPrice(value, display);
  return formatUnitPrice(value, unit, display);
}

function formatOfficialUnitPrice(value: string, unit: string, display?: PriceDisplay) {
  if (unit === 'usd_per_image') return formatImageUnitPrice(value, display);
  return formatUnitPrice(value, unit, display);
}

function comparisonFields(saleRaw: string | undefined, officialRaw: string | undefined, unit: string, display?: PriceDisplay, metadata?: OfficialPriceReference) {
  if (typeof officialRaw !== 'string' || officialRaw.trim() === '') return {};
  const sale = Number(saleRaw) * priceDisplayFactor(display);
  const originalRate = Number(metadata?.original_units_per_usd);
  const nativeCNY = isCNYDisplay(display) && metadata?.original_currency === 'CNY' && Number.isFinite(originalRate) && originalRate > 0;
  const official = Number(officialRaw) * (nativeCNY ? originalRate : priceDisplayFactor(display));
  if (!Number.isFinite(official) || official < 0) return {};
  if (isCNYDisplay(display) && !metadata?.original_currency) {
    return { officialPrice: formatOfficialUnitPrice(officialRaw, unit, { currency: 'U', cnyLabel: display?.cnyLabel }) };
  }
  const nativeUnitLabel = unit === 'usd_per_image' ? (display?.cnyLabel === 'CNY' ? 'image' : '张') : unit;
  const reference = { officialPrice: nativeCNY
    ? `${unitPriceFormatter.format(official)} ${display?.cnyLabel ?? '元'} / ${nativeUnitLabel}` : formatOfficialUnitPrice(officialRaw, unit, display) };
  if (typeof saleRaw !== 'string' || saleRaw.trim() === '' || !Number.isFinite(sale) || sale < 0 || official === 0) return reference;
  const difference = ((sale - official) / official) * 100;
  if (!Number.isFinite(difference)) return reference;
  return {
    ...reference,
    officialDifferencePercent: Number(difference.toPrecision(12)),
    ...(official > sale ? { savingsPercent: Math.round(-difference) } : {}),
    ...(official > sale ? { officialDiscount: Math.ceil((sale / official) * 1000 - 1e-8) / 100 } : {}),
  };
}

export function modelOfficialDiscount(prices: ModelPriceDetail[]) {
  if (prices.length === 0 || prices.some((price) => !price.officialPrice || price.officialDiscount === undefined ||
    !Number.isFinite(price.officialDiscount) || price.officialDiscount < 0 || price.officialDiscount >= 10)) return null;
  const discounts = prices.map((price) => price.officialDiscount as number);
  const lowest = Math.min(...discounts);
  const highest = Math.max(...discounts);
  return lowest === highest ? `${lowest}` : `${lowest}–${highest}`;
}

export interface ModelSavingsBadge {
  kind: 'official_savings' | 'quoted_savings' | 'image_output_savings' | 'flat_io' | 'low_tier';
  percent?: number;
  minPercent?: number;
  maxPercent?: number;
  officialDiscount?: string;
}

export function isPerImageOutputPriceList(prices: ReadonlyArray<ModelPriceDetail>, imageSale = false) {
  return imageSale || (prices.length > 0 && prices.every(
    (price) => price.unit === 'usd_per_image' || price.dimension === 'image' || price.dimension === 'images',
  ));
}

export function modelSavingsBadge(
  prices: ModelPriceDetail[],
  options: { quoted?: boolean; imageSale?: boolean; modality?: string; hasOfficialReference?: boolean } = {},
): ModelSavingsBadge | null {
  if (prices.length === 0) return null;
  const perImageOutput = isPerImageOutputPriceList(prices, Boolean(options.imageSale));
  if ((options.imageSale && !options.hasOfficialReference) || (perImageOutput && options.hasOfficialReference === false)) {
    return null;
  }

  const compared = prices.filter(
    (price) =>
      Boolean(price.officialPrice) &&
      typeof price.officialDifferencePercent === 'number' &&
      Number.isFinite(price.officialDifferencePercent),
  );
  const primaryDimensions = prices.filter(
    (price) => price.dimension !== 'cache_read' && !price.dimension.startsWith('cache_write'),
  );
  const allPrimaryCompared =
    primaryDimensions.length > 0 &&
    primaryDimensions.every(
      (price) =>
        Boolean(price.officialPrice) &&
        typeof price.officialDifferencePercent === 'number' &&
        Number.isFinite(price.officialDifferencePercent) &&
        price.officialDifferencePercent < -0.49,
    );
  const allComparedStrictlyLower =
    compared.length > 0 &&
    compared.every((price) => (price.officialDifferencePercent as number) < -0.49);

  if (allPrimaryCompared && allComparedStrictlyLower) {
    const percents = compared.map((price) => Math.round(-(price.officialDifferencePercent as number)));
    const minPercent = compared.length === prices.length ? Math.min(...percents) : 0;
    const maxPercent = Math.max(...percents);
    if (maxPercent > 0) {
      if (perImageOutput && !options.quoted) {
        return { kind: 'image_output_savings', percent: maxPercent, minPercent, maxPercent };
      }
      if (options.quoted) {
        return { kind: 'quoted_savings', percent: maxPercent, minPercent, maxPercent };
      }
      return {
        kind: 'official_savings',
        percent: maxPercent,
        minPercent,
        maxPercent,
        officialDiscount: modelOfficialDiscount(prices) ?? undefined,
      };
    }
  }

  const hasAnyOfficial = prices.some((price) => Boolean(price.officialPrice));
  if (!hasAnyOfficial && (options.modality ?? 'text') === 'text') {
    const input = prices.find((price) => price.dimension === 'input_tokens');
    const output = prices.find((price) => price.dimension === 'output_tokens');
    const inVal = Number(input?.rawSaleU);
    const outVal = Number(output?.rawSaleU);
    if (Number.isFinite(inVal) && inVal > 0 && Number.isFinite(outVal) && Math.abs(inVal - outVal) < 1e-9) {
      return { kind: 'flat_io' };
    }
    if (Number.isFinite(inVal) && inVal > 0 && inVal <= 0.1) {
      return { kind: 'low_tier' };
    }
  }

  return null;
}

const mediaConditionLabels: Record<string, Record<string, string>> = {
  token_bucket: {
    text_input: '文本输入',
    text_cached_input: '文本缓存输入',
    image_input: '图片输入',
    image_cached_input: '图片缓存输入',
    image_output: '图片输出',
  },
  contains_video_input: {
    true: '含视频输入',
    false: '无视频输入',
  },
  prompt_tokens_tier: {
    lte_200k: '输入不超过 200K',
    gt_200k: '输入超过 200K',
  },
};

function mediaRuleLabel(conditions: Record<string, string>, fallback: string) {
  const condition = Object.entries(conditions)
    .map(([key, value]) => mediaConditionLabels[key]?.[value] ?? value)
    .filter(Boolean)
    .join(' · ');
  return condition ? `${fallback}（${condition}）` : fallback;
}

export function modelPriceDetails(
  model: PricingModel,
  pricing: PricingEnvelope,
  quotaPerUnit: number,
  display?: PriceDisplay,
): ModelPriceDetail[] {
  if (model.image_sale) return imageSalePriceDetails(model.image_sale, display, model.pricing_rules, model.official_reference);

  if (model.pricing_rules && model.pricing_rules.length > 0) {
    return model.pricing_rules.flatMap((rule) =>
      orderedDimensions(Object.keys(rule.sale_usd)).flatMap((dimension) => {
        const detail = dimensionDetails[dimension] ?? { label: dimension, unit: '计费单位' };
        const unit = rule.billing_unit === 'usd_per_million_tokens' ? '1M tokens' : rule.billing_unit;
        const price = formatSalePrice(rule.sale_usd[dimension], unit, display);
        if (price === null) return [];
        return [{
          key: `${rule.id}-${dimension}`,
          dimension,
          label: mediaRuleLabel(rule.conditions, detail.label),
          price,
          unit,
          rawSaleU: rule.sale_usd[dimension],
          rawOfficialU: rule.official_usd?.[dimension],
          secondaryPrice: formatSecondaryPrice(rule.sale_usd[dimension], display),
          ...comparisonFields(rule.sale_usd[dimension], rule.official_usd?.[dimension], unit, display, model.official_reference),
        }];
      }),
    );
  }

  // A model priced by tier publishes one set of prices per tier instead of a
  // single rate, so every tier is listed with the condition it applies under.
  if (model.token_price_rules && model.token_price_rules.length > 0) {
    return model.token_price_rules.flatMap((rule, index) =>
      orderedDimensions(Object.keys(rule.sale_usd)).flatMap((dimension) => {
        const detail = dimensionDetails[dimension] ?? { label: dimension, unit: '计费单位' };
        const price = formatSalePrice(rule.sale_usd[dimension], detail.unit, display);
        if (price === null) return [];
        const condition = rule.conditions.join('、');
        return [{
          key: `${index}-${dimension}`,
          dimension,
          label: condition ? `${detail.label}（${condition}）` : detail.label,
          price,
          unit: detail.unit,
          rawSaleU: rule.sale_usd[dimension],
          rawOfficialU: rule.official_usd?.[dimension],
          secondaryPrice: formatSecondaryPrice(rule.sale_usd[dimension], display),
          ...comparisonFields(rule.sale_usd[dimension], rule.official_usd?.[dimension], detail.unit, display, model.official_reference),
        }];
      }),
    );
  }

  const saleUSD = model.sale_usd;
  if (!saleUSD || !model.billing_dimensions) {
    const legacy = modelPrices(model, pricing, quotaPerUnit, display);
    return [
      { key: 'input_tokens', dimension: 'input_tokens', label: '输入', price: legacy.input },
      { key: 'output_tokens', dimension: 'output_tokens', label: '输出', price: legacy.output },
    ];
  }
  return orderedDimensions(model.billing_dimensions).flatMap((dimension) => {
    const detail = dimensionDetails[dimension] ?? { label: dimension, unit: '计费单位' };
    const price = formatSalePrice(saleUSD[dimension], detail.unit, display);
    if (price === null) return [];
    return [{
      key: dimension,
      dimension,
      label: detail.label,
      price,
      unit: detail.unit,
      rawSaleU: saleUSD[dimension],
      rawOfficialU: model.official_usd?.[dimension],
      secondaryPrice: formatSecondaryPrice(saleUSD[dimension], display),
      ...comparisonFields(saleUSD[dimension], model.official_usd?.[dimension], detail.unit, display, model.official_reference),
    }];
  });
}

export function userModelPriceDetails(
  item: UserModelCatalogItem,
  display?: PriceDisplay,
): ModelPriceDetail[] {
  if (item.image_sale) return imageSalePriceDetails(item.image_sale, display, item.pricing_rules, item.official_reference);

  if (item.pricing_rules && item.pricing_rules.length > 0) {
    return item.pricing_rules.flatMap((rule) =>
      orderedDimensions(Object.keys(rule.sale_usd)).flatMap((dimension) => {
        const detail = dimensionDetails[dimension] ?? { label: dimension, unit: '计费单位' };
        const unit = rule.billing_unit === 'usd_per_million_tokens' ? '1M tokens' : rule.billing_unit;
        const price = formatSalePrice(rule.sale_usd[dimension], unit, display);
        if (price === null) return [];
        return [{
          key: `${rule.id}-${dimension}`,
          dimension,
          label: mediaRuleLabel(rule.conditions, detail.label),
          price,
          unit,
          rawSaleU: rule.sale_usd[dimension],
          rawOfficialU: rule.official_usd?.[dimension],
          secondaryPrice: formatSecondaryPrice(rule.sale_usd[dimension], display),
          ...comparisonFields(rule.sale_usd[dimension], rule.official_usd?.[dimension], unit, display, item.official_reference),
        }];
      }),
    );
  }

  if (item.token_price_rules && item.token_price_rules.length > 0) {
    return item.token_price_rules.flatMap((rule, index) =>
      orderedDimensions(Object.keys(rule.sale_usd)).flatMap((dimension) => {
        const detail = dimensionDetails[dimension] ?? { label: dimension, unit: '计费单位' };
        const price = formatSalePrice(rule.sale_usd[dimension], detail.unit, display);
        if (price === null) return [];
        const condition = rule.conditions.join('、');
        return [{
          key: `${index}-${dimension}`,
          dimension,
          label: condition ? `${detail.label}（${condition}）` : detail.label,
          price,
          unit: detail.unit,
          rawSaleU: rule.sale_usd[dimension],
          rawOfficialU: rule.official_usd?.[dimension],
          secondaryPrice: formatSecondaryPrice(rule.sale_usd[dimension], display),
          ...comparisonFields(rule.sale_usd[dimension], rule.official_usd?.[dimension], detail.unit, display, item.official_reference),
        }];
      }),
    );
  }

  return orderedDimensions(item.billing_dimensions).flatMap((dimension) => {
    const detail = dimensionDetails[dimension] ?? { label: dimension, unit: '计费单位' };
    const price = formatSalePrice(item.sale_usd[dimension], detail.unit, display);
    if (price === null) return [];
    return [{
      key: dimension,
      dimension,
      label: detail.label,
      price,
      unit: detail.unit,
      rawSaleU: item.sale_usd[dimension],
      rawOfficialU: item.official_usd?.[dimension],
      secondaryPrice: formatSecondaryPrice(item.sale_usd[dimension], display),
      ...comparisonFields(item.sale_usd[dimension], item.official_usd?.[dimension], detail.unit, display, item.official_reference),
    }];
  });
}

function formatPrice(value: number) {
  return new Intl.NumberFormat('en-US', {
    minimumFractionDigits: 0,
    maximumFractionDigits: 6,
  }).format(value);
}

function effectiveGroupRatio(model: PricingModel, pricing: PricingEnvelope) {
  const enabledGroups = model.enable_groups.includes('all')
    ? Object.keys(pricing.usable_group)
    : model.enable_groups;
  if (enabledGroups.length === 0) return null;

  const ratios = enabledGroups.map((group) => pricing.group_ratio[group]);
  if (ratios.some((ratio) => ratio === undefined)) return null;
  const firstRatio = ratios[0];
  return ratios.some((ratio) => ratio !== firstRatio) ? null : firstRatio;
}

export function modelPrices(
  model: PricingModel,
  pricing: PricingEnvelope,
  quotaPerUnit: number,
  display?: PriceDisplay,
) {
  if (
    (model.billing_mode !== '' && model.billing_mode !== 'ratio') ||
    model.billing_expr.trim() !== '' ||
    (model.quota_type === 0 &&
      [
        model.cache_ratio,
        model.create_cache_ratio,
        model.image_ratio,
        model.audio_ratio,
        model.audio_completion_ratio,
      ].some((ratio) => ratio !== undefined))
  ) {
    return { input: '按规则计费', output: '按规则计费' };
  }

  const groupRatio = effectiveGroupRatio(model, pricing);
  if (groupRatio === null) {
    return { input: '按规则计费', output: '按规则计费' };
  }

  const product = (amount: number, ...factors: number[]) =>
    factors.reduce((raw, factor) => exactPrice(raw, factor).replaceAll(',', ''), String(amount));

  if (model.quota_type === 0) {
    const input = model.model_ratio * (1_000_000 / quotaPerUnit) * groupRatio;
    const output = input * model.completion_ratio;
    if (!Number.isFinite(input) || !Number.isFinite(output) || input < 0 || output < 0) {
      return { input: '按规则计费', output: '按规则计费' };
    }
    return {
      input: display ? formatUnitPrice(product(model.model_ratio, 1_000_000 / quotaPerUnit, groupRatio), '1M tokens', display) : `${formatPrice(input)} U / 1M tokens`,
      output: display ? formatUnitPrice(product(model.model_ratio, 1_000_000 / quotaPerUnit, groupRatio, model.completion_ratio), '1M tokens', display) : `${formatPrice(output)} U / 1M tokens`,
    };
  }

  const fixedPrice = model.model_price * groupRatio;
  if (!Number.isFinite(fixedPrice) || fixedPrice < 0) {
    return { input: '按规则计费', output: '按规则计费' };
  }
  const fixed = display ? formatUnitPrice(product(model.model_price, groupRatio), '次', display) : `${formatPrice(fixedPrice)} U / 次`;
  return { input: fixed, output: fixed };
}

export function supportedOptionsLabel(
  item: UserModelCatalogItem | PricingModel,
  t: (key: string, values?: Record<string, string | number>) => string,
) {
  const options = item.supported_options;
  if (!options) return '';
  if (item.modality === 'image') {
    const renderOpts = options.render_options ?? [];
    const ratios = [...new Set(renderOpts.map((o) => o.aspect_ratio).filter(Boolean))];
    const resolutions = [...new Set(renderOpts.map((o) => o.resolution).filter((r) => /^(?:\d+(?:\.\d+)?K)$/i.test(r)))];
    const hasExtendedRatios = ratios.some((r) => !['1:1', '2:3', '3:2'].includes(r)) || item.billing_unit === 'usd_per_image';
    return [
      hasExtendedRatios && ratios.length > 0 ? ratios.join(' / ') : '',
      hasExtendedRatios && resolutions.length > 0 ? resolutions.join(' / ') : '',
      options.sizes?.join(' / '),
      options.qualities?.join(' / '),
      options.response_formats?.join(' / '),
      options.min_count && options.max_count
        ? t('{{min}}-{{max}} 张', { min: options.min_count, max: options.max_count })
        : '',
    ]
      .filter(Boolean)
      .join(' · ');
  }
  return [
    options.resolutions?.join(' / '),
    options.duration_seconds?.map((duration) => t('{{count}} 秒', { count: duration })).join(' / '),
    options.supports_video_input ? t('支持视频输入') : t('无视频输入'),
  ]
    .filter(Boolean)
    .join(' · ');
}
