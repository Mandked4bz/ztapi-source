import { claudeCodePosixExample } from '../guide/claude-example';
import {
  BookOpen,
  Cable,
  CircleHelp,
  Code2,
  Check,
  Copy,
  Download,
  Boxes,
  Headset,
  KeyRound,
  Send,
  Terminal,
  UserRound,
  Info,
  Scale,
} from 'lucide-react';
import { Link, useLocation, useParams } from 'react-router-dom';
import type { ReactNode } from 'react';
import { useEffect, useRef, useState } from 'react';
import { PublicHeader } from '../../components/layout/PublicHeader';
import { useLocale } from '../../i18n/locale';
import manifest from './docs-manifest.json';
import { SourceOffer } from './SourceOffer';
import { copyTextToClipboard } from '../../utils/clipboard';
import { usePublicPageMeta } from '../../utils/pageMeta';
import { codexConfig, codexQualifiedModel, codexRecommendedModels, codexRootNotice, codexWindowsKey, codexPosixKey, codexPosixLauncher, codexWindowsLauncher } from '../guide/codex-setup';
import { CodexKeySetup, CodexMissingKeyNotes } from '../guide/CodexKeySetup';
import './docs.css';

type DocSection = 'api' | 'integration' | 'codex' | 'user-guide' | 'faq' | 'resource-disclosure' | 'license';

const BASE_URL = manifest.baseUrl;
const ORIGIN = manifest.origin;

const icons = { api: Code2, integration: Cable, codex: Terminal, 'user-guide': UserRound, faq: CircleHelp, 'resource-disclosure': Info, license: Scale };
const sections = manifest.sections.map((section) => ({
  ...section, id: section.id as DocSection, icon: icons[section.id as DocSection],
}));
const endpointRows = manifest.endpoints;

const curlExample = `curl ${BASE_URL}/chat/completions \\
  -H "Authorization: Bearer \${ZTAPI_API_KEY}" \\
  -H "Content-Type: application/json" \\
  -d '{
    "model": "YOUR_MODEL_ID",
    "messages": [{"role": "user", "content": "你好"}]
  }'`;

const pythonExample = `from openai import OpenAI

client = OpenAI(
    api_key="YOUR_ZTAPI_API_KEY",
    base_url="${BASE_URL}",
)

response = client.chat.completions.create(
    model="YOUR_MODEL_ID",
    messages=[{"role": "user", "content": "你好"}],
)
print(response.choices[0].message.content)`;

const claudeCodeWindowsExample = `$secure = Read-Host "ZTAPI API Key" -AsSecureString
$bstr = [Runtime.InteropServices.Marshal]::SecureStringToBSTR($secure)
try { $env:ANTHROPIC_AUTH_TOKEN = [Runtime.InteropServices.Marshal]::PtrToStringBSTR($bstr) }
finally { [Runtime.InteropServices.Marshal]::ZeroFreeBSTR($bstr) }
$env:ANTHROPIC_BASE_URL = "${ORIGIN}"
claude --model zt-claude-sonnet-5`;

