export const codexQualifiedModel = 'zt-claude-opus-5';

export const codexRootNotice = '从 config.toml 第 1 行开始：model_provider、model、web_search 放在任何 [...] 表头之前；模型名必须带 zt- 前缀。';

export const codexRecommendedModels = [
  { id: 'zt-gpt-6.2-sol', description: '日常高性价比主力' },
  { id: 'zt-gpt-6.1-sol', description: '特惠主力' },
  { id: 'zt-gpt-6.2-astra', description: '复杂架构与长任务' },
  { id: 'zt-gpt-6.3-astra', description: '新旗舰 · 五档推理' },
  { id: codexQualifiedModel, description: '托管搜索已验收' },
] as const;

export function codexConfig(model: string = codexQualifiedModel, rootNotice = codexRootNotice) {
  return [
    `# ${rootNotice}`,
    'model_provider = "ztapi"',
    `model = ${JSON.stringify(model)}`,
    ...(model === codexQualifiedModel ? ['web_search = "live"'] : []),
    '',
    '[model_providers.ztapi]',
    'name = "ZTAPI"',
    'base_url = "https://ztapi.vip/v1"',
    'wire_api = "responses"',
    'env_key = "ZTAPI_API_KEY"',
    'requires_openai_auth = false',
    'model_catalog_url = "https://ztapi.vip/codex/models"',
  ].join('\n');
}

export const codexWindowsKey = [
  '$key = Read-Host "ZTAPI API Key" -AsSecureString',
  '$env:ZTAPI_API_KEY = [System.Net.NetworkCredential]::new("", $key).Password',
  'Remove-Variable key',
  'if ([string]::IsNullOrWhiteSpace($env:ZTAPI_API_KEY)) {',
  '  Write-Error "No key entered; Codex was not started."',
  '} else {',
  '  codex',
  '}',
].join('\n');

export const codexPosixKey = [
  'printf "ZTAPI API Key: "',
  'read -r -s ZTAPI_API_KEY',
  'printf "\\n"',
  'if [ -n "$ZTAPI_API_KEY" ]; then',
  '  export ZTAPI_API_KEY',
  '  codex',
  'else',
  '  printf "No key entered; Codex was not started.\\n" >&2',
  'fi',
].join('\n');

export const codexPosixLauncher = [
  'setup_dir="$(mktemp -d)" &&',
  'curl --fail --show-error --location --proto "=https" --proto-redir "=https" --tlsv1.2 \\',
  '  https://ztapi.vip/assets/ztapi-codex-20261104.sh \\',
  '  -o "$setup_dir/ztapi-codex.sh" &&',
  'bash "$setup_dir/ztapi-codex.sh"',
].join('\n');

export const codexWindowsLauncher = [
  '& {',
  '  $setup = Join-Path ([IO.Path]::GetTempPath()) ("ztapi-codex-" + [guid]::NewGuid().ToString("N") + ".ps1")',
  '  Invoke-WebRequest -Uri "https://ztapi.vip/assets/ztapi-codex-20261104.ps1" -OutFile $setup -ErrorAction Stop',
  '  & $setup',
  '}',
].join('\n');

export const codexWindowsPersistentKey = [
  '& {',
  '  $key = Read-Host "ZTAPI API Key" -AsSecureString',
  '  try {',
  '    $value = [System.Net.NetworkCredential]::new("", $key).Password',
  '    if ([string]::IsNullOrWhiteSpace($value)) { throw "No key entered; nothing saved." }',
  '    [Environment]::SetEnvironmentVariable("ZTAPI_API_KEY", $value, "User")',
  '    $env:ZTAPI_API_KEY = $value',
  '  } finally {',
  '    $key.Dispose()',
  '    Remove-Variable key,value -ErrorAction SilentlyContinue',
  '  }',
  '}',
].join('\n');

export const codexPosixPersistentKey = [
  'case "$-" in',
  '  *x*|*v*) printf "Turn off tracing with set +x +v, then try again.\\n" >&2 ;;',
  '  *) (',
  '    umask 077',
  '    dir="$HOME/.config/ztapi"',
  '    env_file="$dir/codex.env"',
  '    mkdir -p "$dir" || exit 1',
  '    [ -O "$dir" ] && [ ! -L "$dir" ] && [ ! -L "$env_file" ] &&',
  '      { [ ! -e "$env_file" ] || [ -f "$env_file" ]; } || exit 1',
  '    chmod 700 "$dir" || exit 1',
  '    printf "ZTAPI API Key: " >&2',
  '    IFS= read -r -s ztapi_key </dev/tty || exit 1',
  '    printf "\\n" >&2',
  '    case "$ztapi_key" in',
  '      sk-|*[!a-zA-Z0-9_-]*) printf "Invalid ZTAPI API Key.\\n" >&2; exit 1 ;;',
  '      sk-*) ;;',
  '      *) printf "Expected a ZTAPI key starting with sk-.\\n" >&2; exit 1 ;;',
  '    esac',
  '    tmp="$(mktemp "$dir/.codex.env.XXXXXX")" || exit 1',
  '    trap \'rm -f "$tmp"\' EXIT',
  '    chmod 600 "$tmp" || exit 1',
  '    builtin printf "export ZTAPI_API_KEY=\'%s\'\\n" "$ztapi_key" > "$tmp" || exit 1',
  '    unset ztapi_key',
  '    mv -f "$tmp" "$env_file" || exit 1',
  '    hook=\'case "$-" in *x*|*v*) ;; *) [ ! -r "$HOME/.config/ztapi/codex.env" ] || . "$HOME/.config/ztapi/codex.env" ;; esac # ZTAPI Codex\'',
  '    add_loader() {',
  '      if ! grep -Fqx -- "$hook" "$1" 2>/dev/null; then',
  '        printf "\\n%s\\n" "$hook" >> "$1"',
  '      fi',
  '    }',
  '    add_loader "$HOME/.bashrc" || exit 1',
  '    add_loader "${ZDOTDIR:-$HOME}/.zshrc" || exit 1',
  '    # SSH login Bash reads the first existing login profile, not necessarily .bashrc.',
  '    login="$HOME/.profile"',
  '    for profile in "$HOME/.bash_profile" "$HOME/.bash_login"; do',
  '      if [ -e "$profile" ]; then login="$profile"; break; fi',
  '    done',
  '    add_loader "$login"',
  '  ) && . "$HOME/.config/ztapi/codex.env" ;;',
  'esac',
].join('\n');
