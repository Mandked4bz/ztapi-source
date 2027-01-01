import { PrecisionPrice } from './PrecisionPrice';
import {
  ArrowUpDown,
  Check,
  Copy,
  FileText,
  FlaskConical,
  LayoutGrid,
  LayoutList,
  Search,
} from 'lucide-react';
import { useEffect, useMemo, useRef, useState } from 'react';
import { useLocale } from '../../i18n/locale';
import { copyTextToClipboard } from '../../utils/clipboard';
import { ModelConnectivityBadge } from './ModelConnectivityBadge';
import { ModelVisionBadge } from './ModelVisionBadge';
import {
  ModelDetailModal,
  renderSavingsLabel,
  type MarketModelEntry,
} from './ModelDetailModal';
import type { PriceDisplay } from './pricing';
import { VendorIcon } from './VendorIcon';
import './model-market.css';

export type MarketModalityFilter = 'all' | 'vision' | 'text' | 'image' | 'video' | 'embedding';
export type MarketSortMode = 'recommended' | 'savings' | 'price_asc';
export type MarketViewMode = 'list' | 'grid';

const modalityOptions: ReadonlyArray<{ id: MarketModalityFilter; label: string }> = [
  { id: 'all', label: '全部类型' },
  { id: 'vision', label: '视觉理解' },
  { id: 'text', label: '纯文本' },
  { id: 'image', label: '图片生成' },
  { id: 'video', label: '视频生成' },
  { id: 'embedding', label: '向量模型' },
];

const visionSearchTerms = ['vision', 'multimodal', 'image input', 'image understanding', '视觉理解', '看图', '识图', '图像理解', '图片理解', '图片输入', '多模态'];

function entryModality(entry: MarketModelEntry): Exclude<MarketModalityFilter, 'all'> {
  return entry.modality === 'text' && entry.supportsVision === true ? 'vision' : entry.modality;
}

function matchesEntrySearch(
  entry: MarketModelEntry,
  needle: string,
  extraTerms: readonly string[],
) {
  if (!needle) return true;
  return [
    entry.modelName,
    entry.vendorLabel,
    entry.providerFamily ?? '',
    entry.modality,
    entry.modalityLabel,
    entry.description ?? '',
    entry.supportedOptionsText ?? '',
    ...entry.endpoints.flatMap((ep) => [ep.key, ep.label, ep.endpoint ?? '']),
    ...(entryModality(entry) === 'vision' ? visionSearchTerms : []),
    ...extraTerms,
  ].some((text) => text.toLocaleLowerCase().includes(needle));
}

function entryInputNumericU(entry: MarketModelEntry): number {
  const raw = entry.inputPrice?.rawSaleU ?? entry.prices[0]?.rawSaleU;
  const val = Number(raw);
  return Number.isFinite(val) ? val : Number.POSITIVE_INFINITY;
}

function entrySavingsRank(entry: MarketModelEntry): number {
  if (!entry.savingsBadge) return -1;
  if (entry.savingsBadge.kind === 'official_savings' || entry.savingsBadge.kind === 'image_output_savings') {
    return 1000 + (entry.savingsBadge.maxPercent ?? 0);
  }
  if (entry.savingsBadge.kind === 'quoted_savings') {
    return 500 + (entry.savingsBadge.maxPercent ?? 0);
  }
  if (entry.savingsBadge.kind === 'flat_io') return 200;
  return 100;
}

