type Copy = { zh: string; en: string };
const c = (zh: string, en: string): Copy => ({ zh, en });

export type ShowcaseCase = {
  id: string;
  name: string;
  category: Copy;
  title: Copy;
  summary: Copy;
  prompt: Copy;
  questions: Copy[];
  steps: Copy[];
  outcome: Copy;
  reference: Copy;
  model: string;
  interactive: boolean;
};

export const showcaseCases: ShowcaseCase[] = [
  {
    id: 'neon', name: 'NEON PULSE', category: c('趣味游戏', 'Games'),
    title: c('霓虹弹幕街机 · 实时合成电音', 'Neon arcade · live synth audio'),
    summary: c('让一架飞船、连击倍率和粒子爆炸在浏览器里真正动起来。', 'A playable space shooter with combos, particle bursts and synth sound.'),
    prompt: c('想做个带电音节奏震屏的霓虹打飞机网页小游戏。', 'I want a neon space shooter with electronic beats and screen shake.'),
    questions: [c('希望键盘、鼠标还是手机触屏也能玩？', 'Keyboard, mouse, or mobile touch as well?'), c('失败后从头来还是保留连击纪录？', 'Restart on failure or keep a high score?'), c('音效是否全部本地实时合成、默认静音？', 'Should sound be synthesized locally and start muted?')],
    steps: [c('建立独立 Canvas 游戏循环与碰撞检测。', 'Build a Canvas game loop and collisions.'), c('添加连击、粒子、屏幕反馈和 WebAudio 合成。', 'Add combo scoring, particles, feedback and WebAudio synthesis.'), c('浏览器核对键盘、触屏、暂停与重新开局。', 'Check keyboard, touch, pause and restart in a browser.')],
    outcome: c('实际可玩：移动飞船、射击、积累连击，开启音效后实时合成。', 'Play: move, shoot, build combos, and enable live synthesized audio.'),
    reference: c('参考案例约 14 步 / 0.35 U，非本次付费实测；实际用量随任务变化。', 'Brief reference: ~14 steps / 0.35 U, not a paid measurement of this demo.'),
    model: 'zt-gpt-6.3-astra', interactive: true,
  },
  {
    id: 'vector', name: 'VECTOR', category: c('量化与搞钱', 'Quant research'),
    title: c('盘口深度墙与无未来函数回测', 'Market depth & causal backtesting'),
    summary: c('以离线 BTC/ETH 样本复现专业 K 线、盘口和 8×8 参数矩阵。', 'Explore simulated BTC/ETH candles, depth and an 8×8 parameter grid.'),
    prompt: c('想做个本地看 BTC/ETH 盘口并测 EMA+ATR 策略回测的暗黑终端。', 'Build a local BTC/ETH terminal and backtest an EMA+ATR strategy.'),
    questions: [c('使用哪段历史数据？实时盘口和历史回放是否分开？', 'Which history period? Separate live data from replay?'), c('双边手续费、滑点和成交时点怎么算？', 'How are fees, slippage and execution timing defined?'), c('是否必须用严格前序信号、次根 K 线成交？', 'Use prior signals and next-bar execution only?')],
    steps: [c('建立数据适配与样本校验，独立测源延迟。', 'Build adapters and validate samples; measure sources independently.'), c('实现因果信号、EMA/ATR、滑点和双边费用，设计 5 项无未来函数回归。', 'Implement causal signals, EMA/ATR, slippage and both-side fees; design five no-lookahead checks.'), c('输出 8×8 参数寻优热图与双分辨率排版验证。', 'Render an 8×8 optimization grid and check two resolutions.')],
    outcome: c('离线计算和图表可复现；使用模拟行情，不下单，也不构成投资建议。', 'Reproducible offline charts and calculations, simulated data only; no trading or investment advice.'),
    reference: c('参考方案：5 项无未来函数检查、1680/1366 防溢出；历史耗费未独立核验。', 'Reference plan: 5 no-lookahead checks and 1680/1366 layout checks; historical cost not independently verified.'),
    model: 'zt-gpt-6.3-astra', interactive: true,
  },
  {
    id: 'ledger', name: 'LOCAL LEDGER', category: c('办公与表格', 'Office & spreadsheets'),
    title: c('订单清洗与离线经营驾驶舱', 'Order cleanup & offline dashboard'),
    summary: c('不用把账单上传 SaaS，在本机做月度对比、退款异常定位和导出。', 'Process local orders, compare months, find refund anomalies and export.'),
    prompt: c('我有好几个月的订单表，帮我找退款差额，做个在本机能点的经营看板。', 'I have months of order sheets. Find refund gaps and make an interactive local dashboard.'),
    questions: [c('订单号、退款号与最终实收口径分别是哪一列？', 'Which columns contain order IDs, refunds and net receipts?'), c('重复行或退款超过实收如何标记？', 'How do we handle duplicates and excessive refunds?'), c('输出 HTML 还是同时需要 CSV 导出？', 'Standalone HTML, and CSV export too?')],
    steps: [c('本地读取 CSV/Excel，先识别字段与重复订单。', 'Read CSV/Excel locally and identify fields and duplicate orders.'), c('按订单号匹配退款，归集月度金额并列出差额。', 'Match refunds by order ID, aggregate monthly totals and flag discrepancies.'), c('生成离线 HTML，校验筛选、图表与导出。', 'Build offline HTML; verify filters, charts and export.')],
    outcome: c('可筛选月份、查看退款异常并导出样本明细；本沙盒仅用合成数据。真正账单只在获授权范围处理。', 'Filter months, inspect refunds and export synthetic data; real ledgers require your authorization.'),
    reference: c('参考案例约 16 步 / 0.42 U，非本次付费实测；真实用量以账单为准。', 'Brief reference: ~16 steps / 0.42 U, not a paid measurement of this demo.'),
    model: 'zt-gpt-6.2-sol', interactive: true,
  },
  {
    id: 'gateway', name: 'ATOMIC', category: c('全栈高并发', 'Full-stack concurrency'),
    title: c('主代理与双子代理 · 幂等账本调优', 'Three-agent collaboration · idempotent billing'),
    summary: c('把 6,000 笔压力测试、事务竞争与账本配平拆成独立审计任务。', 'Separate a 6,000-request stress fixture, transaction contention and ledger checks.'),
    prompt: c('做个不重复扣费的 SQLite WAL 网关，200 并发也不能把账对错。', 'Build a SQLite WAL gateway that never double-charges under 200-way concurrency.'),
    questions: [c('请求幂等键如何定义？失败重试必须复用吗？', 'What is the idempotency key, and must retries reuse it?'), c('钱包与流水要保持什么事务恒等式？', 'Which wallet-to-ledger invariant must hold?'), c('主代理与两个独立审计任务怎么分工？', 'How should the lead and two independent agents divide work?')],
    steps: [c('主代理实现事务，子代理 A 写独立审计器，B 写竞争测试。', 'Lead implements transactions; agent A audits, B tests contention.'), c('发现锁竞争后将写入收敛为 1 写 + 3 只读队列。', 'Converge writes to one writer plus three readers after contention analysis.'), c('重放 6,000 请求；核对唯一键、退款与余额恒等式。', 'Replay 6,000 requests and verify IDs, refunds and balances.')],
    outcome: c('浏览器沙盒实际重放 6,000 个确定性事件；用于说明幂等，不冒充 SQLite 并发性能测试。', 'Replay 6,000 deterministic events in the browser; not a SQLite concurrency benchmark.'),
    reference: c('委托方参考案例：200 并发、36 次锁重试、6,470 次/s、零差额；历史性能本次未复测。', 'Brief-reported historical reference: 200 concurrency, 36 lock retries, 6,470 ops/s, zero imbalance; not re-benchmarked here.'),
    model: 'zt-claude-opus-5.5', interactive: true,
  },
  {
    id: 'audit', name: 'INSPECT', category: c('网页自动化', 'Web automation'),
    title: c('多视口首屏瀑布流与 QA 审计', 'Multi-viewport network & QA audit'),
    summary: c('从桌面到手机，一份可翻看的离线页面巡检报告。', 'A browsable, offline inspection report from desktop to mobile.'),
    prompt: c('帮我看看网站在大屏、笔记本和手机上有没有排版问题，找出加载最慢的资源。', 'Check my website on desktop, laptop and mobile, and find the slowest resources.'),
    questions: [c('需要巡检哪些自有或授权页面？', 'Which pages are yours or authorized to inspect?'), c('三种视口和性能基准是什么？', 'What viewports and performance thresholds matter?'), c('是否离线保存报告并脱敏 URL？', 'Save the report offline with sanitized URLs?')],
    steps: [c('通过本机浏览器采集多视口截图和 HAR。', 'Capture multiple viewports and HAR in a local browser.'), c('区分渲染、网络与体积瓶颈；汇总 Lighthouse 指标。', 'Separate render, network and size bottlenecks; aggregate Lighthouse metrics.'), c('检查溢出和死链，生成可筛选的离线报告。', 'Check overflow and broken links, then generate a filterable offline report.')],
    outcome: c('可切换 2K、窄屏和手机样本视图，检查样本资源耗时；不对外站发起请求。', 'Switch between 2K, laptop and mobile samples; inspect fixture timings without scanning external sites.'),
    reference: c('用本地浏览器受控巡检；真实网络耗时需在授权目标上重新测量。', 'Controlled local-browser workflow; actual timings require a fresh authorized measurement.'),
    model: 'zt-gpt-6.2-sol', interactive: true,
  },
  {
    id: 'studio', name: 'FRAME LAB', category: c('AI 画室', 'AI studio'),
    title: c('参考图、多比例海报与灯箱审片', 'Reference art, poster formats & lightbox'),
    summary: c('从品牌需求出发，试验构图、尺寸和色调，保留逐版对比。', 'Experiment with composition, size and color while comparing revisions.'),
    prompt: c('我想做一套运动品牌的深色海报，参考现有色系，横图和竖图都要能用。', 'Make a dark sports-brand poster using my existing colors, in landscape and portrait.'),
    questions: [c('品牌文字、主色和参考图哪些必须保留？', 'Which brand text, colors and references must stay?'), c('输出在哪些平台使用，需哪些比例？', 'Which destinations and aspect ratios are needed?'), c('是先低成本试构图还是先做高清终稿？', 'Explore rough compositions first or make a final high-resolution version?')],
    steps: [c('在画室导入有授权的参考图，确认主体与文字。', 'Import authorized references into the studio and confirm subject and copy.'), c('选择画质和比例，逐版比较海报，再确定终稿。', 'Choose quality and format, compare poster revisions, and choose the final.'), c('检查灯箱中细节与安全留白；导出所需比例。', 'Review detail and safe margins in the lightbox; export required ratios.')],
    outcome: c('离线版式样例可切换比例和配色；预览为本地浏览器渲染，不代表新上游生图。', 'Switch local poster formats and palettes; browser-rendered layout samples, not new model generations.'),
    reference: c('支持的画质、比例和价格以实时模型目录为准，本次体验不调用付费模型。', 'Available ratios, quality and pricing follow the current model catalog; no paid calls in this demo.'),
    model: 'zt-gpt-image-2.5-flare', interactive: true,
  },
  {
    id: 'team', name: 'TEAM RELAY', category: c('多模型组队', 'Multi-model teamwork'),
    title: c('单项目三模型异构组队', 'Three-model teamwork in one local project'),
    summary: c('大脑定架构、主力写全栈、异构审漏洞。用 28 项离线状态机检查验证冻结与退款边界。', 'Architect, implementer and independent reviewer. Verify reservation and refund boundaries with 28 offline state-machine checks.'),
    prompt: c('给现有本地后台加一套带额度冻结和退款保护的订单结算模块，先别改代码，帮我把坑想清楚。', 'Add order settlement with reservation and refund protection to my local project. Think through the risks before changing code.'),
    questions: [c('并发请求如何避免双花，余额与流水如何原子更新？', 'How do concurrent requests avoid double spending and update the ledger atomically?'), c('半途断连是否能证明未交付、未扣费？', 'Does a disconnected stream prove no delivery or cost?'), c('退款、迟到结算与超时重试怎样保证幂等？', 'How are refunds, late settlement and retries made idempotent?')],
    steps: [c('只读规划：zt-claude-opus-5.5 梳理状态机、接口契约与验收边界。', 'Read-only planning: zt-claude-opus-5.5 defines the state machine and acceptance contract.'), c('动手 / 全权：zt-gpt-6.3-astra · 高 按方案实现事务及 28 项回归。', 'Build / full access: zt-gpt-6.3-astra · high implements the transaction and 28 regressions.'), c('异构审核：换 zt-glm-5.3 只读挑刺，发现超时重试与手动释放同时到达的竞态，补齐回归后对账。', 'Independent review: switch to zt-glm-5.3 read-only, identify the timeout/manual-release race, add regression checks and reconcile.')],
    outcome: c('实际运行 28 项确定性浏览器状态机检查，可重放超时、退款、迟到结算及无回执断流，观察余额恒等式。不是历史生产并发压测。', 'Run 28 deterministic browser state-machine checks; replay timeouts, refunds, late settlement and missing receipts. Not a historical production concurrency test.'),
    reference: c('参考三角色分工与离线场景，不是实际付费模型轨迹。一个工作台可接入目录中的 39 款模型，无需为这三种模型分别订阅月费会员。', 'Illustrative roles and offline scenario, not a paid model trace. One Workbench connects to 39 catalog models without separate subscriptions for these three models.'),
    model: 'zt-claude-opus-5.5 / zt-gpt-6.3-astra / zt-glm-5.3', interactive: true,
  },
  {
    id: 'subtrack', name: 'SUBTRACK', category: c('双模审美接力', 'Aesthetic + code relay'),
    title: c('Opus 5.6 先画高颜值界面 · GPT-6.3 接手写活自动续费管家', 'Opus 5.6 crafts the visual UI · GPT-6.3 wires up the subscription tracker'),
    summary: c('第一棒让 Claude Opus 5.6 亲手画出曜石黑+琥珀金静态 HTML/CSS 界面并留好 DOM 接口；第二棒同会话原地切 GPT-6.3 Astra 接通续费开关省钱重算、环形图与本地持久化。', 'Stage 1: Claude Opus 5.6 designs the obsidian-amber HTML/CSS interface and documents DOM hooks. Stage 2: switch in-place to GPT-6.3 Astra to wire live renewal toggles, savings math and persistence.'),
    prompt: c('平时各种视频会员、网盘、iCloud、宽带自动续费太多了，老忘关被偷偷扣钱。帮我做个【自动续费与订阅账单管家小程序】：第一棒你审美最好，先把整个网页的高颜值静态画面（index.html 和 styles.css）画出来让我在右边预览看效果，后台添加删除那些 JS 功能留给下一个人写。', 'Too many streaming, cloud, iCloud and broadband subscriptions renew silently. Build a Subscription & Auto-Renewal Tracker: first craft the static visual HTML/CSS screen so I can preview the design on the right, and leave the interactive JS logic for the next model.'),
    questions: [
      c('为什么不让单个模型包办？审美模型专心画 HTML/CSS 皮囊告别廉价 AI 模板感，编码模型接手写 JS 状态机快准省（第二棒缓存命中 90%）。', 'Why split across two models? Aesthetic-first HTML/CSS avoids generic AI look, while the coding model implements JS state logic cleanly with 90% cache hit.'),
      c('两个模型怎么无缝交接？同一本地文件夹、同一会话原地切模，Opus 画完主动写出 .switch.is-on 与 .chip.is-active 等 DOM 交接接口。', 'How do the two models hand off? Same folder and chat thread—Opus documents .switch.is-on and .chip.is-active DOM hooks for GPT-6.3 Astra.'),
      c('月付、年付如何统一核算？自动折算月均固定支出与全年续费总额，拨动开关实时算出「暂停后预计年省」金额。', 'How are monthly and yearly plans reconciled? Normalize to monthly fixed burn and annual total; toggling a switch recalculates projected annual savings live.'),
    ],
    steps: [
      c('第一棒（zt-claude-opus-5.6 · 低）：亲手写出 24 KB index.html 与 30.6 KB styles.css 纯静态曜石黑+琥珀金看板，右侧内置预览直接亮出画面并输出 DOM 接口说明。', 'Stage 1 (zt-claude-opus-5.6 · low): craft static obsidian-amber index.html + styles.css, preview live in the docked inspector and document DOM hooks.'),
      c('第二棒（同会话切 zt-gpt-6.3-astra · 中）：零样式破坏新建 app.js 与同色系毛玻璃新增弹窗，接入续费开关重算、五段环形图、搜索筛选与导出账单。', 'Stage 2 (switch in-place to zt-gpt-6.3-astra · medium): preserve 100% of the CSS design, build app.js + frosted modal, live toggle math, 5-segment donut chart and filters.'),
      c('浏览器实测验收：核对新增项目、关闭两项续费后月支出（¥237 → ¥186）与预计年省（¥120 → ¥732）毫秒级重算，零控制台错误与零横向溢出。', 'Browser verification: test adding items, pausing two renewals (monthly burn ¥237 → ¥186, annual savings ¥120 → ¥732), zero console errors and zero overflow.'),
    ],
    outcome: c('点击下方「在线互动试玩」可直接体验曜石黑+琥珀金成品：拨动任意会员的自动续费开关、切换按月/按年环形图、筛选或新增一笔订阅，观察月固定支出与「暂停后预计年省」实时跳动。', 'Click "Try the interactive demo" below to operate the obsidian-amber tracker: toggle auto-renewal switches, switch monthly/yearly breakdown, filter or add a subscription, and watch savings update live.'),
    reference: c('本地 RC81 真机实操记录：第一棒 Opus 5.6 静态界面 3.1820 U + 第二棒 GPT-6.3 Astra 全功能逻辑 0.4677 U（缓存命中 90%）；实际消耗随思考档位与任务变化，不构成固定价格承诺。', 'Local RC81 Workbench log: Stage 1 Opus 5.6 static UI 3.1820 U + Stage 2 GPT-6.3 Astra full logic 0.4677 U (90% cache hit); actual usage varies by effort tier and task scope, not a price guarantee.'),
    model: 'zt-claude-opus-5.6 → zt-gpt-6.3-astra', interactive: true,
  },
];
