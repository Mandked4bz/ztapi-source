import { Check, Copy } from 'lucide-react';
import { useState, type ComponentType } from 'react';
import { useLocale } from '../../i18n/locale';
import { copyTextToClipboard } from '../../utils/clipboard';
import { codexPosixPersistentKey, codexWindowsPersistentKey } from './codex-setup';

type SampleProps = { label: string; code: string };

export function CodexKeySetup({ Sample = ConsoleSample }: { Sample?: ComponentType<SampleProps> }) {
  const { t } = useLocale();
  return (
    <>
      <p>{t('先完成 TOML 配置。在你实际运行 Codex 的机器和账号下执行一次下面的命令：输入不会回显。保存后，在当前终端或重新登录 SSH 后直接输入 codex。')}</p>
      <p>{t('Linux、macOS 和 SSH：在 Bash 或 Zsh 中执行。密钥保存在 0700 目录内的 0600 文件 ~/.config/ztapi/codex.env；启动文件只添加一条加载命令。非交互命令、容器和 sudo 不保证继承。')}</p>
      <Sample label={t('Linux / macOS / SSH 永久配置')} code={codexPosixPersistentKey} />
      <p>{t('Windows：在 PowerShell 中执行，同时设置当前进程和当前用户。新终端从已刷新环境的进程启动；桌面版未读到变量时，注销并重新登录 Windows 后再启动。无需降低执行策略。')}</p>
      <Sample label={t('Windows 用户环境变量')} code={codexWindowsPersistentKey} />
      <p>{t('macOS 和 Linux 的桌面图标不一定继承 Shell 变量。请用已设置变量的终端启动 Codex，或另行配置桌面会话环境。不要在共享机器上持久保存密钥；本地文件和用户环境变量不是加密保险箱。')}</p>
    </>
  );
}

export function CodexMissingKeyNotes() {
  const { t } = useLocale();
  return (
    <ol>
      <li>
        <strong>{t('A. 缺少 OPENAI_API_KEY')}</strong>
        <p>{t('如果左下角仍显示 GPT-6.2-Sol 等不带 zt- 的官方模型，通常是 ZTAPI provider 没有生效。检查 model_provider = "ztapi" 是否贴在 [projects...] 等表头下面，或被活动配置覆盖。把顶层配置移到 config.toml 第 1 行，从 model_provider、model、适用时的 web_search 开始；模型名改为 zt-gpt-6.2-sol。不要为此填 OpenAI Key。')}</p>
      </li>
      <li>
        <strong>{t('B. 缺少 ZTAPI_API_KEY')}</strong>
        <p>{t('Codex 已在查找 ZTAPI 的密钥，但当前终端或 SSH 进程没有收到变量。env_key 是环境变量名称，不是密钥本身。将其恢复为 "ZTAPI_API_KEY"，不要填 sk- 密钥；auth.json 不能替代 ZTAPI_API_KEY。在实际启动 Codex 的同一个终端完成隐藏输入，或按下方步骤持久保存，然后重启 Codex。')}</p>
      </li>
    </ol>
  );
}

function ConsoleSample({ label, code }: SampleProps) {
  const { t } = useLocale();
  const [status, setStatus] = useState('');
  return (
    <div className="guide-code-panel">
      <div className="guide-code-toolbar">
        <span>{label}</span>
        <button type="button" aria-label={t('复制 {{name}} 示例', { name: label })} onClick={async () => {
          setStatus('');
          try {
            await copyTextToClipboard(code);
            setStatus('已复制');
          } catch {
            setStatus('复制失败，请手动复制');
          }
        }}>
          {status === '已复制' ? <Check aria-hidden size={15} /> : <Copy aria-hidden size={15} />}{t('复制配置')}
        </button>
      </div>
      <pre><code>{code}</code></pre>
      <span className="guide-copy-status" role="status">{status && t(status)}</span>
    </div>
  );
}
