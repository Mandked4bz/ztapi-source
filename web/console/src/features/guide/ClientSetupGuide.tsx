import { Check, Copy, RefreshCw, TriangleAlert } from 'lucide-react';
import { useEffect, useRef, useState, useSyncExternalStore } from 'react';
import { Link } from 'react-router-dom';
import { apiClient, getAuthSession, subscribeAuthSession } from '../../api/client';
import { parseUserModelCatalog, type UserModelCatalogItem } from '../../api/contracts';
import { useLocale } from '../../i18n/locale';
import { getClientSetup, guideClients, type GuideClient } from './client-setup';
import { codexQualifiedModel, codexRecommendedModels, codexRootNotice } from './codex-setup';
import { CodexKeySetup, CodexMissingKeyNotes } from './CodexKeySetup';
import { copyTextToClipboard } from '../../utils/clipboard';

export function ClientSetupGuide() {
  const { t } = useLocale();
  const user = useSyncExternalStore(subscribeAuthSession, getAuthSession, getAuthSession)?.user;
  const account = user ? `${user.id}:${user.group}` : 'anonymous';
  const [catalog, setCatalog] = useState<{
    account: string;
    status: 'loading' | 'ready' | 'error';
    models: UserModelCatalogItem[];
  }>({ account, status: 'loading', models: [] });
  const [reload, setReload] = useState(0);
  const [selection, setSelection] = useState({ account, modelID: '' });
  const [client, setClient] = useState<GuideClient>('openai');
  const [copyStatus, setCopyStatus] = useState<'idle' | 'success' | 'error'>('idle');
  const copyAttempt = useRef(0);
  const status = catalog.account === account ? catalog.status : 'loading';
  const models = status === 'ready' ? catalog.models : [];
  const model = selection.account === account
    ? models.find((item) => item.model_name === selection.modelID)
    : undefined;
  const setup = getClientSetup(model, client, t(codexRootNotice));
  const availableRecommendations = client === 'codex'
    ? codexRecommendedModels.filter(({ id }) => models.some((item) =>
      item.model_name === id && getClientSetup(item, 'codex').snippet !== null))
    : [];

  useEffect(() => {
    let active = true;
    setCatalog({ account, status: 'loading', models: [] });
    setSelection({ account, modelID: '' });
    void apiClient.getResponse<unknown>('/user/models')
      .then(parseUserModelCatalog)
      .then(({ catalog: items }) => {
        if (active) setCatalog({ account, status: 'ready', models: items });
      })
      .catch(() => {
        if (active) setCatalog({ account, status: 'error', models: [] });
      });
    return () => { active = false; };
  }, [account, reload]);

  useEffect(() => {
    copyAttempt.current += 1;
    setCopyStatus('idle');
    return () => { copyAttempt.current += 1; };
  }, [account, client, setup.snippet, reload]);

  async function copyConfig() {
    if (!setup.snippet) return;
    const attempt = ++copyAttempt.current;
    setCopyStatus('idle');
    try {
      await copyTextToClipboard(setup.snippet);
      if (attempt === copyAttempt.current) setCopyStatus('success');
    } catch {
      if (attempt === copyAttempt.current) setCopyStatus('error');
    }
  }

  return (
    <section className="console-section" aria-labelledby="client-setup-heading">
      <div className="console-section__heading">
        <div>
          <p className="console-eyebrow">{t('客户端接入')}</p>
          <h2 id="client-setup-heading">{t('模型与客户端配置')}</h2>
        </div>
      </div>

      <div className="guide-reference__grid">
        <div className="console-field">
          <label htmlFor="guide-setup-model">{t('接入模型')}</label>
          <select id="guide-setup-model" value={model?.model_name ?? ''}
            disabled={status !== 'ready' || models.length === 0}
            onChange={(event) => setSelection({ account, modelID: event.target.value })}>
            <option value="">{t('选择模型 ID')}</option>
            {availableRecommendations.length > 0 && <optgroup label={t('常用推荐模型')}>
              {availableRecommendations.map(({ id }) => <option key={id} value={id}>{id}</option>)}
            </optgroup>}
            {models.filter((item) => !availableRecommendations.some(({ id }) => id === item.model_name))
              .map((item) => <option key={item.model_name} value={item.model_name}>{item.model_name}</option>)}
          </select>
        </div>
        <div className="console-field">
          <label htmlFor="guide-setup-client">{t('客户端')}</label>
          <select id="guide-setup-client" value={client}
            onChange={(event) => setClient(event.target.value as GuideClient)}>
            {guideClients.map((item) => <option key={item.id} value={item.id}>{t(item.label)}</option>)}
          </select>
        </div>
      </div>

      {status === 'loading' && <div className="console-state" aria-live="polite" aria-busy="true">{t('正在加载模型目录...')}</div>}
      {status === 'error' && (
        <div className="console-state console-state--error" role="alert">
          <TriangleAlert aria-hidden="true" size={19} />
          {t('模型目录加载失败，无法确认客户端配置。')}
          <button className="console-button console-button--secondary" type="button" onClick={() => setReload((value) => value + 1)}>
            <RefreshCw aria-hidden="true" size={16} />{t('重试加载模型')}
          </button>
        </div>
      )}
      {status === 'ready' && models.length === 0 && <div className="console-state">{t('当前账户暂无可调用模型。')}</div>}

      <p role="note" aria-label={t('客户端接入状态')}>{t(setup.message)}</p>
      {model && (
        <dl className="guide-reference__grid">
          <div><dt>{t('模型 ID')}</dt><dd><code aria-label={t('所选模型 ID')}>{model.model_name}</code></dd></div>
          <div><dt>{t('目录声明的端点')}</dt><dd><code>{model.supported_endpoint_types.join(', ')}</code></dd></div>
          <div><dt>{t('所需请求地址')}</dt><dd><code>{`POST ${setup.path}`}</code></dd></div>
          {setup.editPath && <div><dt>{t('参考图编辑')}</dt><dd><code>{`POST ${setup.editPath}`}</code></dd></div>}
        </dl>
      )}

      {setup.snippet && (
        <>
          <dl className="guide-reference__grid">
            <div><dt>Base URL</dt><dd><code>{setup.baseURL}</code></dd></div>
            <div><dt>{t('鉴权方式')}</dt><dd><code>{setup.auth}</code></dd></div>
          </dl>
          <p>{t(client === 'codex' ? 'env_key 是环境变量名称，不是密钥本身；固定保留 ZTAPI_API_KEY，真实 Key 在启动终端中隐藏输入。' : '配置已使用所选公开模型 ID；将 YOUR_ZTAPI_API_KEY 替换为你的密钥，不要使用供应商模型别名。')}</p>
          {setup.endpoint === 'images' && <p>{t('Cherry Studio、LobeChat 和 Dify 等客户端，仅在所用版本支持 OpenAI Images 接口且提供绘图面板时可按上方地址配置；未逐一验收。')}</p>}
          {client === 'codex' && <p>{t('将 TOML 配置合并到本机 Codex 配置文件，在启动 Codex 的终端设置 ZTAPI_API_KEY；不要覆盖已有配置或使用 ChatGPT 登录凭据。')}</p>}
          {client === 'codex' && <p>{t(model?.model_name === codexQualifiedModel
            ? '此模板包含 web_search = "live"；仅 zt-claude-opus-5 的指定 CLI 版本已验收托管搜索。'
            : '此模板不自动开启 web_search = "live"。切换到此模型时，请移除从 Opus 5 配置保留的该行；目录声明不代表搜索已验收。')}</p>}
          {client === 'codex' && <p><Link to="/docs/codex">{t('查看 Codex 完整接入说明')}</Link></p>}
          {client === 'claude-code' && <p>{t('Claude Code 使用不带 /v1 的 Base URL，客户端会追加 /v1/messages。示例清除当前终端中冲突的 ANTHROPIC_AUTH_TOKEN，使用 API Key。')}</p>}
          <div className="guide-code-workbench">
            <div className="guide-code-panel">
              <div className="guide-code-toolbar">
                <span>{setup.format}</span>
                <button type="button" onClick={() => void copyConfig()}>
                  {copyStatus === 'success' ? <Check aria-hidden size={15} /> : <Copy aria-hidden size={15} />}{t('复制配置')}
                </button>
              </div>
              <pre data-testid="client-setup-code"><code>{setup.snippet}</code></pre>
              <span className="guide-copy-status" role="status" aria-label={t('配置复制结果')} aria-live="polite">
                {copyStatus === 'success' && t('已复制')}
                {copyStatus === 'error' && t('复制失败，请手动复制')}
              </span>
            </div>
          </div>
          {client === 'codex' && (
            <div className="guide-code-workbench">
              <details>
                <summary>{t('永久保存密钥')}</summary>
                <CodexKeySetup />
              </details>
              <details>
                <summary>{t('先解决 Missing environment variable')}</summary>
                <CodexMissingKeyNotes />
              </details>
            </div>
          )}
        </>
      )}

      <aside className="console-alert" role="note" aria-label={t('能力边界')}>
        <div>
          <strong>{t('端点声明不等于客户端完整验收')}</strong>
          <p>{t('未验证的能力不得从基本文本返回推断：流式输出、工具往返、strict JSON、图像输入和客户端 beta 功能均需按模型、路由和客户端版本单独验收。上方验收状态仅覆盖明确列出的范围。')}</p>
          <p>{t('不支持（仅 Responses → Chat 转换路径）：previous_response_id、服务端 conversation、file_search 和原生 grammar 强制执行；多轮请求需携带完整历史。此限制不能外推到原生 Responses 路径。')}</p>
          <p>{t('Opus 5 已通过网关托管搜索和网页读取验收，工具费用单独结算；不代表其他型号或所有客户端版本均已验收。Cursor Tab 等封闭产品功能不属于 API 网关提供的能力。')}</p>
        </div>
      </aside>
    </section>
  );
}