export function ModelPricingMarket({
  entries,
  vendorOrder,
  vendorSearchTermsFor,
  display,
  mode,
}: {
  entries: readonly MarketModelEntry[];
  vendorOrder: ReadonlyArray<{
    key: string;
    label: string;
    family?: string;
    count: number;
  }>;
  vendorSearchTermsFor: (entry: MarketModelEntry) => readonly string[];
  display: PriceDisplay;
  mode: 'public' | 'console';
}) {
  const { t } = useLocale();
  const [query, setQuery] = useState('');
  const [selectedVendor, setSelectedVendor] = useState<string>('all');
  const [modality, setModality] = useState<MarketModalityFilter>('all');
  const [sortMode, setSortMode] = useState<MarketSortMode>('recommended');
  const [viewMode, setViewMode] = useState<MarketViewMode>('list');
  const [activeModelName, setActiveModelName] = useState<string | null>(null);
  const [copyStatus, setCopyStatus] = useState<{
    modelName: string;
    state: 'success' | 'error';
  } | null>(null);
  const copyAttempt = useRef(0);
  const toastTimer = useRef<number | null>(null);

  useEffect(() => {
    return () => {
      if (toastTimer.current !== null) window.clearTimeout(toastTimer.current);
    };
  }, []);

  useEffect(() => {
    copyAttempt.current += 1;
    if (toastTimer.current !== null) {
      window.clearTimeout(toastTimer.current);
      toastTimer.current = null;
    }
    setCopyStatus(null);
  }, [selectedVendor, modality, query]);

  async function handleCopyModel(modelName: string) {
    const attempt = ++copyAttempt.current;
    if (toastTimer.current !== null) window.clearTimeout(toastTimer.current);
    try {
      await copyTextToClipboard(modelName);
      if (attempt === copyAttempt.current) {
        setCopyStatus({ modelName, state: 'success' });
        toastTimer.current = window.setTimeout(() => {
          setCopyStatus(null);
        }, 2600);
      }
    } catch {
      if (attempt === copyAttempt.current) {
        setCopyStatus({ modelName, state: 'error' });
      }
    }
  }

  const effectiveVendor =
    selectedVendor === 'all' || vendorOrder.some((v) => v.key === selectedVendor)
      ? selectedVendor
      : 'all';

  const needle = query.trim().toLocaleLowerCase();
  const isSearching = needle.length > 0;

  const vendorFiltered = useMemo(() => {
    if (isSearching) {
      return entries.filter((entry) =>
        matchesEntrySearch(entry, needle, vendorSearchTermsFor(entry)),
      );
    }
    if (effectiveVendor === 'all') return entries;
    return entries.filter((entry) => entry.vendorKey === effectiveVendor);
  }, [entries, isSearching, needle, effectiveVendor, vendorSearchTermsFor]);

  const modalityCounts = useMemo(() => {
    const counts: Record<MarketModalityFilter, number> = {
      all: 0,
      vision: 0,
      text: 0,
      image: 0,
      video: 0,
      embedding: 0,
    };
    for (const entry of vendorFiltered) {
      counts.all += 1;
      counts[entryModality(entry)] += 1;
    }
    return counts;
  }, [vendorFiltered]);

  const effectiveModality =
    modalityCounts[modality] > 0 ? modality : 'all';

  const visibleEntries = useMemo(() => {
    const filtered =
      effectiveModality === 'all'
        ? [...vendorFiltered]
        : vendorFiltered.filter((entry) => entryModality(entry) === effectiveModality);

    if (sortMode === 'savings') {
      filtered.sort(
        (a, b) => entrySavingsRank(b) - entrySavingsRank(a) || entryInputNumericU(a) - entryInputNumericU(b),
      );
    } else if (sortMode === 'price_asc') {
      filtered.sort((a, b) => entryInputNumericU(a) - entryInputNumericU(b));
    }
    return filtered;
  }, [vendorFiltered, effectiveModality, sortMode]);

  const activeEntry = useMemo(
    () => (activeModelName ? entries.find((item) => item.modelName === activeModelName) ?? null : null),
    [entries, activeModelName],
  );

  function renderPriceSlot(
    entry: MarketModelEntry,
    slot: 'input' | 'output',
  ) {
    if (slot === 'output' && entry.inputOnly) {
      return (
        <div className="market-price-slot market-price-slot--empty">
          <span className="market-dash" aria-label={t('仅输入计费')}>—</span>
        </div>
      );
    }

    const price = slot === 'input' ? entry.inputPrice : entry.outputPrice;
    if (!price) {
      return (
        <div className="market-price-slot market-price-slot--empty">
          <span className="market-dash">—</span>
        </div>
      );
    }

    const showStrike =
      Boolean(price.officialPrice) &&
      price.officialDifferencePercent !== undefined &&
      price.officialDifferencePercent < 0;

    return (
      <div className="catalog-model__metric market-price-slot">
        <span className="market-price-slot__label">{t(price.label)}</span>
        <div className="market-price-slot__main">
          <PrecisionPrice value={t(price.price)} />
        </div>
        {(price.secondaryPrice || (showStrike && price.officialPrice)) && (
          <div className="market-price-slot__subrow">
            {price.secondaryPrice && (
              <span className="market-price-sub">{price.secondaryPrice}</span>
            )}
            {showStrike && price.officialPrice && (
              <del className="market-strike">{t(price.officialPrice)}</del>
            )}
          </div>
        )}
      </div>
    );
  }

  return (
    <div className={`market-layout market-layout--${mode}`}>
      <aside className="market-sidebar" aria-label={t('筛选与视图')}>
        <label className="market-search">
          <Search aria-hidden="true" size={16} />
          <input
            type="search"
            aria-label={t('搜索模型')}
            placeholder={t('搜索厂商、模型 ID 或协议')}
            value={query}
            onChange={(event) => setQuery(event.target.value)}
          />
        </label>

        <div className="market-controls-row">
          <label className="market-sort">
            <ArrowUpDown aria-hidden="true" size={14} />
            <select
              aria-label={t('排序方式')}
              value={sortMode}
              onChange={(event) => setSortMode(event.target.value as MarketSortMode)}
            >
              <option value="recommended">{t('推荐排序')}</option>
              <option value="savings">{t('优惠力度优先')}</option>
              <option value="price_asc">{t('输入单价从低到高')}</option>
            </select>
          </label>

          <div className="market-view-switch" role="group" aria-label={t('视图模式')}>
            <button
              type="button"
              aria-label={t('列表视图')}
              aria-pressed={viewMode === 'list'}
              className={viewMode === 'list' ? 'is-active' : undefined}
              onClick={() => setViewMode('list')}
              title={t('列表视图')}
            >
              <LayoutList aria-hidden="true" size={15} />
            </button>
            <button
              type="button"
              aria-label={t('网格视图')}
              aria-pressed={viewMode === 'grid'}
              className={viewMode === 'grid' ? 'is-active' : undefined}
              onClick={() => setViewMode('grid')}
              title={t('网格视图')}
            >
              <LayoutGrid aria-hidden="true" size={15} />
            </button>
          </div>
        </div>

        <div className="market-count-line">
          <span>
            {isSearching
              ? t('跨厂商搜索：显示 {{visible}} / {{total}}', {
                  visible: visibleEntries.length,
                  total: entries.length,
                })
              : t('显示 {{visible}} / {{total}}', {
                  visible: visibleEntries.length,
                  total: entries.length,
                })}
          </span>
        </div>

        <div className="market-filter-block">
            <p className="market-filter-title">{t('模型类型')}</p>
            <div className="market-filter-list" role="group" aria-label={t('模型类型')}>
              {modalityOptions
                .filter((opt) => opt.id === 'all' || opt.id === 'vision' || opt.id === 'text' || modalityCounts[opt.id] > 0)
                .map((opt) => (
                  <button
                    key={opt.id}
                    type="button"
                    className={effectiveModality === opt.id ? 'is-active' : undefined}
                    aria-pressed={effectiveModality === opt.id}
                    disabled={opt.id !== 'all' && modalityCounts[opt.id] === 0}
                    onClick={() => setModality(opt.id)}
                  >
                    <span>{t(opt.label)}</span>
                    <span className="market-filter-count">
                      {modalityCounts[opt.id]}
                    </span>
                  </button>
                ))}
            </div>
        </div>

        {vendorOrder.length > 0 && (
          <div className="market-filter-block">
            <p className="market-filter-title">{t('厂商分类')}</p>
            <div className="market-filter-list" role="tablist" aria-label={t('厂商分类')}>
              <button
                type="button"
                role="tab"
                aria-selected={!isSearching && effectiveVendor === 'all'}
                className={!isSearching && effectiveVendor === 'all' ? 'is-active' : undefined}
                onClick={() => {
                  setSelectedVendor('all');
                  setQuery('');
                  setModality('all');
                }}
              >
                <span className="market-filter-vendor">
                  <VendorIcon size={15} />
                  <span>{t('全部厂商')}</span>
                </span>
                <span className="market-filter-count" aria-hidden="true">
                  {entries.length}
                </span>
              </button>

              {vendorOrder.map((vendor) => {
                const selected = !isSearching && effectiveVendor === vendor.key;
                return (
                  <button
                    key={vendor.key}
                    type="button"
                    role="tab"
                    aria-selected={selected}
                    className={selected ? 'is-active' : undefined}
                    onClick={() => {
                      setSelectedVendor(vendor.key);
                      setQuery('');
                      setModality('all');
                    }}
                  >
                    <span className="market-filter-vendor">
                      <VendorIcon family={vendor.family} label={vendor.label} size={15} />
                      <span>{vendor.label}</span>
                    </span>
                    <span className="market-filter-count" aria-hidden="true">
                      {vendor.count}
                    </span>
                  </button>
                );
              })}
            </div>
          </div>
        )}
      </aside>

      <div className="market-stage">
        <span className="sr-only" role="status" aria-live="polite">
          {copyStatus?.state === 'success' &&
            t('{{name}} 已复制', { name: copyStatus.modelName })}
          {copyStatus?.state === 'error' &&
            t('{{name}} 复制失败，请手动复制', { name: copyStatus.modelName })}
        </span>

        {visibleEntries.length === 0 ? (
          <div className="catalog-state">{t('没有符合筛选条件的模型。')}</div>
        ) : viewMode === 'list' ? (
          <div className="market-table-surface">
            <div className="market-table-head" aria-hidden="true">
              <span>{t('模型 ID')}</span>
              <span>{t('接口协议')}</span>
              <span>{t('输入')}</span>
              <span>{t('输出')}</span>
              <span>{t('优惠与操作')}</span>
            </div>

            <div className="market-rows">
              {visibleEntries.map((entry) => {
                const isCopied =
                  copyStatus?.state === 'success' && copyStatus.modelName === entry.modelName;
                return (
                  <article
                    key={entry.modelName}
                    aria-label={entry.modelName}
                    className={`catalog-model market-row${
                      entry.imageSale ? ' catalog-model--image-sale' : ''
                    }`}
                  >
                    <div className="catalog-model__identity market-cell-identity">
                      <span className="market-vendor-badge">
                        <VendorIcon
                          family={entry.providerFamily}
                          label={entry.vendorLabel}
                          size={18}
                        />
                      </span>
                      <div className="market-identity-body">
                        <div className="catalog-model__title-row">
                          <code>{entry.modelName}</code>
                          <button
                            type="button"
                            className="catalog-model__copy-btn"
                            aria-label={t('复制 {{name}}', { name: entry.modelName })}
                            title={t('复制 {{name}}', { name: entry.modelName })}
                            onClick={() => void handleCopyModel(entry.modelName)}
                          >
                            {isCopied ? (
                              <Check aria-hidden="true" size={13} />
                            ) : (
                              <Copy aria-hidden="true" size={13} />
                            )}
                          </button>
                        </div>
                        <div className="market-identity-sub">
                          <span className="market-vendor-text">{entry.vendorLabel}</span>
                          {entryModality(entry) === 'vision' && <ModelVisionBadge />}
                          <ModelConnectivityBadge status={entry.connectivityStatus} />
                        </div>
                      </div>
                    </div>

                    <div className="market-cell-protocols">
                      {entry.endpoints.slice(0, 3).map((ep) => (
                        <span className="market-chip" key={ep.key} title={ep.endpoint}>
                          {t(ep.label)}
                        </span>
                      ))}
                      {entry.supportedOptionsText && (
                        <span className="market-chip market-chip--muted">
                          {entry.supportedOptionsText}
                        </span>
                      )}
                    </div>

                    <div className="market-cell-price">
                      {renderPriceSlot(entry, 'input')}
                    </div>

                    <div className="market-cell-price">
                      {renderPriceSlot(entry, 'output')}
                    </div>

                    <div className="market-cell-actions">
                      <div className="market-badge-wrap">
                        {entry.savingsBadge && (
                          <span
                            className={`market-savings-pill market-savings-pill--${entry.savingsBadge.kind}`}
                            title={
                              entry.savingsBadge.kind === 'image_output_savings'
                                ? renderSavingsLabel(entry.savingsBadge, t, false)
                                : undefined
                            }
                          >
                            {renderSavingsLabel(entry.savingsBadge, t, true)}
                          </span>
                        )}
                      </div>
                      <div className="market-action-btns">
                        <button
                          type="button"
                          className="market-icon-btn"
                          aria-label={t('查看 {{name}} 完整价格', { name: entry.modelName })}
                          title={t('查看 {{name}} 完整价格', { name: entry.modelName })}
                          onClick={() => setActiveModelName(entry.modelName)}
                        >
                          <FileText aria-hidden="true" size={14} />
                          <span>{t('明细')}</span>
                        </button>
                        {mode === 'console' && entry.canTestInConsole && (
                          <a
                            className="market-icon-btn market-icon-btn--test"
                            aria-label={t('测试 {{name}}', { name: entry.modelName })}
                            href={`/console/workbench/text?model=${encodeURIComponent(entry.modelName)}`}
                            title={t('立即测试')}
                          >
                            <FlaskConical aria-hidden="true" size={14} />
                            <span>{t('测试')}</span>
                          </a>
                        )}
                      </div>
                    </div>
                  </article>
                );
              })}
            </div>
          </div>
        ) : (
          <div className="market-grid">
            {visibleEntries.map((entry) => {
              const isCopied =
                copyStatus?.state === 'success' && copyStatus.modelName === entry.modelName;
              return (
                <article
                  key={entry.modelName}
                  aria-label={entry.modelName}
                  className={`catalog-model market-card${
                    entry.imageSale ? ' catalog-model--image-sale' : ''
                  }`}
                >
                  <div className="market-card__top">
                    <div className="catalog-model__identity market-card__identity">
                      <span className="market-vendor-badge">
                        <VendorIcon
                          family={entry.providerFamily}
                          label={entry.vendorLabel}
                          size={18}
                        />
                      </span>
                      <div className="market-identity-body">
                        <div className="catalog-model__title-row">
                          <code>{entry.modelName}</code>
                          <button
                            type="button"
                            className="catalog-model__copy-btn"
                            aria-label={t('复制 {{name}}', { name: entry.modelName })}
                            title={t('复制 {{name}}', { name: entry.modelName })}
                            onClick={() => void handleCopyModel(entry.modelName)}
                          >
                            {isCopied ? (
                              <Check aria-hidden="true" size={13} />
                            ) : (
                              <Copy aria-hidden="true" size={13} />
                            )}
                          </button>
                        </div>
                        <div className="market-identity-sub">
                          <span className="market-vendor-text">{entry.vendorLabel}</span>
                          <ModelConnectivityBadge status={entry.connectivityStatus} />
                        </div>
                      </div>
                    </div>

                    <div className="market-card__top-right">
                      {entry.savingsBadge && (
                        <span
                          className={`market-savings-pill market-savings-pill--${entry.savingsBadge.kind}`}
                          title={
                            entry.savingsBadge.kind === 'image_output_savings'
                              ? renderSavingsLabel(entry.savingsBadge, t, false)
                              : undefined
                          }
                        >
                          {renderSavingsLabel(entry.savingsBadge, t, true)}
                        </span>
                      )}
                      <button
                        type="button"
                        className="market-card__detail-btn"
                        aria-label={t('查看 {{name}} 完整价格', { name: entry.modelName })}
                        title={t('查看 {{name}} 完整价格', { name: entry.modelName })}
                        onClick={() => setActiveModelName(entry.modelName)}
                      >
                        <FileText aria-hidden="true" size={15} />
                      </button>
                    </div>
                  </div>

                  <div className="market-card__tags">
                    <span className="market-chip">{t(entry.modalityLabel)}</span>
                    {entryModality(entry) === 'vision' && <ModelVisionBadge />}
                    {entry.endpoints.slice(0, 2).map((ep) => (
                      <span className="market-chip" key={ep.key}>
                        {t(ep.label)}
                      </span>
                    ))}
                  </div>

                  <div
                    className={`market-card__prices${
                      entry.inputOnly ? ' market-card__prices--single' : ''
                    }`}
                  >
                    <div className="market-card__price-box">
                      {renderPriceSlot(entry, 'input')}
                    </div>
                    {!entry.inputOnly && (
                      <div className="market-card__price-box">
                        {renderPriceSlot(entry, 'output')}
                      </div>
                    )}
                  </div>

                  {mode === 'console' && entry.canTestInConsole && (
                    <div className="market-card__footer">
                      <a
                        className="market-icon-btn market-icon-btn--test"
                        aria-label={t('测试 {{name}}', { name: entry.modelName })}
                        href={`/console/workbench/text?model=${encodeURIComponent(entry.modelName)}`}
                      >
                        <FlaskConical aria-hidden="true" size={13} />
                        <span>{t('立即测试')}</span>
                      </a>
                    </div>
                  )}
                </article>
              );
            })}
          </div>
        )}
      </div>

      {copyStatus?.state === 'success' && (
        <div className="market-toast" aria-hidden="true">
          <Check size={15} />
          <div>
            <strong>{t('已复制')}</strong>
            <code>{copyStatus.modelName}</code>
          </div>
        </div>
      )}

      {activeEntry && (
        <ModelDetailModal
          entry={activeEntry}
          display={display}
          mode={mode}
          isCopied={
            copyStatus?.state === 'success' && copyStatus.modelName === activeEntry.modelName
          }
          onCopy={(name) => void handleCopyModel(name)}
          onClose={() => setActiveModelName(null)}
        />
      )}
    </div>
  );
}
