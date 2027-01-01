import { CopyAction } from '../../components/CopyAction';
import { PrecisionPrice } from './PrecisionPrice';
import { Calculator, Check, Copy, ExternalLink, FlaskConical, X } from 'lucide-react';
import { useEffect, useState } from 'react';
import { Link } from 'react-router-dom';
import type {
  ImageSale,
  ModelConnectivityStatus,
  OfficialPriceReference as OfficialReferenceData,
} from '../../api/contracts';
import { useLocale } from '../../i18n/locale';
import { ImageSalePricing } from './ImageSalePricing';
import { ModelConnectivityBadge } from './ModelConnectivityBadge';
import { ModelVisionBadge } from './ModelVisionBadge';
import { OfficialPriceComparison, OfficialPriceReference } from './OfficialPriceReference';
import { OrderRoundingNote } from './OrderRoundingNote';
import {
  hasVerifiedImageSaleOfficialReference,
  isValidDisplayRate,
  priceDisplayFactor,
  type ModelPriceDetail,
  type ModelSavingsBadge,
  type PriceDisplay,
} from './pricing';
import { VendorIcon } from './VendorIcon';

export interface MarketEndpointBadge {
  key: string;
  label: string;
  endpoint?: string;
}

export interface MarketModelEntry {
  modelName: string;
  vendorKey: string;
  vendorLabel: string;
  providerFamily?: string;
  modality: 'text' | 'image' | 'video' | 'embedding';
  modalityLabel: string;
  supportsVision?: boolean;
  description?: string;
  connectivityStatus?: ModelConnectivityStatus;
  endpoints: MarketEndpointBadge[];
  supportedOptionsText?: string;
  prices: ModelPriceDetail[];
  inputPrice?: ModelPriceDetail;
  outputPrice?: ModelPriceDetail;
  inputOnly?: boolean;
  savingsBadge: ModelSavingsBadge | null;
  officialDiscount: string | null;
  quoted: boolean;
  officialReference?: OfficialReferenceData;
  orderRounding?: 'token_quota_guard_v1';
  imageSale?: ImageSale;
  canTestInConsole?: boolean;
}

const estimatorPresets = [
  { id: 'short', title: '短问答', detail: '2K 入 · 500 出', inTokens: 2_000, outTokens: 500 },
  { id: 'code', title: '代码修改', detail: '20K 入 · 4K 出', inTokens: 20_000, outTokens: 4_000 },
  { id: 'repo', title: '长仓审阅', detail: '100K 入 · 8K 出', inTokens: 100_000, outTokens: 8_000 },
] as const;

const callCostFormatter = new Intl.NumberFormat('en-US', {
  minimumFractionDigits: 0,
  maximumSignificantDigits: 4,
});

function formatCallAmount(amountU: number, display: PriceDisplay) {
  const isCNY = display.currency === 'CNY' && isValidDisplayRate(display.cnyPerUnit);
  const primaryVal = amountU * priceDisplayFactor(display);
  const unit = isCNY ? display.cnyLabel ?? '元' : 'U';
  return `${callCostFormatter.format(primaryVal)} ${unit}`;
}

export function renderSavingsLabel(
  badge: ModelSavingsBadge,
  t: (key: string, values?: Record<string, string | number>) => string,
  compact = false,
) {
  if (badge.kind === 'image_output_savings') {
    const same = badge.minPercent === badge.maxPercent;
    if (compact) {
      return t(same ? '图像输出约省 {{percent}}%' : '图像输出最高约省 {{percent}}%', { percent: badge.maxPercent ?? 0 });
    }
    return t(same ? '较官方标准 API 图像输出价约省 {{percent}}%' : '较官方标准 API 图像输出价最高约省 {{percent}}%', {
      percent: badge.maxPercent ?? 0,
    });
  }
  if (badge.kind === 'official_savings' || badge.kind === 'quoted_savings') {
    const same = badge.minPercent === badge.maxPercent;
    return t(same ? '约省 {{percent}}%' : '最高约省 {{percent}}%', { percent: badge.maxPercent ?? 0 });
  }
  if (badge.kind === 'flat_io') {
    return t('输入输出同价');
  }
  return t('轻量低价');
}

