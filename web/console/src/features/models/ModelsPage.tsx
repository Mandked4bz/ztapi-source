import { Cpu, TriangleAlert } from 'lucide-react';
import { useCallback, useEffect, useMemo, useState } from 'react';
import { apiClient } from '../../api/client';
import {
  getPublicModelFamily,
  parsePricingEnvelope,
  parseRuntimeStatus,
  type DisplayFXReference,
  type PricingEnvelope,
  type PricingModel,
} from '../../api/contracts';
import { PublicHeader } from '../../components/layout/PublicHeader';
import { ResourceDisclosureNotice } from '../../components/ResourceDisclosureNotice';
import { useLocale } from '../../i18n/locale';
import { usePublicPageMeta } from '../../utils/pageMeta';
import {
  groupCatalogByVendor,
  normalizeVendorGroupKey,
  vendorSearchTerms,
} from './catalog-order';
import type { MarketEndpointBadge, MarketModelEntry } from './ModelDetailModal';
import { ModelPricingMarket } from './ModelPricingMarket';
import { PriceCurrencyControl, usePriceDisplay } from './PriceCurrencyControl';
import {
  isPerImageOutputPriceList,
  modelOfficialDiscount,
  modelPriceDetails,
  modelSavingsBadge,
  type ModelPriceDetail,
  supportedOptionsLabel,
} from './pricing';

const modalityLabels: Record<'text' | 'image' | 'video' | 'embedding', string> = {
  text: '文本模型',
  image: '图片生成',
  video: '视频生成',
  embedding: '向量模型',
};

function modelModality(model: PricingModel): 'text' | 'image' | 'video' | 'embedding' {
  if (model.modality === 'image') return 'image';
  if (model.modality === 'video') return 'video';
  if (model.modality === 'embedding' || model.supported_endpoint_types?.includes('embeddings')) {
    return 'embedding';
  }
  return 'text';
}

function resolvePublicVendor(model: PricingModel, fallbackOther: string) {
  const legacyFamily = getPublicModelFamily(model.model_name, model.owner_by);
  const family = model.provider_family ?? legacyFamily ?? (model.owner_by || 'other');
  const label = model.vendor_name ?? legacyFamily ?? (model.owner_by || fallbackOther);
  return { family, label };
}

const publicEndpointMap: Record<string, { label: string; endpoint: string }> = {
  openai: { label: 'OpenAI /v1', endpoint: '/v1/chat/completions' },
  'openai-response': { label: 'Responses', endpoint: '/v1/responses' },
  responses: { label: 'Responses', endpoint: '/v1/responses' },
  anthropic: { label: 'Anthropic', endpoint: '/v1/messages' },
  gemini: { label: 'Gemini', endpoint: '/v1beta/models/{model}:generateContent' },
  embeddings: { label: 'Embeddings', endpoint: 'POST /v1/embeddings' },
  images: { label: 'Images', endpoint: '/v1/images/generations' },
  'image-generation': { label: 'Images', endpoint: '/v1/images/generations' },
  'video-tasks': { label: 'Video', endpoint: '/v1/video/generations' },
};

function resolvePublicEndpoints(model: PricingModel): MarketEndpointBadge[] {
  const raw = model.supported_endpoint_types ?? [];
  const seen = new Set<string>();
  const out: MarketEndpointBadge[] = [];
  for (const item of raw) {
    const mapped = publicEndpointMap[item.toLowerCase()];
    if (mapped && !seen.has(mapped.label)) {
      seen.add(mapped.label);
      out.push({ key: item.toLowerCase(), label: mapped.label, endpoint: mapped.endpoint });
    }
  }
  return out;
}

