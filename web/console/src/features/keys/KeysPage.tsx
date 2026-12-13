import {
  Ban,
  Check,
  CheckCircle2,
  ChevronLeft,
  ChevronRight,
  Copy,
  KeyRound,
  Pencil,
  Plus,
  RefreshCw,
  Trash2,
} from 'lucide-react';
import {
  useEffect,
  useMemo,
  useRef,
  useState,
  type FormEvent,
} from 'react';
import { useBlocker } from 'react-router-dom';
import { apiClient } from '../../api/client';
import { copyTextToClipboard } from '../../utils/clipboard';
import {
  getPublicModelFamily,
  parseCreatedToken,
  parsePricingEnvelope,
  parseRevealedTokenKey,
  parseRuntimeStatus,
  parseUserTokenResponse,
  type PricingModel,
  type UserToken,
} from '../../api/contracts';
import { useOneTimeSecret } from './OneTimeSecretProvider';
import { useTokenPageCoordinator } from './useTokenPageCoordinator';
import { localeTag, useLocale } from '../../i18n/locale';

const TOKEN_STATUS_ENABLED = 1;
const TOKEN_STATUS_DISABLED = 2;
const modelFamilies = ['OpenAI', 'Claude', 'Gemini', 'DeepSeek', 'GLM', 'Kimi', 'Qwen', 'other'] as const;

function ModelRestrictionPicker({ name, enabled, selected, models, onToggle, onModel, disabled }: {
  name: string;
  enabled: boolean;
  selected: string[];
  models: PricingModel[];
  onToggle: (enabled: boolean) => void;
  onModel: (model: string, checked: boolean) => void;
  disabled?: boolean;
}) {
  const { t } = useLocale();
  const groups = useMemo(() => {
    const grouped = new Map<string, string[]>();
    const names = new Set<string>();
    for (const model of models) {
      if (names.has(model.model_name)) continue;
      names.add(model.model_name);
      const family = getPublicModelFamily(model.model_name, model.owner_by, model.provider_family) ?? 'other';
      const options = grouped.get(family) ?? [];
      options.push(model.model_name);
      grouped.set(family, options);
    }
    const previous = selected.filter((model) => !names.has(model));
    if (previous.length) grouped.set('unpublished', previous);
    return grouped;
  }, [models, selected]);
  return (
    <fieldset disabled={disabled} className="key-form__fieldset key-form__wide">
      <legend>{name}</legend>
      <label className="console-check">
        <input checked={enabled} type="checkbox" onChange={(event) => onToggle(event.target.checked)} />
        {t('限制可用模型')}
      </label>
      {enabled && (
        <div className="key-model-options">
          {[...modelFamilies, 'unpublished'].map((family) => {
            const options = groups.get(family);
            if (!options?.length) return null;
            const heading = family === 'other' ? t('其他模型') : family === 'unpublished' ? t('已下架的模型') : family;
            return (
              <div className="key-model-options__group" role="group" aria-label={heading} key={family}>
                <strong>{heading}</strong>
                {options.map((model) => (
                  <label className="console-check" key={model}>
                    <input type="checkbox" checked={selected.includes(model)} onChange={(event) => onModel(model, event.target.checked)} />
                    {model}
                  </label>
                ))}
              </div>
            );
          })}
          {!groups.size && <p className="console-empty-inline">{t('暂无可限制的公开模型')}</p>}
        </div>
      )}
    </fieldset>
  );
}

function selectModel(selected: string[], model: string, checked: boolean) {
  return checked ? [...new Set([...selected, model])] : selected.filter((name) => name !== model);
}

interface KeyForm {
  name: string;
  expirationMode: 'never' | 'custom';
  expiresAt: string;
  restrictModels: boolean;
  selectedModels: string[];
  unlimitedQuota: boolean;
  spendingLimit: string;
  allowIPs: string;
}

type FormErrors = Partial<
  Record<'name' | 'expiration' | 'models' | 'spending' | 'ips', string>
>;

const initialForm: KeyForm = {
  name: '',
  expirationMode: 'never',
  expiresAt: '',
  restrictModels: false,
  selectedModels: [],
  unlimitedQuota: true,
  spendingLimit: '',
  allowIPs: '',
};

