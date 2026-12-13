const base64 = /^[A-Za-z0-9+/]+={0,2}$/;
const inlineImage = /^data:image\/(?:png|jpeg|webp|gif);base64,([A-Za-z0-9+/]+={0,2})$/i;

export function isImageBase64(value: unknown): value is string {
  return typeof value === 'string' && base64.test(value);
}

export function safeImageURL(value: unknown): string | undefined {
  if (typeof value !== 'string') return undefined;
  const url = value.trim();
  if (!url || /[\u0000-\u0020\u007f\\]/.test(url) || url.startsWith('//') || /^[?#]/.test(url)) return undefined;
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