function selectPrimaryPrices(model: PricingModel, prices: ModelPriceDetail[]) {
  if (model.image_sale) {
    return {
      inputPrice: prices[0],
      outputPrice: model.image_sale.version === 2 ? prices[1] : prices[2],
      inputOnly: false,
    };
  }
  const modality = modelModality(model);
  const isInputOnly =
    modality === 'embedding' ||
    model.billing_unit === 'usd_per_image' ||
    model.billing_rule === 'input_only' ||
    (prices.length === 1 && prices[0]?.dimension === 'input_tokens');
  if (isInputOnly) {
    return { inputPrice: prices[0], outputPrice: undefined, inputOnly: true };
  }
  const inputPrice = prices.find((price) => price.dimension === 'input_tokens') ?? prices[0];
  const outputPrice =
    prices.find((price) => price.dimension === 'output_tokens' && price.key !== inputPrice?.key) ??
    prices.find(
      (price) =>
        price.key !== inputPrice?.key &&
        price.dimension !== 'cache_read' &&
        !price.dimension.startsWith('cache_write'),
    );
  return { inputPrice, outputPrice, inputOnly: false };
}

export function ModelsPage() {
  const { t } = useLocale();
  const [pricing, setPricing] = useState<PricingEnvelope | null>(null);
  const [quotaPerUnit, setQuotaPerUnit] = useState<number | null>(null);
  const [displayRate, setDisplayRate] = useState<number | undefined>();
  const [displayReference, setDisplayReference] = useState<DisplayFXReference>();
  const [dualBonus, setDualBonus] = useState(false);
  const { display, setCurrency } = usePriceDisplay(displayRate, displayReference);
  const [status, setStatus] = useState<'loading' | 'ready' | 'error'>('loading');

  usePublicPageMeta({
    title: t('模型与价格 — 实时公开目录、输入输出与缓存单价对比 | ZTAPI'),
    description: t('按厂商与模型类型查询 ZTAPI 实时公开模型目录，对比输入、输出、缓存单价与官网参考价，支持人民币参考换算与一键复制模型 ID。'),
    canonicalPath: '/models',
  });

  useEffect(() => {
    if (
      typeof window !== 'undefined' &&
      typeof window.scrollTo === 'function' &&
      !(typeof navigator !== 'undefined' && /jsdom/i.test(navigator.userAgent))
    ) {
      window.scrollTo(0, 0);
    }
    let active = true;
    void Promise.all([
      apiClient.getResponse<unknown>('/pricing').then(parsePricingEnvelope),
      apiClient.get<unknown>('/status').then(parseRuntimeStatus),
    ])
      .then(([pricingValue, statusValue]) => {
        if (active) {
          setPricing(pricingValue);
          setQuotaPerUnit(statusValue.quota_per_unit);
          setDisplayRate(statusValue.usd_exchange_rate);
          setDisplayReference(statusValue.display_fx);
          setDualBonus(statusValue.alipay_topup_cny_per_u !== undefined && statusValue.alipay_topup_bonus_divisor === 20);
          setStatus('ready');
        }
      })
      .catch(() => {
        if (active) setStatus('error');
      });
    return () => {
      active = false;
    };
  }, []);

  const otherLabel = t('其他');
  const vendorGroups = useMemo(
    () =>
      groupCatalogByVendor(pricing?.models ?? [], (model) =>
        resolvePublicVendor(model, otherLabel),
      ),
    [pricing, otherLabel],
  );

  const vendorOrder = useMemo(
    () =>
      vendorGroups.map((group) => ({
        key: group.key,
        label: group.label,
        family: group.models[0]?.provider_family,
        count: group.models.length,
      })),
    [vendorGroups],
  );

  const entries = useMemo<MarketModelEntry[]>(() => {
    if (!pricing || quotaPerUnit === null) return [];
    const orderedModels = vendorGroups.flatMap((group) =>
      group.models.map((model) => ({ group, model })),
    );
    return orderedModels.map(({ group, model }) => {
      const modality = modelModality(model);
      const prices = modelPriceDetails(model, pricing, quotaPerUnit, display);
      const { inputPrice, outputPrice, inputOnly } = selectPrimaryPrices(model, prices);
      const quoted = model.official_reference?.kind === 'supplier_quoted_official';
      const perImageOutput = isPerImageOutputPriceList(prices, Boolean(model.image_sale));
      const officialDiscount = quoted || perImageOutput ? null : modelOfficialDiscount(prices);
      const savingsBadge = modelSavingsBadge(prices, {
        quoted,
        imageSale: Boolean(model.image_sale),
        modality,
        hasOfficialReference: Boolean(model.official_reference),
      });
      return {
        modelName: model.model_name,
        vendorKey: group.key,
        vendorLabel: group.label,
        providerFamily: model.provider_family,
        modality,
        modalityLabel: modalityLabels[modality],
        supportsVision: model.supports_vision === true,
        description: model.description,
        connectivityStatus: model.connectivity_status,
        endpoints: resolvePublicEndpoints(model),
        supportedOptionsText: (modality === 'image' || modality === 'video') && !model.image_sale
          ? supportedOptionsLabel(model, t) : undefined,
        prices,
        inputPrice,
        outputPrice,
        inputOnly,
        savingsBadge,
        officialDiscount,
        quoted,
        officialReference: model.official_reference,
        orderRounding: model.order_rounding,
        imageSale: model.image_sale,
      };
    });
  }, [pricing, quotaPerUnit, vendorGroups, display]);

  const vendorSearchTermsFor = useCallback(
    (entry: MarketModelEntry) =>
      vendorSearchTerms(
        normalizeVendorGroupKey(entry.providerFamily ?? entry.vendorKey, entry.vendorLabel),
        entry.vendorLabel,
      ),
    [],
  );

  const publicModelCount = pricing?.models.length ?? 0;

  return (
    <div className="models-page">
      <PublicHeader />
      <main>
        <section className="models-masthead">
          <div className="public-shell models-masthead__inner">
            <p className="console-eyebrow">{t('实时公开目录')}</p>
            <h1>{t('模型与价格')}</h1>
            <p>{t('按模型查价格，按规格看明细，一键复制标准公开模型 ID 即可接入。')}</p>
          </div>
        </section>

        <ResourceDisclosureNotice />

        <section className="models-catalog public-shell" aria-label={t('公开模型目录')}>
          <aside className="catalog-offer" aria-label={t('价格说明')}>
            <strong>{t('逐项查看实际售价与官网参考')}</strong>
            <span>
              {t('售价以当前公开目录为准；不同规格、阶梯和缓存分别计价，不承诺全站统一折扣。')}{' '}
              {dualBonus
                ? t('所有公示单价均未计入充值赠金；支付宝扫码直充与 USDT 自动充值均额外获赠 5% 可用额度。')
                : t('所有公示单价均未计入充值赠金；使用 USDT 自动充值额外获赠 5% 可用额度。')}
            </span>
          </aside>
          <PriceCurrencyControl display={display} onChange={setCurrency} />

          {status === 'loading' && (
            <div className="catalog-state" aria-live="polite" aria-busy="true">
              <Cpu aria-hidden="true" size={22} />
              {t('正在加载模型价格...')}
            </div>
          )}
          {status === 'error' && (
            <div className="catalog-state catalog-state--error" role="alert">
              <TriangleAlert aria-hidden="true" size={22} />
              {t('模型价格加载失败，请稍后重试。')}
            </div>
          )}
          {status === 'ready' && publicModelCount === 0 && (
            <div className="catalog-state">{t('当前没有可展示的公开模型。')}</div>
          )}

          {status === 'ready' && publicModelCount > 0 && (
            <ModelPricingMarket
              entries={entries}
              vendorOrder={vendorOrder}
              vendorSearchTermsFor={vendorSearchTermsFor}
              display={display}
              mode="public"
            />
          )}
        </section>
      </main>
    </div>
  );
}
