import demoCss from '../../../public/brand/showcase-20261221/demo.css?raw';
import demoJs from '../../../public/brand/showcase-20261221/demo.js?raw';
import teamJs from './team-demo.js?raw';
import scriptHashes from './sandbox-hashes.json';

const normalize = (source: string) => source.replace(/\r\n/g, '\n');
const legacyScript = normalize(demoJs)
  .replace('new URLSearchParams(location.search)', 'new URLSearchParams(document.documentElement.dataset.query || location.search)')
  .replace(/<figure style="margin:14px 0 0"><img src="rc73-studio\.png"[^>]*>.*?<\/figure>/, '');
const teamScript = normalize(teamJs);
export const sandboxScripts = { legacy: legacyScript, team: teamScript };
const cases = new Set(['neon', 'vector', 'ledger', 'gateway', 'audit', 'studio', 'team']);

export function sandboxDocument(id: string, locale: 'zh' | 'en') {
  if (!cases.has(id)) throw new Error('Unknown showcase case');
  const kind = id === 'team' ? 'team' : 'legacy';
  const script = sandboxScripts[kind];
  const query = `case=${id}&amp;lang=${locale}`;
  // srcdoc inherits the parent policy; the origin permits only these exact script hashes.
  const policy = `default-src 'none'; script-src 'sha256-${scriptHashes[kind]}'; style-src 'unsafe-inline'; img-src data: blob:; connect-src 'none'; form-action 'none'; base-uri 'none'; object-src 'none'`;
  return `<!doctype html><html lang="${locale}" data-lang="${locale}" data-query="${query}"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><meta http-equiv="Content-Security-Policy" content="${policy}"><title>ZTAPI Offline Showcase</title><style>${normalize(demoCss)}</style></head><body><main id="demo" class="demo"></main><script>${script}</script></body></html>`;
}
