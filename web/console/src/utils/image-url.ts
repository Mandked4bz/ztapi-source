const base64 = /^[A-Za-z0-9+/]+={0,2}$/;
const inlineImage = /^data:image\/(?:png|jpeg|webp|gif);base64,([A-Za-z0-9+/]+={0,2})$/i;

export function isImageBase64(value: unknown): value is string {
  return typeof value === 'string' && base64.test(value);
}

export function inlineImageURL(value: unknown) {
  if (!isImageBase64(value)) return '';
  const mime = value.startsWith('/9j/') ? 'jpeg' : value.startsWith('UklGR') ? 'webp' : 'png';
  return `data:image/${mime};base64,${value}`;
}

export function imageDownloadName(url: string, name: string) {
  const type = /^data:image\/(png|jpeg|webp|gif);base64,/i.exec(url)?.[1]?.toLowerCase();
  return type ? `${name}.${type === 'jpeg' ? 'jpg' : type}` : true;
}

function hasUnsafeURLCharacter(url: string) {
  for (let i = 0; i < url.length; i++) {
    const code = url.charCodeAt(i);
    if (code <= 32 || code === 127 || code === 92) return true;
  }
  return false;
}

export function safeImageURL(value: unknown): string | undefined {
  if (typeof value !== 'string') return undefined;
  const url = value.trim();
  if (!url || hasUnsafeURLCharacter(url) || url.startsWith('//') || /^[?#]/.test(url)) return undefined;
  if (inlineImage.test(url)) return url;
  try {
    const base = window.location.href;
    const parsed = new URL(url, base);
    if (parsed.username || parsed.password) return undefined;
    if (/^https:\/\//i.test(url) && parsed.protocol === 'https:') return url;
    if (parsed.protocol === 'blob:' && parsed.origin === window.location.origin) return url;
    if (!/^[a-z][a-z0-9+.-]*:/i.test(url) && parsed.origin === window.location.origin) return url;
  } catch {
    return undefined;
  }
  return undefined;
}