function parseIPv4(address: string) {
  const parts = address.split('.');
  if (
    parts.length !== 4 ||
    parts.some(
      (part) =>
        !/^(0|[1-9]\d{0,2})$/.test(part) ||
        Number(part) < 0 ||
        Number(part) > 255,
    )
  ) {
    return null;
  }
  return parts.reduce((value, part) => (value << 8) + Number(part), 0) >>> 0;
}

function formatIPv4(value: number) {
  return [24, 16, 8, 0].map((shift) => (value >>> shift) & 255).join('.');
}

function parseIPv6(address: string) {
  if (address.includes('%') || address.includes('.')) {
    return null;
  }
  const halves = address.toLowerCase().split('::');
  if (halves.length > 2) {
    return null;
  }
  const left = halves[0] === '' ? [] : halves[0].split(':');
  const right =
    halves.length === 1 || halves[1] === '' ? [] : halves[1].split(':');
  if (
    [...left, ...right].some((part) => !/^[0-9a-f]{1,4}$/.test(part)) ||
    (halves.length === 1 && left.length !== 8) ||
    (halves.length === 2 && left.length + right.length >= 8)
  ) {
    return null;
  }
  const zeros = Array.from(
    { length: 8 - left.length - right.length },
    () => '0',
  );
  const groups = [...left, ...zeros, ...right].map((part) => Number.parseInt(part, 16));
  return groups.reduce(
    (value, group) => (value << 16n) | BigInt(group),
    0n,
  );
}

function formatIPv6(value: bigint) {
  const groups = Array.from({ length: 8 }, (_, index) =>
    Number((value >> BigInt((7 - index) * 16)) & 0xffffn).toString(16),
  );
  let bestStart = -1;
  let bestLength = 0;
  let currentStart = -1;

  for (let index = 0; index <= groups.length; index += 1) {
    if (index < groups.length && groups[index] === '0') {
      if (currentStart === -1) {
        currentStart = index;
      }
    } else if (currentStart !== -1) {
      const length = index - currentStart;
      if (length > bestLength && length >= 2) {
        bestStart = currentStart;
        bestLength = length;
      }
      currentStart = -1;
    }
  }

  if (bestStart === -1) {
    return groups.join(':');
  }
  const before = groups.slice(0, bestStart).join(':');
  const after = groups.slice(bestStart + bestLength).join(':');
  return `${before}::${after}`;
}

function normalizeIPEntry(entry: string) {
  const segments = entry.split('/');
  if (segments.length > 2 || segments[0].trim() === '') {
    return null;
  }
  const address = segments[0].trim();
  const ipv4 = parseIPv4(address);
  if (ipv4 !== null) {
    const prefix = segments.length === 1 ? 32 : Number(segments[1]);
    if (!Number.isInteger(prefix) || prefix < 0 || prefix > 32) {
      return null;
    }
    const mask = prefix === 0 ? 0 : (0xffffffff << (32 - prefix)) >>> 0;
    return `${formatIPv4(ipv4 & mask)}/${prefix}`;
  }

  const ipv6 = parseIPv6(address);
  if (ipv6 === null) {
    return null;
  }
  const prefix = segments.length === 1 ? 128 : Number(segments[1]);
  if (!Number.isInteger(prefix) || prefix < 0 || prefix > 128) {
    return null;
  }
  const mask =
    prefix === 0
      ? 0n
      : ((1n << BigInt(prefix)) - 1n) << BigInt(128 - prefix);
  return `${formatIPv6(ipv6 & mask)}/${prefix}`;
}

function normalizeAllowIPs(raw: string) {
  const entries = raw
    .split(/[,\r\n]/)
    .map((entry) => entry.trim())
    .filter(Boolean);
  const normalized = entries.map(normalizeIPEntry);
  if (normalized.some((entry) => entry === null)) {
    return null;
  }
  return [...new Set(normalized as string[])].sort().join('\n');
}

