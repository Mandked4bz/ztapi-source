import { readFileSync, existsSync } from 'node:fs';
import { resolve } from 'node:path';
import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { MemoryRouter, Route, Routes } from 'react-router-dom';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { LocaleProvider } from '../../i18n/locale';
import { PublicDocsPage } from './PublicDocsPage';

function renderDocs(section = 'integration', hash = '') {
  return render(<LocaleProvider><MemoryRouter initialEntries={[`/docs/${section}${hash}`]}>
    <Routes><Route path="/docs/:section" element={<PublicDocsPage />} /></Routes>
  </MemoryRouter></LocaleProvider>);
}

beforeEach(() => {
  vi.stubGlobal('fetch', vi.fn().mockResolvedValue(new Response(JSON.stringify({ success: false }), { status: 503 })));
});

afterEach(() => {
  cleanup();
  Reflect.deleteProperty(navigator, 'clipboard');
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

describe('public documentation', () => {
  it('replaces the stale frontend source link with a public internal license footer', () => {
    renderDocs();
    const footer = screen.getByRole('contentinfo', { name: '法律信息' });
    expect(within(footer).getByRole('link', { name: '开源许可' })).toHaveAttribute('href', '/docs/license');
    expect(screen.queryByRole('link', { name: '前端源码' })).not.toBeInTheDocument();
    expect([...document.querySelectorAll('a')].some((link) => link.href.includes('production-codex-entry-20261104-r1'))).toBe(false);
    expect(fetch).not.toHaveBeenCalled();
  });

  it('preserves the exact NOTICE attribution, GNU license and original upstream project on the public license page', async () => {
    renderDocs('license');
    expect(screen.getByRole('heading', { level: 1, name: '开源许可' })).toBeVisible();
    expect(screen.getByText('Frontend design and development by New API contributors.', { exact: true })).toBeVisible();
    expect(screen.getByText('Copyright (c) QuantumNous and contributors.', { exact: true })).toBeVisible();
    expect(screen.getByRole('link', { name: 'New API 原始项目' })).toHaveAttribute('href', 'https://github.com/QuantumNous/new-api');
    expect(screen.getByRole('link', { name: 'GNU Affero General Public License v3.0 (AGPL-3.0-or-later)' }))
      .toHaveAttribute('href', 'https://www.gnu.org/licenses/agpl-3.0.html');
    expect(screen.getByRole('article')).toHaveTextContent('ZTAPI 为修改版本');
    await screen.findByRole('alert');
    expect(screen.getByText('Frontend design and development by New API contributors.', { exact: true })).toBeVisible();
  });

  it('explains resource boundaries publicly without certifying individual models', () => {
    renderDocs('resource-disclosure');
    expect(screen.getByRole('heading', { level: 1, name: '资源来源与价格说明' })).toBeVisible();
    const article = screen.getByRole('article');
    expect(article).toHaveTextContent('技术反向代理');
    expect(article).toHaveTextContent('网页或订阅账号池');
    expect(article).toHaveTextContent('反代本身既不能证明模型被掺水，也不能证明模型真实');
    expect(article).toHaveTextContent('ZTAPI 不主动将所选型号替换为其他型号或静默降级');
    expect(article).toHaveTextContent('逐模型来源未经独立核验，不作来源认证');
    expect(article).toHaveTextContent('请求编号');
    expect(article).toHaveTextContent('人工核查');
    expect(article).toHaveTextContent('高于官网');
    expect(within(article).getByRole('link', { name: '查看当前模型与价格' })).toHaveAttribute('href', '/models');
    fireEvent.click(screen.getByRole('button', { name: '切换到英文' }));
    expect(screen.getByRole('heading', { level: 1, name: 'Resource sources and pricing' })).toBeVisible();
    expect(article).toHaveTextContent('does not actively replace');
  });

  it('puts one-click script downloads in the Codex heading before troubleshooting', () => {
    renderDocs('codex');
    const downloads = screen.getByRole('navigation', { name: 'Codex 一键脚本' });
    expect(downloads.closest('.docs-heading')).not.toBeNull();
    expect(within(downloads).getByRole('link', { name: '下载 Bash 启动脚本' })).toHaveAttribute('download');
    expect(within(downloads).getByRole('link', { name: '下载 PowerShell 启动脚本' })).toHaveAttribute('download');
    expect(within(downloads).getByRole('link', { name: '查看一键启动命令' })).toHaveAttribute('href', '#quick-launch');
    const launcher = screen.getByRole('heading', { name: '可选：CLI 安全启动脚本' }).closest('section');
    expect(launcher).toHaveAttribute('id', 'quick-launch');
    const warning = screen.getByRole('heading', { name: '先解决 Missing environment variable' });
    expect(downloads.compareDocumentPosition(warning) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
  });
  it('opens homepage quick-launch deep links at the actual launcher section', () => {
    const scroll = vi.fn();
    const prior = Object.getOwnPropertyDescriptor(HTMLElement.prototype, 'scrollIntoView');
    Object.defineProperty(HTMLElement.prototype, 'scrollIntoView', { configurable: true, value: scroll });
    try {
      renderDocs('codex', '#quick-launch');
      expect(scroll).toHaveBeenCalledWith({ block: 'start' });
      expect(scroll.mock.instances[0]).toBe(document.getElementById('quick-launch'));
    } finally {
      if (prior) Object.defineProperty(HTMLElement.prototype, 'scrollIntoView', prior);
      else Reflect.deleteProperty(HTMLElement.prototype, 'scrollIntoView');
    }
  });
  it('explains the exact missing-variable error before the manual configuration and offers safe launchers', () => {
    renderDocs('codex');
    const text = document.body.textContent ?? '';
    expect(text).toContain('Missing environment variable');
    expect(text).toContain('env_key 是环境变量名称，不是密钥本身');
    expect(text).toContain('auth.json');
    expect(text).toContain('同一个终端');
    expect(text.indexOf('Missing environment variable')).toBeLessThan(text.indexOf('2. 合并完整配置'));
    expect(screen.getByRole('link', { name: '下载 Bash 启动脚本' })).toHaveAttribute('href', '/assets/ztapi-codex-20261104.sh');
    expect(screen.getByRole('link', { name: '下载 PowerShell 启动脚本' })).toHaveAttribute('href', '/assets/ztapi-codex-20261104.ps1');
    expect(text).not.toContain('Set-ExecutionPolicy');
    const first = screen.getByText('A. 缺少 OPENAI_API_KEY').closest('li');
    const second = screen.getByText('B. 缺少 ZTAPI_API_KEY').closest('li');
    expect(first).toHaveTextContent('[projects...]');
    expect(first).toHaveTextContent('config.toml 第 1 行');
    expect(first).toHaveTextContent('zt-gpt-6.2-sol');
    expect(second).toHaveTextContent('同一个终端');
    expect(second).toHaveTextContent('auth.json 不能替代 ZTAPI_API_KEY');
  });
  it.each([
    ['api', 'API 手册'], ['integration', '集成指南'], ['codex', 'Codex 接入'], ['user-guide', '用户指南'], ['faq', '常见问题'], ['resource-disclosure', '资源来源与价格说明'], ['license', '开源许可'],
  ])('keeps section navigation and model links public on %s', async (section, title) => {
    renderDocs(section);
    expect(screen.getByRole('heading', { level: 1, name: title })).toBeVisible();
    const nav = screen.getByRole('navigation', { name: '文档分类' });
    expect(within(nav).getAllByRole('link')).toHaveLength(7);
    expect(within(nav).getByRole('link', { name: title })).toHaveAttribute('aria-current', 'page');
    expect(screen.getByRole('link', { name: '查看模型目录' })).toHaveAttribute('href', '/models');
    if (section === 'license') await screen.findByRole('alert');
  });

  it('copies the displayed example and confirms success', async () => {
    let copied = '';
    Object.defineProperty(navigator, 'clipboard', { configurable: true, value: {
      writeText: async (text: string) => { copied = text; },
    } });
    renderDocs();
    const pythonButton = screen.getByRole('button', { name: '复制 Python 示例' });
    const pythonCode = pythonButton.closest('.docs-code')?.querySelector('pre code');
    fireEvent.click(pythonButton);
    await waitFor(() => expect(pythonButton.closest('.docs-code')?.querySelector('[role="status"]')).toHaveTextContent('已复制'));
    expect(copied).toBe(pythonCode?.textContent);
    expect(copied).toContain('YOUR_MODEL_ID');
  });

  it('shows an actionable clipboard failure without claiming success', async () => {
    renderDocs();
    const pythonButton = screen.getByRole('button', { name: '复制 Python 示例' });
    fireEvent.click(pythonButton);
    await waitFor(() => expect(pythonButton.closest('.docs-code')?.querySelector('[role="status"]')).toHaveTextContent('复制失败，请手动选择代码'));
  });

  it('switches example prompt and document text to English', () => {
    renderDocs();
    fireEvent.click(screen.getByRole('button', { name: '切换到英文' }));
    expect(screen.getByRole('heading', { level: 1, name: 'Integration guide' })).toBeVisible();
    const pythonButton = screen.getByRole('button', { name: 'Copy Python example' });
    const pythonCode = pythonButton.closest('.docs-code')?.querySelector('pre code');
    expect(pythonCode).toHaveTextContent('Hello');
    expect(pythonCode).not.toHaveTextContent('你好');
    expect(pythonButton).toBeVisible();
  });

  it('orders Integration Guide first and provides Claude Code, Cursor, Cherry Studio, and domestic support guidance', () => {
    renderDocs();
    const nav = screen.getByRole('navigation', { name: '文档分类' });
    const links = within(nav).getAllByRole('link');
    expect(links[0]).toHaveTextContent('集成指南');
    expect(screen.getByText('Claude Code')).toBeVisible();
    expect(screen.getByText('Cursor / Cline / Roo Code')).toBeVisible();
    expect(screen.getByText('Cherry Studio / LobeChat / Dify')).toBeVisible();
    expect(screen.getByRole('button', { name: '复制 Claude Code (macOS / Linux) 示例' })).toBeVisible();
    expect(screen.getByRole('link', { name: /在线工单客服/ })).toHaveAttribute('href', '/console/support');
  });

  it('publishes the public documentation index with the same endpoint and section manifest', () => {
    const file = resolve(process.cwd(), 'public/llms.txt');
    expect(existsSync(file)).toBe(true);
    const index = readFileSync(file, 'utf8');
    for (const path of ['api', 'integration', 'codex', 'user-guide', 'faq']) {
      expect(index).toContain(`https://ztapi.vip/docs/${path}`);
    }
    expect(index).toContain('/v1/responses');
    expect(index).toContain('/v1/messages');
    expect(index).toContain('/v1/audio/transcriptions');
    expect(index).toContain('/v1/images/edits');
    expect(index).toContain('/v1/videos/{task_id}/content');
    expect(index).toContain('/v1beta/models/{model}:generateContent');
    expect(index).toContain('/v1/video/generations/{task_id}');
    expect(index).toContain('Never silently substitute a different model');
    expect(index).toContain('model_catalog_url="https://ztapi.vip/codex/models"');

    const robotsFile = resolve(process.cwd(), 'public/robots.txt');
    expect(existsSync(robotsFile)).toBe(true);
    const robots = readFileSync(robotsFile, 'utf8');
    expect(robots).toContain('Allow: /models');
    expect(robots).toContain('Disallow: /console/');
    expect(robots).toContain('Sitemap: https://ztapi.vip/sitemap.xml');

    const sitemapFile = resolve(process.cwd(), 'public/sitemap.xml');
    expect(existsSync(sitemapFile)).toBe(true);
    const sitemap = readFileSync(sitemapFile, 'utf8');
    for (const loc of ['https://ztapi.vip/', 'https://ztapi.vip/models', 'https://ztapi.vip/docs/integration', 'https://ztapi.vip/docs/codex']) {
      expect(sitemap).toContain(`<loc>${loc}</loc>`);
    }
  });

  it('publishes complete Codex configuration with root live search and provider-scoped authenticated catalog', async () => {
    const writeText = vi.fn().mockResolvedValue(undefined);
    Object.defineProperty(navigator, 'clipboard', { configurable: true, value: { writeText } });
    renderDocs('codex');
    fireEvent.click(screen.getByRole('button', { name: '复制 config.toml 示例' }));
    await waitFor(() => expect(writeText).toHaveBeenCalledTimes(1));
    const config = writeText.mock.calls[0][0] as string;
    expect(config.split('\n')[0]).toMatch(/^# .*第 1 行.*\[\.\.\.\].*zt-/);
    expect(config).toContain('model = "zt-claude-opus-5"');
    expect(config).toContain('model_provider = "ztapi"');
    expect(config.indexOf('web_search = "live"')).toBeLessThan(config.indexOf('[model_providers.ztapi]'));
    expect(config).toContain('wire_api = "responses"');
    expect(config).toContain('env_key = "ZTAPI_API_KEY"');
    expect(config).toContain('requires_openai_auth = false');
    expect(config).toContain('model_catalog_url = "https://ztapi.vip/codex/models"');
    expect(config.indexOf('model_catalog_url')).toBeGreaterThan(config.indexOf('[model_providers.ztapi]'));
    expect(config).not.toMatch(/approval_policy|danger-full-access|experimental_bearer_token|model_catalog_json|web_search = "disabled"/);
    expect([...document.querySelectorAll('pre code')].some(e => e.textContent === config)).toBe(true);
    expect(screen.getByText(/0\.01 元/)).toBeVisible();
    expect(screen.getByText(/0\.165\.0-alpha\.1\.2/)).toBeVisible();
  });

  it('switches recommended models and copies the active template without unverified live search', async () => {
    const writeText = vi.fn().mockResolvedValue(undefined);
    Object.defineProperty(navigator, 'clipboard', { configurable: true, value: { writeText } });
    renderDocs('codex');
    const group = within(screen.getByRole('group', { name: '常用推荐模型' }));
    const values = ['zt-gpt-6.2-sol', 'zt-gpt-6.1-sol', 'zt-gpt-6.2-astra', 'zt-gpt-6.3-astra', 'zt-claude-opus-5'];
    for (const [index, id] of values.entries()) {
      const option = group.getByRole('button', { name: new RegExp(id.replaceAll('.', '\\.')) });
      fireEvent.click(option);
      expect(option).toHaveAttribute('aria-pressed', 'true');
      fireEvent.click(screen.getByRole('button', { name: '复制 config.toml 示例' }));
      await waitFor(() => expect(writeText).toHaveBeenCalledTimes(index + 1));
      const copied = writeText.mock.calls[index][0] as string;
      expect(copied).toContain(`model = "${id}"`);
      expect(copied).toContain('model_catalog_url = "https://ztapi.vip/codex/models"');
      expect(copied.includes('\nweb_search = "live"')).toBe(id === 'zt-claude-opus-5');
    }
  });

  it('shows permission-bound persistent snippets with hidden input and no terminal key output', () => {
    renderDocs('codex');
    const copy = screen.getByRole('button', { name: '复制 Linux / macOS / SSH 永久配置 示例' });
    const shell = copy.closest('.docs-code')?.querySelector('pre code')?.textContent ?? '';
    expect(shell).toContain('read -r -s ztapi_key </dev/tty');
    expect(shell).toContain('chmod 700 "$dir"');
    expect(shell).toContain('chmod 600 "$tmp"');
    expect(shell).toContain('> "$tmp"');
    expect(shell).toContain('grep -Fqx');
    expect(shell).toContain('$HOME/.bashrc');
    expect(shell).toContain('/.zshrc');
    expect(shell).toContain('$HOME/.bash_profile');
    expect(shell).not.toMatch(/\becho\b|sk-[A-Za-z0-9]{4,}|Set-ExecutionPolicy/);
    const windows = screen.getByRole('button', { name: '复制 Windows 用户环境变量 示例' });
    const ps = windows.closest('.docs-code')?.querySelector('code')?.textContent;
    expect(ps).toContain('Read-Host "ZTAPI API Key" -AsSecureString');
    expect(ps).toContain('SetEnvironmentVariable("ZTAPI_API_KEY", $value, "User")');
    expect(ps).toContain('$env:ZTAPI_API_KEY = $value');
    expect(ps).not.toContain('Set-ExecutionPolicy');
  });

  it('provides secret-safe Windows and POSIX setup, desktop environment guidance and explicit search/read prompts', () => {
    renderDocs('codex');
    const text = document.body.textContent ?? '';
    expect(text).toContain('%USERPROFILE%\\.codex\\config.toml');
    expect(text).toContain('~/.codex/config.toml');
    expect(text).toContain('Read-Host');
    expect(text).toContain('-AsSecureString');
    expect(text).toContain('export ZTAPI_API_KEY');
    expect(text).toContain('桌面版');
    expect(screen.getByRole('button', { name: '复制 搜索验证 示例' })).toBeVisible();
    expect(screen.getByRole('button', { name: '复制 网页读取验证 示例' })).toBeVisible();
    expect(screen.getByText(/不要覆盖已有配置/)).toBeVisible();
    expect(screen.getByRole('link', { name: 'OpenAI 官方网关配置' })).toHaveAttribute('href', expect.stringContaining('learn.chatgpt.com/docs/enterprise/connect-to-a-gateway'));
  });

  it('links the public integration guide to complete Codex setup', () => {
    renderDocs();
    expect(screen.getByRole('link', { name: '查看 Codex 完整接入说明' })).toHaveAttribute('href', '/docs/codex');
  });

  it('translates the Codex guide without translating configuration fields', () => {
    renderDocs('codex');
    fireEvent.click(screen.getByRole('button', { name: '切换到英文' }));
    expect(screen.getByRole('heading', { level: 1, name: 'Codex setup' })).toBeVisible();
    expect(screen.getByRole('heading', { name: 'Tool fees and limitations' })).toBeVisible();
    expect(screen.getByRole('button', { name: 'Copy config.toml example' })).toBeVisible();
    expect(screen.getByRole('button', { name: 'Copy config.toml example' }).closest('.docs-code')?.querySelector('pre code')).toHaveTextContent('model_catalog_url');
    expect(screen.getByRole('button', { name: 'Copy Search check example' })).toBeVisible();
    expect(screen.getByRole('button', { name: 'Copy Windows user environment variable example' })).toBeVisible();
    expect(screen.getByRole('button', { name: 'Copy Linux / macOS / SSH persistent setup example' })).toBeVisible();
    expect(screen.getByText('A. Missing OPENAI_API_KEY')).toBeVisible();
    expect(screen.getByText('B. Missing ZTAPI_API_KEY')).toBeVisible();
    expect(screen.getByRole('article').textContent).not.toMatch(/[\u3400-\u9fff]/u);
  });

  it('does not keep a stale copy confirmation after changing the displayed prompt language', async () => {
    let done!: () => void;
    Object.defineProperty(navigator, 'clipboard', { configurable: true, value: {
      writeText: () => new Promise<void>(resolve => { done = resolve; }),
    } });
    renderDocs('codex');
    fireEvent.click(screen.getByRole('button', { name: '复制 搜索验证 示例' }));
    fireEvent.click(screen.getByRole('button', { name: '切换到英文' }));
    await act(async () => { done(); await Promise.resolve(); });
    await waitFor(() => expect(screen.getAllByRole('status').every(e => e.textContent === '')).toBe(true));
  });
});
