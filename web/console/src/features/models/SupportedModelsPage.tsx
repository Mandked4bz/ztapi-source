import { TriangleAlert } from 'lucide-react';
import { useCallback, useEffect, useMemo, useState } from 'react';
import { apiClient } from '../../api/client';
import {
  parseUserModelCatalog,
  type DisplayFXReference,
  type UserModelCatalogItem,
  type UserModelEndpointType,
} from '../../api/contracts';
import { UsageBillingNote } from '../../components/UsageBillingNote';
import { useLocale } from '../../i18n/locale';
import {
  groupCatalogByVendor,
  normalizeVendorGroupKey,
  sortCatalogByRecency,
  vendorSearchTerms,
} from './catalog-order';
import type { MarketEndpointBadge, MarketModelEntry } from './ModelDetailModal';
import { ModelPricingMarket } from './ModelPricingMarket';
import { PriceCurrencyControl, usePriceDisplay } from './PriceCurrencyControl';
import {
  isPerImageOutputPriceList,
  modelOfficialDiscount,
  modelSavingsBadge,
  userModelPriceDetails,
  type ModelPriceDetail,
  supportedOptionsLabel,
} from './pricing';

const endpointDetails: Record<
  UserModelEndpointType,
  { label: string; endpoint: string }
> = {
  openai: {
    label: 'OpenAI 兼容',
    endpoint: '/v1/chat/completions',
  },
  'openai-response': {
    label: 'OpenAI Responses',
    endpoint: '/v1/responses',
  },
  embeddings: {
    label: '文本向量 Embeddings',
    endpoint: 'POST /v1/embeddings',
  },
  anthropic: {
    label: 'Anthropic Messages',
    endpoint: '/v1/messages',
  },
  gemini: {
    label: 'Gemini GenerateContent',
    endpoint: '/v1beta/models/{model}:generateContent',
  },
  images: {
    label: '图片生成',
    endpoint: '/v1/images/generations',
  },
  'video-tasks': {
    label: '异步视频任务',
    endpoint: '/v1/video/generations',
  },
};

const modalityLabels: Record<'text' | 'image' | 'video' | 'embedding', string> = {
  text: '文本模型',
  image: '图片生成',
  video: '视频生成',
  embedding: '向量模型',
};