function buildCreatePayload(form: KeyForm, quotaPerUnit: number) {
  const errors: FormErrors = {};
  const name = form.name.trim();
  if (name === '') {
    errors.name = '请输入密钥名称';
  } else if (new TextEncoder().encode(name).length > 50) {
    errors.name = '密钥名称不能超过 50 个 UTF-8 字节';
  }

  let expiredTime = -1;
  if (form.expirationMode === 'custom') {
    const parsed = Date.parse(form.expiresAt);
    if (!Number.isFinite(parsed) || parsed <= Date.now()) {
      errors.expiration = '请选择未来的过期时间';
    } else {
      expiredTime = Math.floor(parsed / 1000);
    }
  }

  const selectedModels = [...new Set(form.selectedModels)].sort();
  if (form.restrictModels && selectedModels.length === 0) {
    errors.models = '至少选择一个可用模型';
  }

  let remainQuota = 0;
  if (!form.unlimitedQuota) {
    const spendingLimit = Number(form.spendingLimit);
    if (
      !Number.isFinite(spendingLimit) ||
      spendingLimit <= 0 ||
      spendingLimit > 1_000_000_000
    ) {
      errors.spending = '请输入大于 0 的额度上限';
    } else {
      const convertedQuota = spendingLimit * quotaPerUnit;
      if (!Number.isSafeInteger(convertedQuota) || convertedQuota < 1) {
        errors.spending = '额度必须转换为至少 1 个安全整数内部单位';
      } else {
        remainQuota = convertedQuota;
      }
    }
  }

  const allowIPs = normalizeAllowIPs(form.allowIPs);
  if (allowIPs === null) {
    errors.ips = 'IP 白名单包含无效的 IP 或 CIDR';
  }

  if (Object.keys(errors).length > 0) {
    return { errors, payload: null };
  }
  return {
    errors,
    payload: {
      name,
      status: TOKEN_STATUS_ENABLED,
      expired_time: expiredTime,
      unlimited_quota: form.unlimitedQuota,
      remain_quota: remainQuota,
      model_limits_enabled: form.restrictModels,
      model_limits: form.restrictModels ? selectedModels.join(',') : '',
      allow_ips: allowIPs ?? '',
    },
  };
}

function tokenStatus(token: UserToken) {
  if (token.status === TOKEN_STATUS_ENABLED) {
    return '已启用';
  }
  if (token.status === TOKEN_STATUS_DISABLED) {
    return '已禁用';
  }
  if (token.status === 3) {
    return '已过期';
  }
  return '额度已用尽';
}

function formatExpiration(timestamp: number, locale: 'zh-CN' | 'en') {
  if (timestamp === -1) {
    return '永不过期';
  }
  return new Intl.DateTimeFormat(localeTag(locale), {
    year: 'numeric',
    month: '2-digit',
    day: '2-digit',
  }).format(new Date(timestamp * 1000));
}

