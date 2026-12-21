import { useEffect } from 'react';

const SITE_ORIGIN = 'https://ztapi.vip';

export type PublicPageMeta = {
  title: string;
  description: string;
  canonicalPath: string;
  image?: string;
  imageAlt?: string;
};

function upsertMeta(attribute: 'name' | 'property', key: string, content: string) {
  let element = document.head.querySelector<HTMLMetaElement>(`meta[${attribute}="${key}"]`);
  if (!element) {
    element = document.createElement('meta');
    element.setAttribute(attribute, key);
    document.head.appendChild(element);
  }
  element.setAttribute('content', content);
}

function upsertCanonical(href: string) {
  let element = document.head.querySelector<HTMLLinkElement>('link[rel="canonical"]');
  if (!element) {
    element = document.createElement('link');
    element.setAttribute('rel', 'canonical');
    document.head.appendChild(element);
  }
  element.setAttribute('href', href);
}

const defaultImage = `${SITE_ORIGIN}/brand/ztapi-og-cover-v2-20261220.png`;
const defaultImageAlt = 'ZTAPI 多协议直连 AI 网关：Claude Code、Cursor、Codex，免费桌面工作台，支付宝扫码直充 1 U = ¥7，USDT / 支付宝充值同享赠送 5%。';

export function usePublicPageMeta({ title, description, canonicalPath, image = defaultImage, imageAlt = defaultImageAlt }: PublicPageMeta) {
  useEffect(() => {
    const normalizedPath = canonicalPath.startsWith('/') ? canonicalPath : `/${canonicalPath}`;
    const canonicalUrl = `${SITE_ORIGIN}${normalizedPath}`;
    document.title = title;
    upsertMeta('name', 'description', description);
    upsertMeta('property', 'og:title', title);
    upsertMeta('property', 'og:description', description);
    upsertMeta('property', 'og:url', canonicalUrl);
    upsertMeta('name', 'twitter:title', title);
    upsertMeta('name', 'twitter:description', description);
    upsertMeta('property', 'og:image', image);
    upsertMeta('property', 'og:image:alt', imageAlt);
    upsertMeta('property', 'og:image:type', 'image/png');
    upsertMeta('property', 'og:image:width', '1200');
    upsertMeta('property', 'og:image:height', '630');
    upsertMeta('name', 'twitter:card', 'summary_large_image');
    upsertMeta('name', 'twitter:image', image);
    upsertMeta('name', 'twitter:image:alt', imageAlt);
    upsertCanonical(canonicalUrl);
  }, [title, description, canonicalPath, image, imageAlt]);
}
