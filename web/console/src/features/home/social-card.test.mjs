import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import { describe, expect, it } from 'vitest';

describe('crawler-visible social card', () => {
  const html = readFileSync(resolve('index.html'), 'utf8');
  const doc = new globalThis.DOMParser().parseFromString(html, 'text/html');
  const meta = (key) => {
    const nodes = doc.querySelectorAll(`meta[name="${key}"], meta[property="${key}"]`);
    expect(nodes).toHaveLength(1);
    return nodes[0].getAttribute('content');
  };

  it('provides the complete large-card metadata without executing React', () => {
    const image = 'https://ztapi.vip/brand/ztapi-og-cover-v2-20261220.png';
    expect(meta('twitter:card')).toBe('summary_large_image');
    expect(meta('og:image')).toBe(image);
    expect(meta('twitter:image')).toBe(image);
    expect(meta('og:image:type')).toBe('image/png');
    expect(meta('og:image:width')).toBe('1200');
    expect(meta('og:image:height')).toBe('630');
    expect(meta('og:image:alt')).toContain('ZTAPI');
    expect(meta('og:image:alt')).toContain('USDT / 支付宝充值同享赠送 5%');
    expect(meta('twitter:image:alt')).toBe(meta('og:image:alt'));
    expect(meta('og:title')).toBe(meta('twitter:title'));
    expect(meta('og:title')).toBe(doc.title);
    const description = meta('description');
    expect(meta('og:description')).toBe(description);
    expect(meta('twitter:description')).toBe(description);
    for (const term of ['Claude Code', 'Cursor', 'Codex', 'Responses', '/v1beta', '免费 ZTAPI 桌面工作台', '支付宝扫码直充（1 U = ¥7）', '全场充值即赠 5% 额度', 'USDT']) {
      expect(description).toContain(term);
    }
  });

  it('ships a PNG with the advertised dimensions and a bounded download size', () => {
    const png = readFileSync(resolve('public/brand/ztapi-og-cover-v2-20261220.png'));
    expect(png.subarray(0, 8).toString('hex')).toBe('89504e470d0a1a0a');
    expect(png.readUInt32BE(16)).toBe(1200);
    expect(png.readUInt32BE(20)).toBe(630);
    expect(png.length).toBeGreaterThanOrEqual(60000);
    expect(png.length).toBeLessThanOrEqual(400000);
  });
});