export function KeysPage() {
  const { locale, t } = useLocale();
  const [form, setForm] = useState<KeyForm>(initialForm);
  const [formErrors, setFormErrors] = useState<FormErrors>({});
  const {
    pageNumber: tokenPageNumber,
    page: tokenPage,
    loadStatus: tokenLoadStatus,
    navigate: navigateTokenPage,
    revalidate: revalidateTokenPage,
    commitMutation: commitTokenMutation,
  } = useTokenPageCoordinator();
  const [pricing, setPricing] = useState<PricingModel[]>([]);
  const [quotaPerUnit, setQuotaPerUnit] = useState<number | null>(null);
  const [creationStatus, setCreationStatus] = useState<
    'loading' | 'ready' | 'error'
  >('loading');
  const [operationError, setOperationError] = useState(false);
  const [submitting, setSubmitting] = useState(false);
  const [busyTokenID, setBusyTokenID] = useState<number | null>(null);
  const [confirmRevokeID, setConfirmRevokeID] = useState<number | null>(null);
  const [confirmRegenerateID, setConfirmRegenerateID] = useState<number | null>(
    null,
  );
  const [copiedTokenID, setCopiedTokenID] = useState<number | null>(null);
  const [keyActionError, setKeyActionError] = useState<string | null>(null);
  const [modelEditor, setModelEditor] = useState<{ id: number; name: string; enabled: boolean; selected: string[] } | null>(null);
  const [modelEditorError, setModelEditorError] = useState('');
  const copiedTimer = useRef<number | undefined>(undefined);
  const { secretPending, showOneTimeSecret } = useOneTimeSecret();
  const blocker = useBlocker(secretPending);

  const publicModels = useMemo(
    () => [...pricing].sort((a, b) => a.model_name.localeCompare(b.model_name)),
    [pricing],
  );

  useEffect(() => {
    let active = true;
    setCreationStatus('loading');
    void Promise.all([
      apiClient.getResponse<unknown>('/pricing').then(parsePricingEnvelope),
      apiClient.get<unknown>('/status').then(parseRuntimeStatus),
    ])
      .then(([pricingValue, statusValue]) => {
        if (!active) {
          return;
        }
        setPricing(pricingValue.models);
        setQuotaPerUnit(statusValue.quota_per_unit);
        setCreationStatus('ready');
      })
      .catch(() => {
        if (active) {
          setCreationStatus('error');
        }
      });
    return () => {
      active = false;
    };
  }, []);

  useEffect(() => {
    if (!secretPending && blocker.state === 'blocked') {
      blocker.reset();
    }
  }, [blocker, secretPending]);

  useEffect(() => () => window.clearTimeout(copiedTimer.current), []);

  async function createToken(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (quotaPerUnit === null || creationStatus !== 'ready') {
      return;
    }
    const createdPage = tokenPageNumber;
    const result = buildCreatePayload(form, quotaPerUnit);
    setFormErrors(result.errors);
    setOperationError(false);
    if (result.payload === null) {
      return;
    }

    setSubmitting(true);
    try {
      const value = await apiClient.post<unknown>('/token/', result.payload);
      const created = parseCreatedToken(value);
      showOneTimeSecret(created.key, created.key_copyable);
      setForm(initialForm);
      revalidateTokenPage(createdPage);
    } catch {
      setOperationError(true);
    } finally {
      setSubmitting(false);
    }
  }

  async function updateStatus(token: UserToken) {
    const updatedPage = tokenPageNumber;
    const nextStatus =
      token.status === TOKEN_STATUS_ENABLED
        ? TOKEN_STATUS_DISABLED
        : TOKEN_STATUS_ENABLED;
    setBusyTokenID(token.id);
    setOperationError(false);
    try {
      const value = await apiClient.put<unknown, { id: number; status: number }>(
        '/token/?status_only=true',
        { id: token.id, status: nextStatus },
      );
      const updated = parseUserTokenResponse(value);
      commitTokenMutation(updatedPage, (current) => {
        if (!current.items.some((item) => item.id === updated.id)) {
          return null;
        }
        return {
          ...current,
          items: current.items.map((item) =>
            item.id === updated.id ? updated : item,
          ),
        };
      });
      revalidateTokenPage(updatedPage);
    } catch {
      setOperationError(true);
    } finally {
      setBusyTokenID(null);
    }
  }

  async function saveModelLimits(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!modelEditor || busyTokenID !== null || creationStatus !== 'ready') return;
    if (modelEditor.enabled && !modelEditor.selected.length) {
      setModelEditorError(t('请至少选择一个模型'));
      return;
    }
    if (modelEditor.enabled && modelEditor.selected.some(
      (name) => !publicModels.some((model) => model.model_name === name),
    )) {
      setModelEditorError(t('请取消勾选已下架的模型后再保存。'));
      return;
    }
    const updatedPage = tokenPageNumber;
    setBusyTokenID(modelEditor.id);
    setModelEditorError('');
    try {
      const updated = parseUserTokenResponse(await apiClient.put('/token/?model_limits_only=true', {
        id: modelEditor.id,
        model_limits_enabled: modelEditor.enabled,
        model_limits: modelEditor.enabled ? modelEditor.selected.join(',') : '',
      }));
      commitTokenMutation(updatedPage, (current) => ({
        ...current, items: current.items.map((item) => item.id === updated.id ? updated : item),
      }));
      revalidateTokenPage(updatedPage);
      setModelEditor(null);
    } catch {
      setModelEditorError(t('模型权限更新失败，请重试。'));
    } finally {
      setBusyTokenID(null);
    }
  }

  async function revokeToken(tokenID: number) {
    const revokedPage = tokenPageNumber;
    setBusyTokenID(tokenID);
    setOperationError(false);
    try {
      await apiClient.delete<unknown>(`/token/${tokenID}`);
      const updatedPage = commitTokenMutation(revokedPage, (current) => {
        if (!current.items.some((token) => token.id === tokenID)) {
          return null;
        }
        return {
          ...current,
          total: Math.max(0, current.total - 1),
          items: current.items.filter((token) => token.id !== tokenID),
        };
      });
      revalidateTokenPage(revokedPage);
      if (
        updatedPage !== null &&
        updatedPage.items.length === 0 &&
        revokedPage > 1
      ) {
        navigateTokenPage(revokedPage - 1);
      }
      setConfirmRevokeID(null);
    } catch {
      setOperationError(true);
    } finally {
      setBusyTokenID(null);
    }
  }

  async function copyTokenKey(token: UserToken) {
    setBusyTokenID(token.id);
    setKeyActionError(null);
    try {
      const value = await apiClient.post<unknown>(`/token/${token.id}/key`);
      await copyTextToClipboard(parseRevealedTokenKey(value));
      setCopiedTokenID(token.id);
      window.clearTimeout(copiedTimer.current);
      copiedTimer.current = window.setTimeout(() => setCopiedTokenID(null), 2000);
    } catch {
      setKeyActionError('复制失败，请稍后重试。');
    } finally {
      setBusyTokenID(null);
    }
  }

  async function regenerateTokenKey(tokenID: number) {
    const regeneratedPage = tokenPageNumber;
    setBusyTokenID(tokenID);
    setKeyActionError(null);
    try {
      const value = await apiClient.post<unknown>(`/token/${tokenID}/regenerate`);
      const regenerated = parseCreatedToken(value);
      commitTokenMutation(regeneratedPage, (current) => {
        if (!current.items.some((item) => item.id === tokenID)) {
          return null;
        }
        return {
          ...current,
          items: current.items.map((item) =>
            item.id === tokenID
              ? {
                  ...item,
                  key_prefix: `${regenerated.key_prefix}...`,
                  key_copyable: regenerated.key_copyable,
                }
              : item,
          ),
        };
      });
      setConfirmRegenerateID(null);
      showOneTimeSecret(regenerated.key, regenerated.key_copyable);
      revalidateTokenPage(regeneratedPage);
    } catch {
      setKeyActionError('重新生成失败，原来的 Key 仍然有效，请稍后重试。');
    } finally {
      setBusyTokenID(null);
    }
  }

  const tokens = tokenPage?.items ?? [];
  const tokenPageCount =
    tokenPage === null
      ? 1
      : Math.max(1, Math.ceil(tokenPage.total / tokenPage.page_size));

  return (
    <div className="console-page">
      <header className="console-page__header">
        <div>
          <p className="console-eyebrow">{t('访问凭证')}</p>
          <h1>{t('API 密钥')}</h1>
        </div>
        <p>{t('创建受模型、额度、来源 IP 和有效期约束的访问凭证。')}</p>
      </header>

      <section className="console-panel" aria-labelledby="create-key-heading">
        <div className="console-panel__heading">
          <Plus aria-hidden="true" size={19} />
          <h2 id="create-key-heading">{t('创建密钥')}</h2>
        </div>
        {creationStatus === 'loading' && (
          <div className="console-state" aria-live="polite" aria-busy="true">
            {t('正在加载创建选项...')}
          </div>
        )}
        {creationStatus === 'error' && (
          <div className="console-state console-state--error" role="alert">
            {t('创建选项加载失败，请刷新后重试。')}
          </div>
        )}
        {creationStatus === 'ready' && (
          <form className="key-form" onSubmit={createToken} noValidate>
          <div className="console-field key-form__wide">
            <label htmlFor="key-name">{t('密钥名称')}</label>
            <input
              aria-invalid={formErrors.name !== undefined}
              id="key-name"
              maxLength={50}
              value={form.name}
              onChange={(event) =>
                setForm((current) => ({ ...current, name: event.target.value }))
              }
            />
            {formErrors.name && (
              <p className="console-field__error">{t(formErrors.name)}</p>
            )}
          </div>

          <div className="console-field">
            <label htmlFor="key-expiration-mode">{t('有效期')}</label>
            <select
              id="key-expiration-mode"
              value={form.expirationMode}
              onChange={(event) =>
                setForm((current) => ({
                  ...current,
                  expirationMode: event.target.value as KeyForm['expirationMode'],
                }))
              }
            >
              <option value="never">{t('永不过期')}</option>
              <option value="custom">{t('指定时间')}</option>
            </select>
          </div>
          {form.expirationMode === 'custom' && (
            <div className="console-field">
              <label htmlFor="key-expiration">{t('过期时间')}</label>
              <input
                aria-invalid={formErrors.expiration !== undefined}
                id="key-expiration"
                type="datetime-local"
                value={form.expiresAt}
                onChange={(event) =>
                  setForm((current) => ({
                    ...current,
                    expiresAt: event.target.value,
                  }))
                }
              />
              {formErrors.expiration && (
                <p className="console-field__error">{t(formErrors.expiration)}</p>
              )}
            </div>
          )}

          <ModelRestrictionPicker name={t('模型权限')} enabled={form.restrictModels} selected={form.selectedModels} models={publicModels}
            onToggle={(restrictModels) => setForm((prev) => ({ ...prev, restrictModels }))}
            onModel={(model, checked) => setForm((prev) => ({ ...prev, selectedModels: selectModel(prev.selectedModels, model, checked) }))} />
          {formErrors.models && <p className="console-field__error key-form__wide">{t(formErrors.models)}</p>}

          <fieldset className="key-form__fieldset">
            <legend>{t('额度限制')}</legend>
            <label className="console-check">
              <input
                checked={form.unlimitedQuota}
                type="checkbox"
                onChange={(event) =>
                  setForm((current) => ({
                    ...current,
                    unlimitedQuota: event.target.checked,
                  }))
                }
              />
              {t('不限制密钥额度')}
            </label>
            {!form.unlimitedQuota && (
              <div className="console-field console-field--nested">
                <label htmlFor="key-spending-limit">{t('额度上限 (U)')}</label>
                <input
                  aria-invalid={formErrors.spending !== undefined}
                  id="key-spending-limit"
                  inputMode="decimal"
                  min="0"
                  step="0.01"
                  type="number"
                  value={form.spendingLimit}
                  onChange={(event) =>
                    setForm((current) => ({
                      ...current,
                      spendingLimit: event.target.value,
                    }))
                  }
                />
                {formErrors.spending && (
                  <p className="console-field__error">{t(formErrors.spending)}</p>
                )}
              </div>
            )}
          </fieldset>

          <div className="console-field key-form__wide">
            <label htmlFor="key-allow-ips">{t('IP 白名单')}</label>
            <textarea
              aria-invalid={formErrors.ips !== undefined}
              id="key-allow-ips"
              placeholder="192.0.2.10&#10;2001:db8::/48"
              rows={3}
              value={form.allowIPs}
              onChange={(event) =>
                setForm((current) => ({
                  ...current,
                  allowIPs: event.target.value,
                }))
              }
            />
            <p className="console-field__help">{t('每行一个 IP 或 CIDR，留空允许任意来源。')}</p>
            {formErrors.ips && (
              <p className="console-field__error">{t(formErrors.ips)}</p>
            )}
          </div>

          {operationError && (
            <p className="console-alert key-form__wide" role="alert">
              {t('操作失败，请稍后重试。')}
            </p>
          )}
            <button
              className="console-button console-button--primary key-form__submit"
              disabled={submitting || creationStatus !== 'ready'}
              type="submit"
            >
              <KeyRound aria-hidden="true" size={17} />
              {submitting ? t('正在创建...') : t('创建 API Key')}
            </button>
          </form>
        )}
      </section>

      <section className="console-section" aria-labelledby="key-list-heading">
        <div className="console-section__heading">
          <div>
            <p className="console-eyebrow">{t('现有凭证')}</p>
            <h2 id="key-list-heading">{t('密钥列表')}</h2>
          </div>
          {tokenLoadStatus === 'ready' && tokenPage !== null && (
            <span>{t('{{count}} 个', { count: tokenPage.total })}</span>
          )}
        </div>
        {modelEditor && (
          <form className="key-form" onSubmit={saveModelLimits}>
            <ModelRestrictionPicker name={t('编辑 {{name}} 的模型权限', { name: modelEditor.name })}
              enabled={modelEditor.enabled} selected={modelEditor.selected} models={publicModels} disabled={busyTokenID !== null}
              onToggle={(enabled) => setModelEditor((prev) => prev && ({ ...prev, enabled }))}
              onModel={(model, checked) => setModelEditor((prev) => prev && ({ ...prev, selected: selectModel(prev.selected, model, checked) }))} />
            {modelEditorError && <p className="console-alert key-form__wide" role="alert">{modelEditorError}</p>}
            <div className="console-actions key-form__wide">
              <button className="console-button console-button--primary" type="submit" disabled={busyTokenID !== null || creationStatus !== 'ready'}>{t('保存模型权限')}</button>
              <button className="console-button console-button--secondary" type="button" disabled={busyTokenID !== null} onClick={() => setModelEditor(null)}>{t('取消')}</button>
            </div>
          </form>
        )}
        {tokenLoadStatus === 'loading' && (
          <div className="console-state" aria-live="polite" aria-busy="true">
            {t('正在加载密钥...')}
          </div>
        )}
        {tokenLoadStatus === 'error' && (
          <div className="console-state console-state--error" role="alert">
            {t('密钥数据加载失败，请刷新后重试。')}
          </div>
        )}
        {tokenLoadStatus === 'ready' && tokens.length === 0 && (
          <div className="console-state">{t('尚未创建 API 密钥。')}</div>
        )}
        {tokenLoadStatus === 'ready' && tokens.length > 0 && (
          <>
            {keyActionError && (
              <p className="console-alert" role="alert">
                {t(keyActionError)}
              </p>
            )}
            <div className="console-table-wrap">
              <table className="console-table">
                <thead>
                  <tr>
                    <th scope="col">{t('名称')}</th>
                    <th scope="col">Key</th>
                    <th scope="col">{t('状态')}</th>
                    <th scope="col">{t('有效期')}</th>
                    <th scope="col">{t('限制')}</th>
                    <th scope="col">{t('操作')}</th>
                  </tr>
                </thead>
                <tbody>
                  {tokens.map((token) => (
                    <tr key={token.id}>
                      <td>
                        <strong>{token.name}</strong>
                      </td>
                      <td>
                        <div className="key-secret">
                          <code>{token.key_prefix}</code>
                          {token.key_copyable ? (
                            <button
                              aria-label={
                                copiedTokenID === token.id
                                  ? t('已复制 {{name}} 的完整 Key', {
                                      name: token.name,
                                    })
                                  : t('复制 {{name}} 的完整 Key', {
                                      name: token.name,
                                    })
                              }
                              className="console-icon-action"
                              disabled={busyTokenID === token.id}
                              type="button"
                              onClick={() => void copyTokenKey(token)}
                            >
                              {copiedTokenID === token.id ? (
                                <Check aria-hidden="true" size={16} />
                              ) : (
                                <Copy aria-hidden="true" size={16} />
                              )}
                              {copiedTokenID === token.id
                                ? t('已复制')
                                : t('复制')}
                            </button>
                          ) : confirmRegenerateID === token.id ? (
                            <span className="key-secret__confirm">
                              <span>{t('旧 Key 会立即失效')}</span>
                              <button
                                className="console-icon-action console-icon-action--danger"
                                disabled={busyTokenID === token.id}
                                type="button"
                                onClick={() => void regenerateTokenKey(token.id)}
                              >
                                <RefreshCw aria-hidden="true" size={16} />
                                {t('确认重新生成')}
                              </button>
                              <button
                                className="console-icon-action"
                                type="button"
                                onClick={() => setConfirmRegenerateID(null)}
                              >
                                {t('取消')}
                              </button>
                            </span>
                          ) : (
                            <button
                              aria-label={t('重新生成 {{name}} 的 Key', {
                                name: token.name,
                              })}
                              className="console-icon-action"
                              disabled={busyTokenID === token.id}
                              title={t('这个 Key 创建较早，无法再次显示。重新生成后即可随时复制。')}
                              type="button"
                              onClick={() => setConfirmRegenerateID(token.id)}
                            >
                              <RefreshCw aria-hidden="true" size={16} />
                              {t('重新生成')}
                            </button>
                          )}
                        </div>
                      </td>
                      <td>
                        <span
                          className={`console-status console-status--${
                            token.status === TOKEN_STATUS_ENABLED
                              ? 'success'
                              : 'muted'
                          }`}
                        >
                          {t(tokenStatus(token))}
                        </span>
                      </td>
                      <td>{formatExpiration(token.expired_time, locale)}</td>
                      <td className="key-limits">
                        <span>
                          {token.model_limits_enabled
                            ? token.model_limits
                            : t('全部模型')}
                        </span>
                        <span>{token.allow_ips || t('任意来源 IP')}</span>
                      </td>
                      <td>
                        <div className="console-actions">
                          <button className="console-icon-action" type="button" disabled={busyTokenID !== null || creationStatus !== 'ready'}
                            aria-label={t('编辑 {{name}} 的模型权限', { name: token.name })} title={t('编辑模型权限')}
                            onClick={() => {
                              setModelEditorError('');
                              setModelEditor({
                                id: token.id, name: token.name, enabled: token.model_limits_enabled,
                                selected: [...new Set(token.model_limits.split(',').map((value) => value.trim()).filter(Boolean))],
                              });
                            }}>
                            <Pencil size={16} aria-hidden="true" />
                          </button>
                          <button
                            className="console-icon-action"
                            disabled={busyTokenID === token.id}
                            title={
                              token.status === TOKEN_STATUS_ENABLED
                                ? t('禁用密钥')
                                : t('启用密钥')
                            }
                            type="button"
                            onClick={() => void updateStatus(token)}
                          >
                            {token.status === TOKEN_STATUS_ENABLED ? (
                              <Ban aria-hidden="true" size={16} />
                            ) : (
                              <CheckCircle2 aria-hidden="true" size={16} />
                            )}
                            {token.status === TOKEN_STATUS_ENABLED
                              ? t('禁用')
                              : t('启用')}
                          </button>
                          {confirmRevokeID === token.id ? (
                            <>
                              <button
                                className="console-icon-action console-icon-action--danger"
                                disabled={busyTokenID === token.id}
                                type="button"
                                onClick={() => void revokeToken(token.id)}
                              >
                                <Trash2 aria-hidden="true" size={16} />
                                {t('确认撤销')}
                              </button>
                              <button
                                className="console-icon-action"
                                type="button"
                                onClick={() => setConfirmRevokeID(null)}
                              >
                                {t('取消')}
                              </button>
                            </>
                          ) : (
                            <button
                              className="console-icon-action console-icon-action--danger"
                              disabled={busyTokenID === token.id}
                              type="button"
                              onClick={() => setConfirmRevokeID(token.id)}
                            >
                              <Trash2 aria-hidden="true" size={16} />
                              {t('撤销')}
                            </button>
                          )}
                        </div>
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
            <nav className="console-pagination" aria-label={t('密钥分页')}>
              <button
                aria-label={t('上一页')}
                className="console-icon-action"
                disabled={tokenPageNumber <= 1}
                title={t('上一页')}
                type="button"
                onClick={() => navigateTokenPage(tokenPageNumber - 1)}
              >
                <ChevronLeft aria-hidden="true" size={17} />
              </button>
              <span>{t('第 {{page}} / {{pages}} 页', { page: tokenPageNumber, pages: tokenPageCount })}</span>
              <button
                aria-label={t('下一页')}
                className="console-icon-action"
                disabled={tokenPageNumber >= tokenPageCount}
                title={t('下一页')}
                type="button"
                onClick={() => navigateTokenPage(tokenPageNumber + 1)}
              >
                <ChevronRight aria-hidden="true" size={17} />
              </button>
            </nav>
          </>
        )}
      </section>
    </div>
  );
}
