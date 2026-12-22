/* global document:readonly, window:readonly */
import assert from 'node:assert/strict';
import console from 'node:console';
import { mkdir, writeFile } from 'node:fs/promises';
import path from 'node:path';
import process from 'node:process';
import { fileURLToPath, URL } from 'node:url';
import { chromium, expect } from '@playwright/test';
import { preview } from 'vite';

const root = fileURLToPath(new URL('../../../', import.meta.url));
const evidence = path.resolve(process.argv[2] ?? path.join(root, '../../output/playwright/wallet-pending'));
await mkdir(evidence, { recursive: true });
const report = { status: 'running', blockedRequests: [], viewports: [] };
let browser;
let server;
const item = (id) => ({ id, request_id: id === 1 ? `request-${'x'.repeat(120)}` : `request-${id}`,
  model: id === 1 ? `zt-${'m'.repeat(197)}` : 'zt-offline-model', status: id === 1 ? 'reserved' : 'pending',
  reserved_quota: 250_000, created_at: '2026-09-07T00:00:00Z', updated_at: '2026-09-07T00:00:00Z' });

try {
  server = await preview({ root, configFile: false, preview: { host: '127.0.0.1', port: 0, strictPort: true } });
  const origin = `http://127.0.0.1:${server.httpServer.address().port}`;
  browser = await chromium.launch({ channel: 'chrome', headless: true });
  for (const viewport of [{ width: 1440, height: 1000 }, { width: 390, height: 844 }, { width: 320, height: 568 }]) {
    const context = await browser.newContext({ viewport, serviceWorkers: 'block' });
    const qrOnly = viewport.width < 500;
    let items = [item(1), item(2)];
    let invalid = false;
    let cnyEnabled = false;
    let cnyOrder = null;
    let cnyPaidReads = 0;
    let releaseConfig;
    const configGate = new Promise((resolve) => { releaseConfig = resolve; });
    await context.route('**/*', async (route) => {
      const url = new URL(route.request().url());
      const respond = (data) => route.fulfill({ json: { success: true, data } });
      if (url.origin !== origin) {
        report.blockedRequests.push(url.origin);
        return route.abort();
      }
      switch (url.pathname) {
        case '/api/auth/refresh': return respond({ access_token: 'offline-wallet-browser', expires_in: 900,
          user: { id: 7, username: 'offline-review', role: 1, group: 'default' } });
        case '/api/user/self': return respond({ quota: 1_000_000 });
        case '/api/status': return respond({ quota_per_unit: 100_000 });
        case '/api/spending/alerts': return respond({ items: [], unread_count: 0 });
        case '/api/user/topup/info': await configGate; return respond({ enable_usdt_trc20_topup: true,
          usdt_trc20_network: 'tron-mainnet', usdt_trc20_asset: 'USDT', usdt_trc20_min_topup: 10, usdt_trc20_order_ttl_seconds: 600 });
        case '/api/user/topup/self': return respond({ page: 1, page_size: 5, total: 0, items: [] });
        case '/api/user/topup/cny/info': return respond(cnyEnabled ? { enabled: true, min_cny: '10.00', max_cny: '2000.00', cny_per_u: '7', methods: ['alipay'], bonus_divisor: 20 } : { enabled: false });
        case '/api/user/topup/cny/orders': {
          if (route.request().method() === 'POST') {
            const body = route.request().postDataJSON();
            assert.equal(body.amount_cny, '12.37');
            assert.equal(body.method, 'alipay');
            assert.match(body.idempotency_key, /^[a-f0-9-]{36}$/);
            cnyOrder = { order_no: 'CNY-fixture-browser', amount_cny: '12.37', credit_u: '1.85549', principal_u: '1.76714', bonus_u: '0.08835', method: 'alipay',
              status: 'pending', checkout_url: qrOnly ? '' : 'https://checkout.example.test/synthetic',
              checkout_qr: qrOnly ? 'https://checkout.example.test/qr' : '', created_at: Date.now() / 1000 };
            return respond(cnyOrder);
          }
          if (cnyOrder?.status === 'paid') cnyPaidReads += 1;
          return respond(cnyOrder ? [cnyOrder] : []);
        }
        case '/api/user/self/pending-settlements': {
          assert.equal(route.request().method(), 'GET');
          if (invalid) return respond({ items: [] });
          const after = Number(url.searchParams.get('after_id'));
          assert.equal(url.searchParams.get('limit'), '21');
          const selected = items.filter((entry) => entry.id > after).slice(0, 21);
          return respond({ items: selected, next_after_id: selected.at(-1)?.id ?? after });
        }
        default:
          if (url.pathname.startsWith('/api/') || url.pathname.startsWith('/v1/')) {
            report.blockedRequests.push(url.pathname);
            return route.abort();
          }
          return route.continue();
      }
    });
    const page = await context.newPage();
    const errors = [];
    page.on('pageerror', (error) => errors.push(error.message));
    await page.goto(`${origin}/console/wallet`);
    const holds = page.getByRole('region', { name: '待核账预留' });
    const skeleton = page.getByText('正在加载充值配置...');
    try {
      await expect(skeleton).toBeVisible();
      await expect(holds.getByRole('button', { name: /点击展开明细/ })).toBeVisible();
      const [loadingBox, holdBox] = await Promise.all([skeleton.boundingBox(), holds.boundingBox()]);
      assert.ok(loadingBox && holdBox && loadingBox.height >= (viewport.width <= 760 ? 540 : 360));
      assert.ok(holdBox.y >= loadingBox.y + loadingBox.height, 'holds must follow the loading panel');
      await expect(holds.getByRole('table')).toHaveCount(0);
    } finally {
      releaseConfig();
    }
    const expand = async () => {
      const toggle = holds.getByRole('button', { name: /点击展开明细/ });
      await expect(toggle).toHaveAttribute('aria-expanded', 'false');
      await expect(holds.getByRole('table')).toHaveCount(0);
      await toggle.click();
    };
    await expand();
    await expect(holds.getByText('预留中', { exact: true })).toBeVisible();
    await expect(holds.getByText('待核账', { exact: true })).toBeVisible();
    await expect(holds.getByText('2.50 U', { exact: true })).toHaveCount(2);
    await expect(page.getByRole('region', { name: '账户余额' }).getByText('10.00 U')).toBeVisible();
    const assertPendingBelow = async (panel) => {
      await expect(panel).toBeVisible();
      const panelBox = await panel.boundingBox();
      const holdBox = await holds.boundingBox();
      assert.ok(panelBox && holdBox && holdBox.y >= panelBox.y + panelBox.height - 1, 'pending reservations must follow the recharge panel');
    };
    await assertPendingBelow(page.locator('.wallet-method-panel'));
    const layout = await page.evaluate(() => {
      const issues = [];
      if (document.documentElement.scrollWidth > window.innerWidth + 1) issues.push('page overflow');
      for (const cell of document.querySelectorAll('.wallet-history td')) {
        if (cell.scrollWidth > cell.clientWidth + 1) issues.push(`cell overflow: ${cell.tagName} ${cell.textContent.slice(0, 40)} ${cell.scrollWidth}/${cell.clientWidth}`);
      }
      const overlaps = (elements) => {
        const rects = elements.map((element) => element.getBoundingClientRect());
        for (let i = 0; i < rects.length; i++) for (let j = i + 1; j < rects.length; j++) {
          if (Math.min(rects[i].right, rects[j].right) - Math.max(rects[i].left, rects[j].left) > 1 &&
            Math.min(rects[i].bottom, rects[j].bottom) - Math.max(rects[i].top, rects[j].top) > 1) issues.push('overlap');
        }
      };
      overlaps([...document.querySelectorAll('.wallet-page > section, .wallet-page > header')]);
      for (const row of document.querySelectorAll('.wallet-history tbody tr')) overlaps([...row.querySelectorAll('td')]);
      return issues;
    });
    const screenshot = path.join(evidence, `wallet-${viewport.width}.png`);
    await page.screenshot({ path: screenshot, fullPage: true });
    assert.deepEqual(layout, []);
    items = Array.from({ length: 21 }, (_, index) => item(index + 1));
    await holds.getByRole('button', { name: '刷新预留记录' }).click();
    await expect(holds.getByText('request-20', { exact: true })).toBeVisible();
    await holds.getByRole('button', { name: '下一页预留记录' }).click();
    await expect(holds.getByText('request-21', { exact: true })).toBeVisible();
    await expect(holds.getByRole('button', { name: '下一页预留记录' })).toBeDisabled();
    invalid = true;
    await holds.getByRole('button', { name: '刷新预留记录' }).click();
    await expect(holds.getByText('预留记录加载失败，请刷新重试。')).toBeVisible();
    await expect(page).toHaveURL(`${origin}/console/wallet`);
    await expect(page.getByRole('region', { name: '账户余额' }).getByText('10.00 U')).toBeVisible();
    invalid = false;
    items = [];
    await holds.getByRole('button', { name: '刷新预留记录' }).click();
    await expect(holds).toHaveCount(0);
    const methods = page.getByRole('group', { name: '充值方式' });
    const alipay = methods.getByRole('radio', { name: '支付宝' });
    const wechat = methods.getByRole('radio', { name: '微信支付' });
    await expect(methods.getByRole('radio')).toHaveCount(1);
    await expect(methods.getByRole('radio', { name: '人民币' })).toHaveCount(0);
    await expect(page.getByRole('region', { name: '支付宝', exact: true })).toHaveCount(0);
    await expect(alipay).toHaveCount(0);
    await expect(wechat).toHaveCount(0);
    cnyEnabled = true;
    items = [item(2)];
    await page.reload();
    await expect(page.getByRole('radio', { name: 'USDT' })).toBeChecked();
    await expect(methods.getByRole('radio')).toHaveCount(2);
    await expect(wechat).toHaveCount(0);
    await page.getByLabel('充值数量').fill('25');
    await alipay.check();
    await assertPendingBelow(page.getByRole('region', { name: '支付宝', exact: true }));
    await expect(holds.getByRole('button', { name: /点击展开明细/ })).toHaveAttribute('aria-expanded', 'false');
    const cny = page.getByRole('region', { name: '支付宝', exact: true });
    await cny.getByRole('button', { name: '¥70 (10 U)' }).click();
    await expect(cny.getByText('支付宝充值额外赠送 5%')).toBeVisible();
    await expect(cny.getByText('支付 ¥70.00，实际到账 10.50 U（含赠送 0.50 U）')).toBeVisible();
    await cny.getByText('支付 ¥70.00，实际到账 10.50 U（含赠送 0.50 U）').scrollIntoViewIfNeeded();
    await page.screenshot({ path: path.join(evidence, `cny-bonus-${viewport.width}.png`) });
    await cny.getByLabel('充值金额').fill('12.37');
    await expect(cny.getByText('支付 ¥12.37，实际到账 1.85549 U（含赠送 0.08835 U）')).toBeVisible();
    await expect(cny.getByText('退款请联系平台客服')).toHaveCount(0);
    await expect(cny.locator('a[href*="t.me/gan66"]')).toHaveCount(0);
    await expect(page.getByLabel('充值数量')).toBeHidden();
    await expect(cny.getByLabel('充值金额')).toHaveValue('12.37');
    await cny.getByRole('button', { name: '创建充值订单' }).click();
    await expect(cny.getByText('¥12.37', { exact: true })).toBeVisible();
    await expect(cny.getByText('1.85549 U', { exact: true })).toBeVisible();
    await expect(cny.getByText('其中赠送 0.08835 U')).toBeVisible();
    const checkout = cny.getByRole('link', { name: '打开收银台页面' });
    const qr = cny.getByRole('img', { name: '付款二维码' });
    if (qrOnly) {
      await expect(qr).toBeVisible();
      await expect(qr.locator('path').first()).toBeVisible();
      await expect(checkout).toHaveAttribute('href', 'https://checkout.example.test/qr');
    } else {
      await expect(checkout).toHaveAttribute('href', 'https://checkout.example.test/synthetic');
      await checkout.click({ trial: true });
    }
    assert.equal(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth + 1), true);
    assert.equal(await methods.locator('label > span').evaluateAll((labels) => labels.every((label) => label.scrollWidth <= label.clientWidth + 1)), true);
    const cnyScreenshot = path.join(evidence, `wallet-cny-${viewport.width}.png`);
    await page.screenshot({ path: cnyScreenshot, fullPage: true });
    await page.getByRole('radio', { name: 'USDT' }).check();
    await expect(cny).toHaveCount(0);
    await expect(page.getByLabel('充值数量')).toHaveValue('25');
    cnyOrder = { ...cnyOrder, status: 'paid', checkout_url: '', checkout_qr: '' };
    await expect.poll(() => cnyPaidReads).toBeGreaterThan(0);
    await alipay.check();
    await expect(cny.getByText('充值已到账')).toBeVisible();
    await expect(cny.getByRole('link', { name: '打开收银台页面' })).toHaveCount(0);
    await expect(qr).toHaveCount(0);
    assert.deepEqual(errors, []);
    report.viewports.push({ ...viewport, screenshot, cnyScreenshot, status: 'passed' });
    await context.close();
  }
  assert.deepEqual(report.blockedRequests, []);
  report.status = 'passed';
} catch (error) {
  report.status = 'failed';
  report.error = error.message;
  process.exitCode = 1;
} finally {
  await browser?.close();
  if (server) await new Promise((resolve) => server.httpServer.close(resolve));
  await writeFile(path.join(evidence, 'result.json'), JSON.stringify(report, null, 2));
  console.log(JSON.stringify(report, null, 2));
}