function selectUserPrimaryPrices(item: UserModelCatalogItem, prices: ModelPriceDetail[]) {
  if (item.image_sale) {
    return {
      inputPrice: prices[0],
      outputPrice: item.image_sale.version === 2 ? prices[1] : prices[2],
      inputOnly: false,
    };
  }
  const isInputOnly =
    item.modality === 'embedding' ||
    item.billing_unit === 'usd_per_image' ||
    item.billing_rule === 'input_only' ||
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

export function SupportedModelsPage() {
  const { t } = useLocale();
  const [catalog, setCatalog] = useState<UserModelCatalogItem[]>([]);
  const [displayRate, setDisplayRate] = useState<number | undefined>();
  const [displayReference, setDisplayReference] = useState<DisplayFXReference>();
  const { display, setCurrency } = usePriceDisplay(displayRate, displayReference);
  const [status, setStatus] = useState<'loading' | 'ready' | 'error'>('loading');

  useEffect(() => {
    let active = true;
    void apiClient
      .getResponse<unknown>('/user/models')
      .then(parseUserModelCatalog)
      .then((response) => {
        if (active) {
          setCatalog(sortCatalogByRecency(response.catalog));
          setDisplayRate(response.display_cny_per_unit);
          setDisplayReference(response.display_fx);
          setStatus('ready');
        }
      })
      .catch(() => {
        if (active) {
          setStatus('error');
        }
      });

    return () => {
      active = false;
    };
  }, []);

  const vendorGroups = useMemo(
    () =>
      groupCatalogByVendor(catalog, (item) => ({
        family: item.provider_family,
        label: item.provider_name || t('其他'),
      })),
    [catalog, t],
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

  const vendorKeyByModel = useMemo(() => {
    const map = new Map<string, { key: string; label: string }>();
    for (const group of vendorGroups) {
      for (const item of group.models) {
        map.set(item.model_name, { key: group.key, label: group.label });
      }
    }
    return map;
  }, [vendorGroups]);

  const entries = useMemo<MarketModelEntry[]>(() => {
    return catalog.map((item) => {
      const modality = item.modality ?? 'text';
      const prices = userModelPriceDetails(item, display);
      const { inputPrice, outputPrice, inputOnly } = selectUserPrimaryPrices(item, prices);
      const quoted = item.official_reference?.kind === 'supplier_quoted_official';
      const perImageOutput = isPerImageOutputPriceList(prices, Boolean(item.image_sale));
      const officialDiscount = quoted || perImageOutput ? null : modelOfficialDiscount(prices);
      const savingsBadge = modelSavingsBadge(prices, {
        quoted,
        imageSale: Boolean(item.image_sale),
        modality,
        hasOfficialReference: Boolean(item.official_reference),
      });
      const endpoints: MarketEndpointBadge[] = item.supported_endpoint_types.map((ep) => ({
        key: ep,
        label: endpointDetails[ep].label,
        endpoint: endpointDetails[ep].endpoint,
      }));
      const vendorInfo = vendorKeyByModel.get(item.model_name) ?? {
        key: normalizeVendorGroupKey(item.provider_family, item.provider_name),
        label: item.provider_name || t('其他'),
      };
      const media = modality === 'image' || modality === 'video';
      return {
        modelName: item.model_name,
        vendorKey: vendorInfo.key,
        vendorLabel: vendorInfo.label,
        providerFamily: item.provider_family,
        modality,
        modalityLabel: modalityLabels[modality],
        supportsVision: item.supports_vision === true,
        connectivityStatus: item.connectivity_status,
        endpoints,
        supportedOptionsText: media && !item.image_sale ? supportedOptionsLabel(item, t) : undefined,
        prices,
        inputPrice,
        outputPrice,
        inputOnly,
        savingsBadge,
        officialDiscount,
        quoted,
        officialReference: item.official_reference,
        orderRounding: item.order_rounding,
        imageSale: item.image_sale,
        canTestInConsole: modality === 'text' && item.supported_endpoint_types.includes('openai'),
      };
    });
  }, [catalog, display, vendorKeyByModel, t]);

  const vendorSearchTermsFor = useCallback(
    (entry: MarketModelEntry) =>
      vendorSearchTerms(
        normalizeVendorGroupKey(entry.providerFamily ?? entry.vendorKey, entry.vendorLabel),
        entry.vendorLabel,
      ),
    [],
  );

  return (
    <div className="console-page">
      <header className="console-page__header">
        <div>
          <p className="console-eyebrow">{t('服务目录')}</p>
          <h1>{t('模型支持')}</h1>
        </div>
        <p>{t('仅展示当前账户分组实际可调用的公开模型与实时售价。')}</p>
      </header>

      <section className="console-section" aria-labelledby="supported-models-heading">
        <div className="console-section__heading">
          <div>
            <p className="console-eyebrow">{t('当前账户')}</p>
            <h2 id="supported-models-heading">{t('可调用模型')}</h2>
          </div>
          {status === 'ready' && (
            <span>{t('{{count}} 个可用模型', { count: catalog.length })}</span>
          )}
        </div>

        <div className="model-support-billing-note">
          <UsageBillingNote />
        </div>

        <aside className="model-support-offer" aria-label={t('价格说明')}>
          <strong>{t('逐项查看实际售价与官网参考')}</strong>
          <span>
            {t('售价以当前公开目录为准；不同规格、阶梯和缓存分别计价，不承诺全站统一折扣。')}{' '}
            {t('所有公示单价均未计入充值赠金；使用 USDT 自动充值额外获赠 5% 可用额度。')}
          </span>
        </aside>
        <PriceCurrencyControl display={display} onChange={setCurrency} />

        {status === 'loading' && (
          <div className="console-state" aria-live="polite" aria-busy="true">
            {t('正在加载模型目录...')}
          </div>
        )}
        {status === 'error' && (
          <div className="console-state console-state--error" role="alert">
            <TriangleAlert aria-hidden="true" size={19} />
            {t('模型目录加载失败，请刷新后重试。')}
          </div>
        )}
        {status === 'ready' && catalog.length === 0 && (
          <div className="console-state">{t('当前账户暂无可调用模型。')}</div>
        )}
        {status === 'ready' && catalog.length > 0 && (
          <ModelPricingMarket
            entries={entries}
            vendorOrder={vendorOrder}
            vendorSearchTermsFor={vendorSearchTermsFor}
            display={display}
            mode="console"
          />
        )}
      </section>
    </div>
  );
}
