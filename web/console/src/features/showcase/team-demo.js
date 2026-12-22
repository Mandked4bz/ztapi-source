/* global document */
(() => {
  'use strict';
  const zh = document.documentElement.dataset.lang === 'zh';
  const t = (cn, en) => zh ? cn : en;
  const main = document.getElementById('demo');
  // Every transition checks the same final state; replays cannot release twice.
  function replay(amount, events) {
    const initial = 10000;
    let wallet = initial - amount, held = amount, charged = 0, state = 'held';
    for (const event of events) {
      if (state !== 'held') continue;
      if (event === 'settle') { charged = held; held = 0; state = 'settled'; }
      if (event === 'release') { wallet += held; held = 0; state = 'released'; }
      // A timeout or disconnect is not evidence that the upstream did no work.
    }
    return { wallet, held, charged, state, difference: initial - wallet - held - charged };
  }
  const patterns = [
    { events: ['release', 'timeout', 'release'], expect: 'released' },
    { events: ['timeout', 'release', 'release'], expect: 'released' },
    { events: ['settle', 'release', 'settle'], expect: 'settled' },
    { events: ['release', 'settle', 'release'], expect: 'released' },
    { events: ['timeout', 'disconnect', 'settle'], expect: 'settled' },
    { events: ['disconnect', 'timeout'], expect: 'held' },
    { events: ['settle', 'timeout', 'settle'], expect: 'settled' },
  ];
  const amounts = [1, 50, 1250, 10000];
  const cases = patterns.flatMap(pattern => amounts.map(amount => {
    const r = replay(amount, pattern.events);
    return { ...pattern, amount, ...r, pass: r.state === pattern.expect && r.difference === 0 && r.wallet >= 0 && r.held >= 0 && r.charged >= 0 && (r.state === 'held' ? r.held === amount : r.held === 0) && r.charged === (r.state === 'settled' ? amount : 0) };
  }));
  const eventName = e => ({ timeout: t('超时', 'Timeout'), release: t('释放', 'Release'), settle: t('结算', 'Settle'), disconnect: t('断流', 'Disconnect') })[e];
  const stateName = s => ({ held: t('待核', 'Held'), settled: t('已结算', 'Settled'), released: t('已释放', 'Released') })[s];
  main.innerHTML = `<header class="demo-head"><div><h1>TEAM RELAY</h1><p>${t('订单状态机 · 跨模型协作示例', 'Order state machine · cross-model workflow')}</p></div><span class="badge">${t('离线示例 · 无真实账务', 'OFFLINE SAMPLE · NO REAL BILLING')}</span></header>
    <div class="metrics"><div class="metric"><label>${t('本地回归', 'Local cases')}</label><strong id="team-passed">${cases.filter(c => c.pass).length} / ${cases.length}</strong><small>${t('7 种事件顺序 × 4 档金额', '7 event sequences × 4 amounts')}</small></div><div class="metric"><label>${t('账本差额', 'Balance difference')}</label><strong id="team-difference">${cases.reduce((s,c) => s + Math.abs(c.difference), 0)}</strong><small>${t('整数单位 · 样本状态机', 'Integer units · sample state machine')}</small></div></div>
    <div class="grid2"><section class="panel"><h2>${t('独立审查 · 超时与手动释放', 'Independent review · timeout and release')}</h2><p class="note">${t('选择事件先后顺序，检查重复释放、重复结算与未决余额。', 'Choose event order; check double refunds, duplicate settlement and held balance.')}</p><label for="team-order">${t('事件顺序', 'Event order')}</label><select id="team-order"><option value="0">${t('手动释放 → 超时 → 重复释放', 'Release → timeout → release')}</option><option value="1">${t('超时 → 手动释放 → 重复释放', 'Timeout → release → release')}</option><option value="2">${t('完成结算 → 迟到释放', 'Settle → late release')}</option><option value="5">${t('断流 → 超时，无回执', 'Disconnect → timeout, no receipt')}</option></select><button id="team-replay" class="primary">${t('重放事件', 'Replay events')}</button><div id="team-result" class="note" aria-live="polite"></div></section><section class="panel"><h2>${t('验收契约', 'Acceptance contract')}</h2><p>${t('一次冻结 · 终态不可重复变更', 'One reservation · immutable terminal state')}</p><p>${t('断连只保留待核，不自动退款', 'A disconnect preserves the hold, not an automatic refund')}</p><p>${t('可用额 + 冻结额 + 实扣 = 初始余额', 'Available + held + charged = initial balance')}</p></section></div>
    <section class="panel" style="margin-top:14px"><h2>${t('28 项回归明细', '28 regression cases')}</h2><table><thead><tr><th>${t('事件序列','Events')}</th><th>${t('冻结','Hold')}</th><th>${t('终态','State')}</th><th>${t('差额','Difference')}</th><th>${t('结果','Result')}</th></tr></thead><tbody>${cases.map(c => `<tr><td>${c.events.map(eventName).join(' → ')}</td><td>${c.amount}</td><td>${stateName(c.state)}</td><td>${c.difference}</td><td class="${c.pass ? 'good' : 'bad'}">${c.pass ? 'PASS' : 'FAIL'}</td></tr>`).join('')}</tbody></table></section><p class="note">${t('这些是实际运行的确定性浏览器状态机检查，不是生产数据库并发压测或历史模型执行记录。','These are executed, deterministic browser state-machine checks, not a production concurrency benchmark or historical model trace.')}</p>`;
  function show() {
    const p = patterns[Number(document.getElementById('team-order').value)];
    const r = replay(1250, p.events);
    document.getElementById('team-result').textContent = `${stateName(r.state)} · ${t('可用','Available')} ${r.wallet} · ${t('冻结','Held')} ${r.held} · ${t('实扣','Charged')} ${r.charged} · ${t('差额','Difference')} ${r.difference}`;
  }
  document.getElementById('team-replay').onclick = show;
  document.getElementById('team-order').onchange = show;
  show();
})();