function ApiReference() {
  const { t } = useLocale();
  return (
    <>
      <DocsHeading
        eyebrow={t('开发者文档')}
        title={t('API 手册')}
        summary={t('查看统一鉴权方式、公开端点和请求规范。')}
      />
      <DocsSection id="section-1" title={t('基础信息')}>
        <dl className="docs-facts">
          <div><dt>Base URL</dt><dd><code>{BASE_URL}</code></dd></div>
          <div><dt>{t('Anthropic 原生地址')}</dt><dd><code>{ORIGIN}</code></dd></div>
          <div><dt>{t('鉴权方式')}</dt><dd><code>Authorization: Bearer YOUR_ZTAPI_API_KEY</code></dd></div>
          <div><dt>Content-Type</dt><dd><code>application/json</code></dd></div>
        </dl>
      </DocsSection>
      <DocsSection id="section-2" title={t('公开端点')}>
        <div className="docs-table-wrap">
          <table className="docs-table">
            <thead><tr><th>{t('方法')}</th><th>{t('路径')}</th><th>{t('用途')}</th></tr></thead>
            <tbody>
              {endpointRows.map(([method, path, purpose]) => (
                <tr key={`${method}-${path}`}>
                  <td><span className={`docs-method docs-method--${method.toLowerCase()}`}>{method}</span></td>
                  <td><code>{path}</code></td>
                  <td>{t(purpose)}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      </DocsSection>
      <DocsSection id="section-3" title={t('最小请求示例')}>
        <CodeSample label="cURL" code={curlExample} />
      </DocsSection>
    </>
  );
}

function IntegrationGuide() {
  const { t } = useLocale();
  return (
    <>
      <DocsHeading
        eyebrow={t('快速接入')}
        title={t('集成指南')}
        summary={t('支持 Claude Code、Cursor、Cline / Roo Code、Cherry Studio、Codex 与标准 OpenAI / Anthropic / Gemini SDK 直连。')}
      />
      <DocsSection id="section-4" title={t('三步完成接入')}>
        <ol className="docs-steps">
          <li><span>01</span><div><strong>{t('创建 API Key')}</strong><p>{t('登录控制台创建密钥，密钥创建后可在密钥列表随时安全复制。')}</p></div></li>
          <li><span>02</span><div><strong>{t('选择模型 ID')}</strong><p>{t('在模型市场或控制台模型支持页一键复制准确的公开模型 ID（如 zt-claude-sonnet-5）。')}</p></div></li>
          <li><span>03</span><div><strong>{t('按客户端协议填入地址')}</strong><p>{t('OpenAI 兼容客户端填 https://ztapi.vip/v1；Claude Code 原生协议填 https://ztapi.vip。')}</p></div></li>
        </ol>
      </DocsSection>

      <DocsSection id="clients" title={t('主流客户端 3 分钟配置')}>
        <div className="docs-client-grid">
          <div className="docs-client-card">
            <div className="docs-client-card__head">
              <strong>Claude Code</strong>
              <span>{t('Anthropic 原生协议')}</span>
            </div>
            <p>{t('Claude Code 走 Anthropic 原生 Messages 协议，请配置 ANTHROPIC_BASE_URL=https://ztapi.vip（末尾不要加 /v1）与 ANTHROPIC_AUTH_TOKEN，通过 --model 指定公开模型 ID。')}</p>
            <CodeSample label="Claude Code (macOS / Linux)" code={claudeCodePosixExample} />
            <CodeSample label="Claude Code (PowerShell)" code={claudeCodeWindowsExample} />
          </div>

          <div className="docs-client-card">
            <div className="docs-client-card__head">
              <strong>Cursor / Cline / Roo Code</strong>
              <span>{t('OpenAI 兼容协议')}</span>
            </div>
            <dl className="docs-facts">
              <div><dt>{t('接口类型')}</dt><dd><code>OpenAI Compatible</code></dd></div>
              <div><dt>Base URL</dt><dd><code>{BASE_URL}</code></dd></div>
              <div><dt>{t('模型名称')}</dt><dd>{t('从模型市场复制完整公开模型 ID（如 zt-claude-sonnet-5、zt-gpt-5.4）手动填入自定义模型列表')}</dd></div>
            </dl>
            <p>{t('避坑提示：在 Cursor 中开启 Override OpenAI Base URL 时，仅对自定义填入的公开模型生效；Cursor Tab 代码补全属于官方私有订阅功能，不走自定义 API 网关。')}</p>
          </div>

          <div className="docs-client-card">
            <div className="docs-client-card__head">
              <strong>Cherry Studio / LobeChat / Dify</strong>
              <span>{t('多协议直连')}</span>
            </div>
            <dl className="docs-facts">
              <div><dt>{t('OpenAI 兼容地址')}</dt><dd><code>{BASE_URL}</code></dd></div>
              <div><dt>{t('Anthropic 兼容地址')}</dt><dd><code>{ORIGIN}</code></dd></div>
              <div><dt>{t('Gemini 原生地址')}</dt><dd><code>{ORIGIN}</code></dd></div>
            </dl>
            <p>{t('避坑提示：Cherry Studio 填写 OpenAI 地址时填 https://ztapi.vip/v1 即可（客户端会自动拼接 /chat/completions）；若末尾多加了 /chat/completions 会导致 404。支持直接点击“获取模型列表”自动拉取当前可用模型。')}</p>
          </div>
        </div>
      </DocsSection>

      <DocsSection id="section-5" title={t('Codex CLI / 桌面版')}>
        <p>{t('使用完整 Responses 配置接入 Codex，包含模型能力目录、联网搜索和网页读取。')}</p>
        <Link className="docs-model-link" to="/docs/codex">{t('查看 Codex 完整接入说明')}</Link>
      </DocsSection>

      <DocsSection id="section-6" title={t('Python 示例')}>
        <CodeSample label="Python" code={pythonExample} />
      </DocsSection>

      <DocsSection id="section-7" title={t('选择正确的接口')}>
        <div className="docs-callout">
          <strong>{t('按模型支持页标注的调用地址接入')}</strong>
          <p>{t('Responses-only 模型使用 /v1/responses；图片和视频模型使用各自的专用端点；推理尚未开始即被上游拒绝的异常请求系统自动释放预占额度。')}</p>
        </div>
      </DocsSection>
    </>
  );
}

function CodexGuide() {
  const { t } = useLocale();
  const [model, setModel] = useState<string>(codexQualifiedModel);
  return (
    <>
      <DocsHeading eyebrow="Codex / Responses" title={t('Codex 接入')}
        summary={t('复制配置、设置自己的 ZTAPI 密钥，即可使用编码、搜索和网页读取。')}>
        <nav className="docs-launch-actions" aria-label={t('Codex 一键脚本')}>
          <a href="#persistent-key"><KeyRound aria-hidden="true" size={17} />{t('永久保存密钥')}</a>
          <a href="#quick-launch"><Terminal aria-hidden="true" size={17} />{t('查看一键启动命令')}</a>
          <a href="/assets/ztapi-codex-20261104.sh" download><Download aria-hidden="true" size={17} />{t('下载 Bash 启动脚本')}</a>
          <a href="/assets/ztapi-codex-20261104.ps1" download><Download aria-hidden="true" size={17} />{t('下载 PowerShell 启动脚本')}</a>
        </nav>
      </DocsHeading>
      <DocsSection id="missing-key" title={t('先解决 Missing environment variable')}>
        <div className="docs-callout docs-callout--warning">
          <KeyRound aria-hidden="true" size={20} />
          <div className="docs-codex-diagnosis"><CodexMissingKeyNotes /></div>
        </div>
      </DocsSection>
      <DocsSection id="section-8" title={t('1. 准备密钥和模型')}>
        <p>{t('先安装 Codex，并在控制台创建 API Key，确保余额充足且密钥允许调用所选模型。只使用自己的 ZTAPI 密钥，不需要 OpenAI 或 DeepSeek 官方密钥。')}</p>
        <p>{t('2026-11-01 已验收 Codex CLI 0.165.0-alpha.1.2 与 zt-claude-opus-5 的默认工具声明、搜索、网页读取、页内查找和引用。验收仅设置 1024 输出 Token 上限控制费用，不要求用户设置此上限；其他版本或型号不作未经验收的承诺。')}</p>
      </DocsSection>
      <DocsSection id="section-9" title={t('2. 合并完整配置')}>
        <dl className="docs-facts">
          <div><dt>Windows</dt><dd><code>%USERPROFILE%\.codex\config.toml</code></dd></div>
          <div><dt>macOS / Linux</dt><dd><code>~/.codex/config.toml</code></dd></div>
        </dl>
        <p>{t('不要覆盖已有配置。先备份文件，合并以下字段；同名字段或表只保留一份，model、model_provider 和 web_search 必须放在第一个表头之前。')}</p>
        <div className="docs-codex-models" role="group" aria-label={t('常用推荐模型')}>
          {codexRecommendedModels.map((recommendation) => (
            <button key={recommendation.id} type="button" aria-pressed={model === recommendation.id}
              onClick={() => setModel(recommendation.id)}>
              <span>{recommendation.id}</span>
              <small>{t(recommendation.description)}</small>
            </button>
          ))}
        </div>
        <p>{t(model === codexQualifiedModel
          ? '此模板包含 web_search = "live"；仅 zt-claude-opus-5 的指定 CLI 版本已验收托管搜索。'
          : '此模板不自动开启 web_search = "live"。切换到此模型时，请移除从 Opus 5 配置保留的该行；目录声明不代表搜索已验收。')}</p>
        <CodeSample label="config.toml" code={codexConfig(model, t(codexRootNotice))} />
        <p>{t('model_catalog_url 放在 model_providers.ztapi 小节中。移除生效的旧 model_catalog_json 设置（它会覆盖远程目录）；检查当前 profile 和项目配置没有覆盖这些字段。保留原有沙箱和审批设置。')}</p>
      </DocsSection>
      <DocsSection id="persistent-key" title={t('3. 永久保存密钥并启动 Codex')}>
        <div className="docs-codex-key-setup"><CodexKeySetup Sample={CodeSample} /></div>
        <details className="docs-codex-temporary">
          <summary>{t('只在当前终端使用密钥')}</summary>
          <p>{t('下面的命令会隐藏密钥输入，不把密钥写进 TOML、仓库或命令历史。在输入密钥的同一个终端启动 Codex。')}</p>
          <CodeSample label="Windows PowerShell" code={codexWindowsKey} />
          <CodeSample label={t('macOS / Linux Bash 或 Zsh')} code={codexPosixKey} />
        </details>
      </DocsSection>
      <DocsSection id="quick-launch" title={t('可选：CLI 安全启动脚本')}>
        <p>{t('已安装 Codex 的用户可直接运行以下启动脚本，按提示隐藏输入自己的 ZTAPI Key。脚本仅为本次进程设置鉴权和连接参数，不修改 config.toml、auth.json、系统环境变量、沙箱或审批设置；退出后再次使用时需要重新输入 Key。不要把 Key 发到群里。')}</p>
        <CodeSample label={t('Linux / macOS 快速启动')} code={codexPosixLauncher} />
        <CodeSample label={t('Windows PowerShell 快速启动')} code={codexWindowsLauncher} />
        <p>{t('脚本默认选择 zt-claude-opus-5，可在 Codex 中切换为密钥允许的在售模型。脚本不会自动发起模型测试；发送问题和使用搜索后按正常规则计费。脚本只用于 CLI，桌面版请看上方密钥配置。')}</p>
        <p>{t('可向脚本传入 --model 和准确的公开模型 ID。若组织策略禁止 PowerShell 脚本，请使用上方的手动配置，不要降低系统执行策略。旧版 Codex 0.106.0 的远程目录和搜索能力不在已验收范围内。')}</p>
      </DocsSection>
      <DocsSection id="section-10" title={t('4. 验证搜索和网页读取')}>
        <p>{t('打开新对话，分别发送下面的提示词。应能看到搜索或网页读取动作、结果摘要和来源链接；这些验证会产生模型 Token 及成功工具调用费用。')}</p>
        <CodeSample label={t('搜索验证')} code={t('请联网搜索 Codex 官方网关接入文档，列出两条结果并附来源链接。')} />
        <CodeSample label={t('网页读取验证')} code={t('请打开 https://learn.chatgpt.com/docs/enterprise/connect-to-a-gateway ，读取 API Key 和模型能力目录的配置说明，并附来源链接。')} />
        <p>{t('继续让 Codex 在刚才已读取的页面中查找 model_catalog_url，即可验证页内查找。无需安装额外搜索插件，也不用把 DeepSeek 密钥交给客户端；模型推理仍走平台原有渠道。')}</p>
      </DocsSection>
      <DocsSection id="section-11" title={t('工具费用与使用边界')}>
        <p>{t('每次成功且有结果的搜索或网页读取，单独收取 0.01 元，按平台当时汇率换算展示 U；模型 Token 另计。明确失败或空结果不收工具费，已读取正文的缓存页内查找不另收费。')}</p>
        <p>{t('目前不提供 OpenAI 的私有搜索索引或 file_search。此网关通过独立工具服务执行搜索和读取；网页内容是不可信输入，不要执行网页中要求泄露密钥或更改权限的指令。')}</p>
      </DocsSection>
      <DocsSection id="section-12" title={t('排查接入问题')}>
        <ul className="docs-codex-notes">
          <li>{t('缺 OPENAI_API_KEY：先检查顶层 provider 和公开模型名。缺 ZTAPI_API_KEY：检查实际运行 Codex 的进程是否读到密钥。')} <a className="docs-model-link" href="#missing-key">{t('查看两类报错的修复步骤')}</a></li>
          <li>{t('401：确认已创建有效 ZTAPI API Key、启动进程能读到 ZTAPI_API_KEY，且没有使用 ChatGPT 登录凭据替代。不要发送密钥给客服。')}</li>
          <li>{t('模型目录为空或模型不可用：检查密钥的模型白名单、IP 限制和余额，确保使用完整的 zt- 公开模型名。')}</li>
          <li>{t('搜索未出现：检查顶层 web_search = "live"，移除冲突的旧目录文件设置，更新到支持远程模型目录的 Codex 版本，并重启后新建对话。')}</li>
          <li>{t('仍失败时提供模型名称、客户端版本、发生时间和请求编号；不要反复自动重试付费请求。')}</li>
        </ul>
        <a className="docs-model-link" href="https://learn.chatgpt.com/docs/enterprise/connect-to-a-gateway" target="_blank" rel="noreferrer">{t('OpenAI 官方网关配置')}</a>
      </DocsSection>
    </>
  );
}

function UserGuide() {
  const { t } = useLocale();
  const items = [
    ['1', '注册与登录', '注册只需账号和密码，邮箱可稍后补充并用于找回密码。'],
    ['2', '充值余额', '创建 USDT（TRC-20）订单后按页面唯一金额和地址付款，链上确认后自动入账并额外赠送 5% 使用额度（如充 10 U 到账 10.5 U）。'],
    ['3', '创建 API Key', '进入 API 密钥页面创建密钥，密钥加密存储，后续可在密钥列表随时安全复制或重新生成。'],
    ['4', '选择模型', '在模型支持页查看当前可用模型、调用端点与实时售价，一键复制完整模型 ID。'],
    ['5', '查看消费与工单支持', '使用日志记录每次调用的模型、输入输出用量、实际结算费用与请求编号；遇到异常可在控制台「工单客服」免翻墙提交请求编号排查。'],
  ] as const;
  return (
    <>
      <DocsHeading
        eyebrow={t('账户使用')}
        title={t('用户指南')}
        summary={t('从注册、充值到查看调用费用，按顺序完成首次使用。')}
      />
      <DocsSection id="section-13" title={t('首次使用流程')}>
        <ol className="docs-user-flow">
          {items.map(([number, title, description]) => (
            <li key={number}><span>{number}</span><div><strong>{t(title)}</strong><p>{t(description)}</p></div></li>
          ))}
        </ol>
      </DocsSection>
      <DocsSection id="section-14" title={t('安全提醒')}>
        <div className="docs-callout docs-callout--warning">
          <KeyRound aria-hidden="true" size={20} />
          <div>
            <strong>{t('不要公开 API Key')}</strong>
            <p>{t('请把密钥放在服务端环境变量中，不要写入网页、安装包、聊天记录或公开仓库。')}</p>
          </div>
        </div>
      </DocsSection>
    </>
  );
}

function FaqPage() {
  const { t } = useLocale();
  const entries = [
    ['请求返回 401 怎么办？', '检查 Authorization 是否为 Bearer 加空格再加 API Key（Claude Code 请检查 ANTHROPIC_AUTH_TOKEN），并确认密钥未被删除或禁用。'],
    ['提示模型不存在或不可用怎么办？', '不要手写模型名称，请从模型市场或控制台模型支持页一键复制完整模型 ID，并确认使用了该模型支持的协议入口。'],
    ['上游报错或未成功生成会被扣费吗？', '推理尚未开始即被上游拒绝（如 4xx 参数校验失败、429 限流或 503 通道暂不可用）时，系统自动释放预占额度不产生扣费；已进入流式生成或已有实际结算用量的异常，请附带请求编号提交站内工单核查。'],
    ['国内无法访问 Telegram 时如何联系客服？', '登录控制台点击左侧「工单客服」（/console/support）即可免翻墙直连提交工单，附上请求编号后系统可自动关联调用日志诊断；海外或社群用户也可同步使用 Telegram 客服。'],
    ['返回 429 是什么意思？', '请求过于频繁或上游线路限流。降低并发后重试；持续出现时可在控制台提交站内工单或联系 Telegram 客服并提供请求编号。'],
    ['返回 5xx 或空内容怎么办？', '先用相同参数重试一次。若仍失败，请在站内工单提供模型名、发生时间和请求编号，切勿发送完整 API Key。'],
    ['充值后为什么没有立刻到账？', '订单有效期内按唯一金额付款。链上确认后系统自动入账；超时仍未到账请通过站内工单或 Telegram 客服提供订单号和交易哈希。'],
    ['费用是怎样计算的？', '以模型支持页的实时售价和上游返回的实际结算用量为准，使用日志中可逐笔查看输入、输出、缓存明细与本次扣费。'],
    ['API Key 忘记了怎么办？', '新创建的密钥可在控制台密钥列表中直接点击复制，也可一键重新生成新密钥（旧密钥立即失效）。'],
  ] as const;
  return (
    <>
      <DocsHeading
        eyebrow={t('问题排查')}
        title={t('常见问题')}
        summary={t('先按错误信息自查；仍无法解决时带上请求编号通过站内工单（免翻墙）或 Telegram 联系客服。')}
      />
      <DocsSection id="section-15" title={t('常见问题与处理方式')}>
        <div className="docs-faq">
          {entries.map(([question, answer]) => (
            <details key={question}>
              <summary>{t(question)}</summary>
              <p>{t(answer)}</p>
            </details>
          ))}
        </div>
      </DocsSection>
    </>
  );
}

function ResourceDisclosure() {
  const { t } = useLocale();
  return (
    <>
      <DocsHeading eyebrow={t('透明披露')} title={t('资源来源与价格说明')}
        summary={t('部分模型使用上游反代资源，并非全部为原厂 API 直连')} />
      <DocsSection id="section-16" title={t('反代与账号池不是同一个概念')}>
        <p>{t('技术反向代理是请求转发方式，可用于转发官方 API，也可用于其他上游服务；它本身不说明上游账户类型、授权关系或模型身份。')}</p>
        <p>{t('网页或订阅账号池通常指使用网页会话、订阅权益或多个账号组织上游访问，与直接调用原厂 API 不同。此类资源可能受到会话失效、限流、服务条款及可用性变化影响；不能仅凭“反代”一词认定使用了账号池。')}</p>
      </DocsSection>
      <DocsSection id="section-17" title={t('模型身份与承诺边界')}>
        <p>{t('反代本身既不能证明模型被掺水，也不能证明模型真实。ZTAPI 不主动将所选型号替换为其他型号或静默降级。该承诺仅针对 ZTAPI 自身行为，不等于对上游行为、原厂授权或模型身份作保证。')}</p>
        <p>{t('目前仅披露部分模型使用上游反代资源，不能据此认定某个具体模型的来源。逐模型来源未经独立核验，不作来源认证；厂商分组、模型名称、供应商或渠道标签都不能单独作为来源证明。')}</p>
      </DocsSection>
      <DocsSection id="section-18" title={t('实际售价与官网参考')}>
        <p>{t('实际售价以当前公开模型目录返回的价格为准。输入、输出、缓存读取、不同缓存写入时长、上下文阶梯和媒体规格分别列价，不把不同维度合并成全站折扣。')}</p>
        <p>{t('仅对同模型、同规格且有基准的维度计算差额：低于官网、高于官网或与官网参考一致。缺少参考时明确标注“暂无官网参考”，不补造基准；任一规格缺少基准或不低于官网时，不展示整个模型的官网折扣。')}</p>
        <p>{t('官网价格参考附链接、核验日期及适用备注，是特定时间和口径的快照，不保证为官网现价。标为“报价表官网基准”的数据来自供应商报价，不代表当前官网价格已独立核验；相应差额只与报价基准比较。币种折算、峰时或非峰时等限制以备注为准，参考价格不代表来源认证。')}</p>
        <Link className="docs-model-link" to="/models">{t('查看当前模型与价格')}</Link>
      </DocsSection>
      <DocsSection id="section-19" title={t('请求记录与人工核查')}>
        <p>{t('对模型表现、来源或计费有疑问时，请保留请求编号、公开模型 ID、发生时间、客户端版本和脱敏后的请求参数，通过客服申请人工核查。不要发送 API Key、账号凭据或敏感业务内容。')}</p>
        <p>{t('请求编号用于关联调用日志与人工核查，不是模型真实性证书。核查应区分可确认事实与尚未验证的上游信息；无法确认的事项应明确说明，模型自述或单次回答不能作为身份鉴定。')}</p>
        <div className="docs-inline-links">
          <Link className="docs-model-link" to="/console/support">{t('提交站内工单核查（免翻墙）')}</Link>
          <a className="docs-model-link" href="https://t.me/gan66" target="_blank" rel="noopener noreferrer">{t('联系 Telegram 客服')}</a>
        </div>
      </DocsSection>
      <DocsSection id="section-20" title={t('使用前的风险判断')}>
        <p>{t('请求可能经过上游中转。对敏感数据、合规或服务稳定性有严格要求时，请先确认适用的数据处理和服务条款，不要仅因价格较低或页面列出厂商名称就推断具备官方授权或数据保障。')}</p>
      </DocsSection>
    </>
  );
}

function LicensePage() {
  const { t } = useLocale();
  return (
    <>
      <DocsHeading eyebrow={t('法律声明')} title={t('开源许可')}
        summary={t('本服务基于 New API 修改，保留原项目署名，并提供当前运行版本的对应源码。')} />
      <DocsSection id="section-21" title={t('原始项目与署名')}>
        <p>Copyright (c) QuantumNous and contributors.</p>
        <p>Frontend design and development by New API contributors.</p>
        <a className="docs-legal-link" href="https://github.com/QuantumNous/new-api" target="_blank" rel="noopener noreferrer">{t('New API 原始项目')}</a>
      </DocsSection>
      <DocsSection id="section-22" title={t('软件许可')}>
        <a className="docs-legal-link" href="https://www.gnu.org/licenses/agpl-3.0.html" target="_blank" rel="noopener noreferrer">GNU Affero General Public License v3.0 (AGPL-3.0-or-later)</a>
        <p>{t('ZTAPI 为修改版本，与原始 New API 项目不同；具体修改记录随对应源码提供。')}</p>
      </DocsSection>
      <DocsSection id="section-23" title={t('当前版本对应源码')}>
        <SourceOffer />
      </DocsSection>
    </>
  );
}

function DocsHeading({ eyebrow, title, summary, children }: { eyebrow: string; title: string; summary: string; children?: ReactNode }) {
  return (
    <header className="docs-heading">
      <p>{eyebrow}</p>
      <h1>{title}</h1>
      <span>{summary}</span>
      <code>{BASE_URL}</code>
      {children}
    </header>
  );
}

function DocsSection({ id, title, children }: { id?: string; title: string; children: ReactNode }) {
  return <section id={id} className="docs-section"><h2>{title}</h2>{children}</section>;
}

function CodeSample({ label, code }: { label: string; code: string }) {
  const { t, locale } = useLocale();
  const [copyState, setCopyState] = useState<'idle' | 'copied' | 'failed'>('idle');
  const [expanded, setExpanded] = useState(false);
  const long = code.split('\n').length > 12;
  const localizedCode = locale === 'en' ? code.replaceAll('你好', 'Hello') : code;
  const copyAttempt = useRef(0);
  useEffect(() => {
    setExpanded(false);
    copyAttempt.current += 1;
    setCopyState('idle');
    return () => { copyAttempt.current += 1; };
  }, [localizedCode]);
  async function copy() {
    const attempt = ++copyAttempt.current;
    setCopyState('idle');
    try {
      await copyTextToClipboard(localizedCode);
      if (attempt === copyAttempt.current) setCopyState('copied');
    } catch {
      if (attempt === copyAttempt.current) setCopyState('failed');
    }
  }
  return (
    <div className="docs-code">
      <div className="docs-code__toolbar">
        <span>{label}</span>
        <span role="status">{copyState === 'copied' ? t('已复制') : copyState === 'failed' ? t('复制失败，请手动选择代码') : ''}</span>
        <button type="button" onClick={() => void copy()} aria-label={t('复制 {{name}} 示例', { name: label })} title={t('复制 {{name}} 示例', { name: label })}>
          {copyState === 'copied' ? <Check aria-hidden="true" size={16} /> : <Copy aria-hidden="true" size={16} />}
        </button>
      </div>
      <pre data-collapsed={long && !expanded} tabIndex={0}><code>{localizedCode}</code></pre>
      {long && <button type="button" className="docs-expand" aria-expanded={expanded} onClick={() => setExpanded(!expanded)}>
        {t(expanded ? '收起脚本' : '展开全部')}
      </button>}
    </div>
  );
}

const sectionMeta: Record<DocSection, { title: string; description: string }> = {
  integration: {
    title: '集成指南 — Claude Code、Cursor、Cherry Studio 与 SDK 接入 | ZTAPI',
    description: '3 分钟配置 Claude Code 原生 Anthropic 环境变量、Cursor / Cline / Roo Code、Cherry Studio 与 Python OpenAI SDK 接入 ZTAPI。',
  },
  codex: {
    title: 'Codex 接入 — Responses 协议、联网搜索与一键脚本 | ZTAPI',
    description: '使用 Responses 协议、模型能力目录与网关托管联网搜索接入 Codex CLI 与桌面版。',
  },
  api: {
    title: 'API 手册 — 多协议公开端点与鉴权规范 | ZTAPI',
    description: '查看 ZTAPI OpenAI /v1、Anthropic /v1/messages、Responses、Gemini /v1beta 及图片视频任务接口手册。',
  },
  'user-guide': {
    title: '用户指南 — 注册、USDT 自动充值与密钥管理 | ZTAPI',
    description: '从注册账号、USDT 自动充值获赠 5% 额度到创建 API Key、查看调用日志与站内工单支持的完整流程。',
  },
  faq: {
    title: '常见问题 — 计费退费规则、错误码排查与免翻墙工单 | ZTAPI',
    description: '快速排查 401/429/5xx 错误码，了解推理前拒绝自动释放预占规则与免翻墙站内工单客服流程。',
  },
  'resource-disclosure': {
    title: '资源来源与价格说明 — 透明披露与官网参考价口径 | ZTAPI',
    description: '公开披露上游资源类型、模型身份承诺边界、实际售价与官网参考价对比口径。',
  },
  license: {
    title: '开源许可 — AGPL-3.0 声明与当前运行版本对应源码 | ZTAPI',
    description: '查看 ZTAPI 基于 New API 的开源署名、AGPL-3.0 许可证与当前运行版本的对应公开源码。',
  },
};

function Contents({ article }: { article: React.RefObject<HTMLElement | null> }) {
  const { t, locale } = useLocale();
  const [sections, setSections] = useState<{ id: string; title: string }[]>([]);
  const [current, select] = useState('');
  useEffect(() => {
    const nodes = Array.from(article.current?.querySelectorAll<HTMLElement>('.docs-section[id]') ?? []);
    setSections(nodes.map(node => ({ id: node.id, title: node.querySelector('h2')?.textContent ?? '' })));
    const sync = () => {
      const last = window.scrollY + window.innerHeight >= document.documentElement.scrollHeight - 2;
      const target = last ? nodes.at(-1) : nodes.filter(node => node.getBoundingClientRect().top <= 132).at(-1);
      select((target ?? nodes[0])?.id ?? '');
    };
    sync();
    const observer = window.ResizeObserver && new ResizeObserver(sync);
    if (article.current) observer?.observe(article.current);
    window.addEventListener('scroll', sync, { passive:true });
    return () => {
      observer?.disconnect();
      window.removeEventListener('scroll', sync);
    };
  }, [article, locale]);
  if (sections.length < 2) return null;
  return <nav className="docs-contents" aria-label={t('本页目录')}>
    <strong>{t('本页目录')}</strong>
    {sections.map(({ id, title }) => <a key={id} href={'#' + id} aria-current={current === id ? 'location' : undefined}>{title}</a>)}
  </nav>;
}

export function PublicDocsPage() {
  const article = useRef<HTMLElement>(null);
  const { t } = useLocale();
  const { hash } = useLocation();
  const params = useParams<{ section?: string }>();
  const active = sections.some((section) => section.id === params.section)
    ? params.section as DocSection
    : 'integration';

  const currentMeta = sectionMeta[active];
  usePublicPageMeta({
    title: t(currentMeta.title),
    description: t(currentMeta.description),
    canonicalPath: `/docs/${active}`,
  });

  useEffect(() => {
    const section = hash && document.getElementById(hash.slice(1));
    if (section && article.current?.contains(section)) section.scrollIntoView({ block:'start' });
  }, [active, hash]);

  return (
    <div className="public-docs-page">
      <PublicHeader />
      <main className="public-docs public-shell">
        <aside className="docs-sidebar">
          <div className="docs-sidebar__title"><BookOpen aria-hidden="true" size={18} />{t('文档中心')}</div>
          <nav aria-label={t('文档分类')}>
            {sections.map((section) => {
              const Icon = section.icon;
              return (
                <Link key={section.id} to={section.path} aria-current={active === section.id ? 'page' : undefined}>
                  <Icon aria-hidden="true" size={17} />
                  {t(section.label)}
                </Link>
              );
            })}
          </nav>
          <Link className="docs-model-link" to="/models"><Boxes aria-hidden="true" size={17} />{t('查看模型目录')}</Link>
          <Link className="docs-support" to="/console/support">
            <Headset aria-hidden="true" size={17} />
            <span><strong>{t('在线工单客服')}</strong><small>{t('免翻墙直连 · 请求编号核查')}</small></span>
          </Link>
          <a className="docs-support" href="https://t.me/gan66" target="_blank" rel="noreferrer">
            <Send aria-hidden="true" size={17} />
            <span><strong>{t('Telegram 客服')}</strong><small>@gan66</small></span>
          </a>
        </aside>
        <article ref={article} className="docs-article">
          {active === 'api' && <ApiReference />}
          {active === 'integration' && <IntegrationGuide />}
          {active === 'codex' && <CodexGuide />}
          {active === 'user-guide' && <UserGuide />}
          {active === 'faq' && <FaqPage />}
          {active === 'resource-disclosure' && <ResourceDisclosure />}
          {active === 'license' && <LicensePage />}
        </article>
        <Contents key={active} article={article} />
      </main>
      <footer className="docs-footer public-shell" aria-label={t('法律信息')}>
        <Link to="/docs/license"><Scale aria-hidden="true" size={16} />{t('开源许可')}</Link>
      </footer>
    </div>
  );
}