export function ModelDetailModal({
  entry,
  display,
  mode,
  isCopied,
  onCopy,
  onClose,
}: {
  entry: MarketModelEntry;
  display: PriceDisplay;
  mode: 'public' | 'console';
  isCopied: boolean;
  onCopy: (modelName: string) => void;
  onClose: () => void;
}) {
  const { t } = useLocale();
  const [presetId, setPresetId] = useState<(typeof estimatorPresets)[number]['id']>('code');

  useEffect(() => {
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape') onClose();
    };
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, [onClose]);

  const referenceLabel = entry.quoted ? '报价表官网基准' : '官网参考价';
  const inSaleU = Number(entry.inputPrice?.rawSaleU);
  const outSaleU = Number(entry.outputPrice?.rawSaleU);
  const canEstimate =
    !entry.imageSale &&
    entry.modality === 'text' &&
    !entry.inputOnly &&
    Number.isFinite(inSaleU) &&
    inSaleU >= 0 &&
    Number.isFinite(outSaleU) &&
    outSaleU >= 0;

  const activePreset = estimatorPresets.find((item) => item.id === presetId) ?? estimatorPresets[1];
  const estimatedSaleU = canEstimate
    ? (inSaleU * activePreset.inTokens + outSaleU * activePreset.outTokens) / 1_000_000
    : 0;

  const inOffU = Number(entry.inputPrice?.rawOfficialU);
  const outOffU = Number(entry.outputPrice?.rawOfficialU);
  const hasComparableOfficialEstimate =
    canEstimate &&
    !entry.quoted &&
    entry.inputPrice?.officialDifferencePercent !== undefined &&
    entry.inputPrice.officialDifferencePercent <= 0 &&
    entry.outputPrice?.officialDifferencePercent !== undefined &&
    entry.outputPrice.officialDifferencePercent <= 0 &&
    Number.isFinite(inOffU) &&
    Number.isFinite(outOffU);
  const estimatedOfficialU = hasComparableOfficialEstimate
    ? (inOffU * activePreset.inTokens + outOffU * activePreset.outTokens) / 1_000_000
    : 0;
  const savedPerCallU = estimatedOfficialU > estimatedSaleU ? estimatedOfficialU - estimatedSaleU : 0;

  return (
    <div
      className="market-modal-backdrop"
      role="presentation"
      onClick={(event) => {
        if (event.target === event.currentTarget) onClose();
      }}
    >
      <div
        className="market-modal"
        role="dialog"
        aria-modal="true"
        aria-label={t('{{name}} 价格明细', { name: entry.modelName })}
      >
        <header className="market-modal__header">
          <div className="market-modal__identity">
            <span className="market-vendor-badge">
              <VendorIcon family={entry.providerFamily} label={entry.vendorLabel} size={20} />
            </span>
            <div className="market-modal__title-wrap">
              <div className="market-modal__title-row">
                <code>{entry.modelName}</code>
                {entry.savingsBadge && (
                  <span className={`market-savings-pill market-savings-pill--${entry.savingsBadge.kind}`}>
                    {renderSavingsLabel(entry.savingsBadge, t)}
                  </span>
                )}
                {entry.officialDiscount && !entry.quoted && (
                  <span className="catalog-model__discount">
                    {t('官方 {{discount}} 折', { discount: entry.officialDiscount })}
                  </span>
                )}
              </div>
              <div className="market-modal__sub-row">
                <span>{entry.vendorLabel}</span>
                <span>·</span>
                <span>{t(entry.modalityLabel)}</span>
                {entry.modality === 'text' && entry.supportsVision === true && <ModelVisionBadge />}
                <ModelConnectivityBadge status={entry.connectivityStatus} />
              </div>
            </div>
          </div>

          <button
            type="button"
            className="market-modal__close"
            aria-label={t('关闭价格明细')}
            onClick={onClose}
          >
            <X aria-hidden="true" size={18} />
          </button>
        </header>

        <div className="market-modal__actions">
          <button
            type="button"
            className="market-btn market-btn--secondary"
            onClick={() => onCopy(entry.modelName)}
          >
            {isCopied ? <Check aria-hidden="true" size={14} /> : <Copy aria-hidden="true" size={14} />}
            <span>{isCopied ? t('{{name}} 已复制', { name: entry.modelName }) : t('复制模型 ID')}</span>
          </button>

          {mode === 'console' && entry.canTestInConsole ? (
            <a
              className="market-btn market-btn--primary"
              href={`/console/workbench/text?model=${encodeURIComponent(entry.modelName)}`}
            >
              <FlaskConical aria-hidden="true" size={14} />
              <span>{t('立即测试')}</span>
            </a>
          ) : mode === 'public' ? (
            <Link className="market-btn market-btn--secondary" to="/docs/integration#clients">
              <span>{t('客户端接入配置')}</span>
              <ExternalLink aria-hidden="true" size={13} />
            </Link>
          ) : (
            <Link className="market-btn market-btn--secondary" to="/console/guide">
              <span>{t('客户端接入配置')}</span>
              <ExternalLink aria-hidden="true" size={13} />
            </Link>
          )}
        </div>

        {entry.description && <p className="market-modal__desc">{entry.description}</p>}

        {entry.endpoints.length > 0 && (
          <div className="market-modal__endpoints" aria-label={t('接口端点')}>
            {entry.endpoints.map((ep) => (
              <span className="market-endpoint-chip" key={ep.key}>
                <span>{t(ep.label)}</span>
                {ep.endpoint && <><code>{ep.endpoint}</code><CopyAction label={t('复制 {{name}}', { name: ep.endpoint })} value={ep.endpoint} /></>}
              </span>
            ))}
            {entry.supportedOptionsText && (
              <span className="market-endpoint-chip">{entry.supportedOptionsText}</span>
            )}
          </div>
        )}

        <div className="market-modal__body">
          {entry.imageSale ? (
            <ImageSalePricing name={entry.modelName} sale={entry.imageSale} display={display} prices={entry.prices} quoted={entry.quoted} />
          ) : (
            <>
              <div className="catalog-model__price-head market-detail__head">
                <span>{t('规格')}</span>
                <span>{t('我们的价格')}</span>
                <span>{t(referenceLabel)}</span>
                <span>{t('优惠对比')}</span>
              </div>
              <ul
                className="catalog-model__price-list market-detail__list"
                aria-label={t('{{name}} 售价', { name: entry.modelName })}
              >
                {entry.prices.map((price) => {
                  const isLower =
                    price.officialDifferencePercent !== undefined && price.officialDifferencePercent < 0;
                  return (
                    <li key={price.key}>
                      <span className="market-detail__dim">{t(price.label)}</span>
                      <span className="catalog-model__sale market-detail__sale">
                        <small>{t('我们的价格')}</small>
                        <PrecisionPrice value={t(price.price)} />
                        {price.secondaryPrice && (
                          <em className="market-price-sub">{price.secondaryPrice}</em>
                        )}
                      </span>
                      <span className="catalog-model__official market-detail__official">
                        <small>{t(referenceLabel)}</small>
                        {price.officialPrice ? (
                          isLower ? (
                            <del>{t(price.officialPrice)}</del>
                          ) : (
                            <span>{t(price.officialPrice)}</span>
                          )
                        ) : (
                          <span className="market-muted">{t('暂无官网参考')}</span>
                        )}
                      </span>
                      <span className="market-detail__compare">
                        <OfficialPriceComparison price={price} quoted={entry.quoted} />
                      </span>
                    </li>
                  );
                })}
              </ul>
            </>
          )}

          {canEstimate && (
            <section className="market-estimator" aria-label={t('单次调用成本速算')}>
              <div className="market-estimator__head">
                <span className="market-estimator__title">
                  <Calculator aria-hidden="true" size={15} />
                  <strong>{t('单次调用成本速算')}</strong>
                </span>
                <div className="market-estimator__presets" role="group" aria-label={t('单次调用成本速算')}>
                  {estimatorPresets.map((preset) => (
                    <button
                      key={preset.id}
                      type="button"
                      className={preset.id === presetId ? 'is-active' : undefined}
                      aria-pressed={preset.id === presetId}
                      onClick={() => setPresetId(preset.id)}
                    >
                      <span>{t(preset.title)}</span>
                      <small>{t(preset.detail)}</small>
                    </button>
                  ))}
                </div>
              </div>
              <div className="market-estimator__result">
                <div>
                  <span>{t('预估单次费用')}</span>
                  <strong>{formatCallAmount(estimatedSaleU, display)}</strong>
                </div>
                {savedPerCallU > 0 && (
                  <span className="market-savings-pill market-savings-pill--official_savings">
                    {t('对比官网单次约省 {{amount}}', {
                      amount: formatCallAmount(savedPerCallU, display),
                    })}
                  </span>
                )}
              </div>
            </section>
          )}

          <footer className="market-modal__footer">
            {entry.orderRounding && <OrderRoundingNote rule={entry.orderRounding} />}
            {(!entry.imageSale || hasVerifiedImageSaleOfficialReference(entry.officialReference)) && (
              <OfficialPriceReference reference={entry.officialReference} />
            )}
            {(!entry.imageSale || hasVerifiedImageSaleOfficialReference(entry.officialReference)) && (
              <small className="market-modal__disclaimer">
                {t('仅比较同模型、同规格的已提供参考价；参考价不是来源认证，也不保证为官网现价。')}
              </small>
            )}
          </footer>
        </div>
      </div>
    </div>
  );
}
