import manifest from '../docs/docs-manifest.json';

export function claudeCodePosixExampleFor(model = 'zt-claude-sonnet-5') {
  return `read -r -s -p "ZTAPI API Key: " ZTAPI_KEY && echo
export ANTHROPIC_BASE_URL="${manifest.origin}"
export ANTHROPIC_AUTH_TOKEN="\${ZTAPI_KEY}"
unset ZTAPI_KEY
claude --model ${model}`;
}

export const claudeCodePosixExample = claudeCodePosixExampleFor();
