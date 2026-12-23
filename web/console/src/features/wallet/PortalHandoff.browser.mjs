/* global localStorage:readonly, sessionStorage:readonly */
import assert from 'node:assert/strict';
import { mkdir, writeFile } from 'node:fs/promises';
import path from 'node:path';
import process from 'node:process';
import { fileURLToPath, URL } from 'node:url';
import { chromium, expect } from '@playwright/test';
import { preview } from 'vite';

const root = fileURLToPath(new URL('../../../', import.meta.url));
const evidence = path.resolve(process.argv[2]);
await mkdir(evidence, { recursive: true });
const server = await preview({ root, configFile: false, preview: { host: '127.0.0.1', port: 0, strictPort: true } });
const origin = `http://127.0.0.1:${server.httpServer.address().port}`;
const browser = await chromium.launch({ channel: 'chrome', headless: true });
const result = { status: 'running', viewports: [] };
try {
  for (const viewport of [{ width: 1440, height: 1000 }, { width: 390, height: 844 }]) {
    const context = await browser.newContext({ viewport, serviceWorkers: 'block' });
    let owner = 101;
    let exchangeCount = 0;
    let refreshCount = 0;
    const code = 'A'.repeat(43);
    const session = () => ({ access_token: 'fixture-access-'+owner, expires_in: 900,
      ...(owner === 202 ? { ephemeral: true, page: 'billing' } : {}),
      user: { id: owner, username: 'fixture-user-'+owner, role: 1, group: 'default' } });
    await context.route('**/*', async (route) => {
      const req = route.request();
      const url = new URL(req.url());
      if (url.origin !== origin) return route.abort();
      const respond = (data) => route.fulfill({ json: { success: true, data } });
      if (url.pathname.startsWith('/api/user/')) assert.equal(req.headers()['new-api-user'], String(owner));
      switch (url.pathname) {
        case '/api/auth/portal-handoff/exchange':
          exchangeCount++;
          assert.equal(req.postDataJSON().code, code);
          assert.equal(new URL(req.frame().url()).hash, '#topup-history-heading');
          if (exchangeCount > 1) return route.fulfill({ status: 401, json: { success: false, message: 'invalid portal handoff' } });
          owner = 202;
          return respond(session());
        case '/api/auth/refresh':
          refreshCount++;
          if (owner === 202) {
            assert.equal(req.headers()['new-api-user'], '202');
            assert.equal(req.headers()['x-ztapi-portal-session'], '1');
          }
          return respond(session());
        case '/api/auth/logout': return route.fulfill({ json: { success: true } });
        case '/api/user/self': return respond({ quota: 1_000_000 });
        case '/api/status': return respond({ quota_per_unit: 500_000 });
        case '/api/spending/alerts': return respond({ items: [], unread_count: 0 });
        case '/api/user/topup/info': return respond({ enable_usdt_trc20_topup: true,
          usdt_trc20_network: 'tron-mainnet', usdt_trc20_asset: 'USDT', usdt_trc20_min_topup: 10, usdt_trc20_order_ttl_seconds: 600 });
        case '/api/user/topup/cny/info': return respond({ enabled: false });
        case '/api/user/topup/cny/orders': return respond([]);
        case '/api/user/topup/self': return respond({ page: 1, page_size: 5, total: 0, items: [] });
        case '/api/user/self/pending-settlements': return respond({ items: [], next_after_id: 0 });
        default: return url.pathname.startsWith('/api/') || url.pathname.startsWith('/v1/') ? route.abort() : route.continue();
      }
    });
    const page = await context.newPage();
    await page.goto(origin+'/console/wallet');
    await expect(page.getByRole('heading', { name: '余额充值' })).toBeVisible();
    assert.equal(refreshCount, 1);
    // Also exercise a fragment-only navigation in an already authenticated tab.
    await page.goto(origin+'/console/wallet#handoff='+code+'&section=topup-history-heading');
    await expect(page.getByText(/已从桌面客户端免密进入钱包/)).toBeVisible();
    assert.equal(exchangeCount, 1);
    assert.equal(refreshCount, 1);
    assert.equal(new URL(page.url()).hash, '#topup-history-heading');
    const storage = await page.evaluate(() => ({
      persistent: Object.values(localStorage), temporary: JSON.parse(sessionStorage.getItem('ztapi.portal.session')),
    }));
    assert.equal(storage.temporary.user.id, 202);
    assert.ok(!JSON.stringify(storage.persistent).includes('fixture-access'));
    await page.screenshot({ path: path.join(evidence, `wallet-${viewport.width}.png`) });
    await page.reload();
    await expect(page.getByText(/已从桌面客户端免密进入钱包/)).toBeVisible();
    assert.equal(refreshCount, 2);
    assert.equal(exchangeCount, 1);
    await page.getByRole('button', { name: '退出网页' }).click();
    await expect(page.getByRole('heading', { name: '登录 ZTAPI' })).toBeVisible();
    assert.equal(await page.evaluate(() => sessionStorage.getItem('ztapi.portal.session')), null);
    await page.goto(origin+'/console/wallet#handoff='+code+'&section=topup-history-heading');
    await expect(page.getByText('免密跳转链接已过期，请直接登录')).toBeVisible();
    assert.ok(!page.url().includes('handoff='));
    assert.equal(refreshCount, 2);
    result.viewports.push({ viewport, exchangeCount, refreshCount, passed: true });
    await context.close();
  }
  result.status = 'passed';
} finally {
  await browser.close();
  await new Promise((resolve) => server.httpServer.close(resolve));
  await writeFile(path.join(evidence, 'result.json'), JSON.stringify(result, null, 2));
}
