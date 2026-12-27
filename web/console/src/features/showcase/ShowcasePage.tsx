import { useEffect, useRef, useState } from 'react';
import { ArrowDown, ArrowRight, BrainCircuit, Check, ChevronRight, Code2, Play, ShieldCheck, X } from 'lucide-react';
import { PublicHeader } from '../../components/layout/PublicHeader';
import { useLocale } from '../../i18n/locale';
import { usePublicPageMeta } from '../../utils/pageMeta';
import { showcaseCases, type ShowcaseCase } from './cases';
import { sandboxDocument } from './sandbox';
import { SubtrackDemo } from './SubtrackDemo';
import './showcase.css';

const base = '/brand/showcase-20261221/';
type Pair = { zh: string; en: string };
const workflow = [
  { title: { zh: '大白话抛念头', en: 'Say what you want' }, copy: { zh: '像和技术合伙人聊天，说出困扰或想法，不用背提示词。', en: 'Describe the problem or idea as you would to a technical partner.' } },
  { title: { zh: 'AI 追问定方案', en: 'Clarify the plan' }, copy: { zh: '先用只读模式，让 AI 追问关键约束，确认目标和验收标准。', en: 'Start read-only; clarify constraints, goals and acceptance criteria.' } },
  { title: { zh: '本机动手落地', en: 'Build on your computer' }, copy: { zh: '确认方案后授权动手或全权，写代码、跑测试、打开浏览器验收。', en: 'After approval, authorize work: write code, run tests and inspect browser results.' } },
];

function imageOf(id: string) { return `${base}${id === 'team' || id === 'studio' ? `${id}-s74-2` : id}.png`; }

const roles = [
  { icon: BrainCircuit, title: { zh: '大脑架构师', en: 'Architect' }, mode: { zh: '只读规划', en: 'Read-only planning' }, model: 'zt-claude-opus-5.5', copy: { zh: '通读项目，追问约束，定模块、接口契约与验收标准；不贸然改代码。', en: 'Read the project, clarify constraints, define interfaces and acceptance criteria before editing.' } },
  { icon: Code2, title: { zh: '主力工程师', en: 'Implementer' }, mode: { zh: '动手 / 全权 · 高', en: 'Build / full access · high' }, model: 'zt-gpt-6.3-astra', copy: { zh: '按方案写全栈代码、跑单测、核验浏览器成果。所有改动留在同一项目。', en: 'Implement, test and inspect the browser result in the same project.' } },
  { icon: ShieldCheck, title: { zh: '异构审计官', en: 'Independent reviewer' }, mode: { zh: '只读 / 挑刺互审', en: 'Read-only / cross-review' }, model: 'zt-glm-5.3', copy: { zh: '换一套模型视角，独立复核文件差异、权限、竞态和边界漏测，再交回修复。', en: 'Change model perspective; independently review diffs, permissions, races and missed edge cases.' } },
];

const entryModes = [
  { title: { zh: '同项目多会话 / 切模接力', en: 'Same project / switch models' }, copy: { zh: '在一个本地项目下开角色会话，或在同一会话分阶段切换模型与只读、动手、全权档位。', en: 'Open separate role chats in one project, or switch model and permission mode between stages of a single chat.' } },
  { title: { zh: '找第二个模型挑刺互审', en: 'Have a second model review' }, copy: { zh: '设置 → 工具与集成 → 双模型协作对比，打开高级协作，勾选「对本会话的项目改动启用」，指定审阅模型与 1～3 轮复核。', en: 'Settings → Tools & Integrations → Compare two models. In advanced collaboration, enable review for project edits in this chat, select a reviewer and 1–3 rounds.' } },
  { title: { zh: '自动省钱分工', en: 'Budget-aware automatic roles' }, copy: { zh: '在预算舱配置「想方案用 / 写代码用 / 总结打杂用」，让不同阶段匹配相应模型。', en: 'In the budget deck, assign Planning / Coding / Summaries to models appropriate for each stage.' } },
];

function CaseDetail({ item, dismiss }: { item: ShowcaseCase; dismiss: () => void }) {
  const { locale } = useLocale();
  const pick = (pair: Pair) => locale === 'en' ? pair.en : pair.zh;
  const zh = locale !== 'en';
  const dialog = useRef<HTMLDialogElement>(null);
  const [play, setPlay] = useState(false);
  useEffect(() => {
    const el = dialog.current;
    if (el && !el.open) el.showModal();
    return () => { if (el?.open) el.close(); };
  }, []);

  return <dialog className="case-detail" ref={dialog} onCancel={(event) => { event.preventDefault(); dismiss(); }} aria-labelledby="case-title" onClick={(event) => { if (event.target === dialog.current) dismiss(); }}>
    <div className="case-detail__content">
      <header className="case-detail__header">
        <div><span className="case-kicker">{item.name} / {pick(item.category)}</span><h2 id="case-title">{pick(item.title)}</h2></div>
        <button type="button" aria-label={zh ? '关闭案例' : 'Close case'} onClick={dismiss} className="case-close"><X size={22} /></button>
      </header>
      <section className="case-act">
        <span className="case-act__number">01</span><div><h3>{zh ? '第一幕 · 用户最初那句大白话' : 'Act 1 · The first plain-language idea'}</h3><blockquote>{pick(item.prompt)}</blockquote></div>
      </section>
      <section className="case-act">
        <span className="case-act__number">02</span><div><h3>{zh ? '第二幕 · AI 追问与执行轨迹' : 'Act 2 · Questions and execution'}</h3>
          <div className="case-detail__columns"><div><h4>{zh ? '先探讨 · 只读' : 'Discuss · read-only'}</h4><ol className="case-questions">{item.questions.map((question) => <li key={question.en}>{pick(question)}</li>)}</ol></div>
          <div><h4>{zh ? '再动手 · 参考执行路径' : 'Build · reference workflow'}</h4><ol className="case-trace">{item.steps.map((step, i) => <li key={step.en}><span>{String(i + 1).padStart(2, '0')}</span>{pick(step)}</li>)}</ol></div></div>
          <figure className="case-client-proof"><img src={`${base}${item.id === 'subtrack' ? 'subtrack-workbench.png' : 'team-workbench-s74-2.png'}`} alt={item.id === 'subtrack' ? (zh ? 'RC81 真实客户端 Opus 5.6 静态界面与 GPT-6.3 Astra 同会话接力场景' : 'Actual RC81 Workbench capture showing Opus 5.6 static UI handoff to GPT-6.3 Astra') : (zh ? '真实客户端跨模型接力中文离线场景' : 'Actual client interface with an illustrative cross-model workflow')} loading="lazy"/><figcaption>{item.id === 'subtrack' ? (zh ? 'RC81 真实客户端三栏同框：右侧为 Opus 5.6 亲手绘出的静态预览，中间为其留下的 DOM 交接接口，底部原地切换 GPT-6.3 Astra 编写全套 JS 功能。' : 'Actual RC81 Workbench three-column capture: Opus 5.6 static preview on the right, DOM handoff hooks in the center, and GPT-6.3 Astra queued below to wire JS logic.') : (zh ? '真实客户端界面，中文离线示例会话，非原始历史模型轨迹。' : 'Actual client interface with an illustrative offline conversation, not a historical model trace.')}</figcaption></figure>
          <p className="case-reference"><code>{item.model}</code> · {pick(item.reference)}</p>
        </div>
      </section>
      <section className="case-act">
        <span className="case-act__number">03</span><div><h3>{zh ? '第三幕 · 落地成品' : 'Act 3 · The result'}</h3><p>{pick(item.outcome)}</p>
          {play ? (item.id === 'subtrack' ? <SubtrackDemo locale={zh ? 'zh' : 'en'} /> : <iframe className="case-sandbox" title={`${item.name} ${zh ? '离线沙盒' : 'offline sandbox'}`} srcDoc={sandboxDocument(item.id, zh ? 'zh' : 'en')} sandbox="allow-scripts allow-downloads" referrerPolicy="no-referrer" />) : <img className="case-result" src={imageOf(item.id)} alt={`${item.name} ${zh ? '浏览器实拍' : 'browser capture'}`} />}
          {item.interactive && <button className="button-link button-link--primary case-play" type="button" onClick={() => setPlay(!play)}>{play ? <X size={16} /> : <Play size={16} />}{play ? (zh ? '关闭试玩' : 'Close demo') : (zh ? '在线互动试玩' : 'Try the interactive demo')}</button>}
          <p className="case-disclaimer">{zh ? '离线复现 · 使用示例数据，不调用付费模型、不读取本机文件。' : 'Offline reproduction · sample data only, no model calls or local file access.'}</p>
        </div>
      </section>
      <footer className="case-detail__footer"><a className="button-link button-link--primary" href="/client">{zh ? '下载 Windows 客户端，把你的想法聊出来' : 'Download the Windows client and build your idea'}<ArrowRight size={17} /></a></footer>
    </div>
  </dialog>;
}

export function ShowcasePage({ standalone = false }: { standalone?: boolean } = {}) {
  const { locale } = useLocale();
  const zh = locale !== 'en';
  const pick = (pair: Pair) => zh ? pair.zh : pair.en;
  const [category, setCategory] = useState('all');
  const [selected, setSelected] = useState<ShowcaseCase | null>(() => showcaseCases.find(item => item.id === new URLSearchParams(window.location.search).get('case')) ?? null);
  const subtrackCase = showcaseCases.find(item => item.id === 'subtrack') ?? showcaseCases[showcaseCases.length - 1];
  const teamCase = showcaseCases.find(item => item.id === 'team') ?? showcaseCases[6];
  usePublicPageMeta({
    title: zh ? 'ZTAPI 精品实战案例馆 | 从一句话到成品' : 'ZTAPI Showcase | From an idea to a working project',
    description: zh ? '八个可运行的离线实战复现，涵盖 Opus 5.6 审美界面与 GPT-6.3 Astra 编码接力、本机开发及跨厂商组队。' : 'Eight working offline demos, featuring Opus 5.6 UI design + GPT-6.3 Astra coding relay, local development and cross-model teamwork.',
    canonicalPath: '/showcase', image: `https://ztapi.vip${base}ztapi-showcase-og-s74-2.png`,
    imageAlt: zh ? 'ZTAPI 实战案例馆的真实浏览器复现画面' : 'Browser captures of working ZTAPI showcase demos',
  });
  const filtered = category === 'all'
    ? [subtrackCase, teamCase, ...showcaseCases.filter(item => item.id !== 'subtrack' && item.id !== 'team')]
    : showcaseCases.filter(item => item.id === category);
  return <div className="showcase-page"><PublicHeader documentNavigation={standalone} />
    <main>
      <section className="showcase-hero" aria-labelledby="showcase-title">
        <img className="showcase-hero__image" src={imageOf('neon')} alt="" fetchPriority="high" />
        <div className="showcase-hero__shade" />
        <div className="public-shell showcase-hero__body">
          <p className="case-kicker">ZTAPI WORKBENCH / SHOWCASE / 01–08</p>
          <h1 id="showcase-title">{zh ? '精品实战案例馆' : 'The ZTAPI Showcase'}</h1>
          <p>{zh ? '一句大白话，变成你能亲手操作的成品。八种浏览器离线实战，从审美定调到全栈落地，再到跨厂商接力。' : 'Turn ordinary language into something you can actually use. Eight offline browser projects, from aesthetic UI design to full delivery and cross-model teamwork.'}</p>
          <div className="showcase-hero__actions"><a href="#cases" className="button-link button-link--primary">{zh ? '浏览八个案例' : 'Explore eight cases'}<ArrowDown size={17}/></a><button type="button" className="showcase-featured" onClick={() => setSelected(subtrackCase)}><Play size={16} /> SUBTRACK · OPUS 5.6 × GPT-6.3 <ChevronRight size={15}/></button><button type="button" className="showcase-featured" onClick={() => setSelected(teamCase)}><Play size={16} /> TEAM RELAY <ChevronRight size={15}/></button></div>
        </div>
        <span className="showcase-hero__caption">01 / NEON PULSE · {zh ? '浏览器实拍' : 'Browser capture'}</span>
      </section>
      <section className="public-shell showcase-workflow" aria-labelledby="workflow-title">
        <div className="showcase-section-heading"><p className="case-kicker">WORKFLOW / 01–03</p><h2 id="workflow-title">{zh ? '三步把模糊念头变成真实软件' : 'Three steps from a fuzzy idea to software'}</h2></div>
        <ol>{workflow.map((step, i) => <li key={step.title.en}><span className="workflow-number">0{i + 1}</span><div><h3>{pick(step.title)}</h3><p>{pick(step.copy)}</p></div>{i < 2 && <ChevronRight className="workflow-arrow" size={20} aria-hidden="true"/>}</li>)}</ol>
      </section>
      <section className="showcase-team" aria-labelledby="team-title">
        <div className="public-shell showcase-team__inner">
          <div className="showcase-section-heading"><p className="case-kicker">TEAM RELAY / MULTI-MODEL</p><h2 id="team-title">{zh ? '一个本地项目，组建你的跨厂商 AI 梦之队' : 'One local project. Build your cross-model AI team.'}</h2><p>{zh ? '不要让同一个模型既写代码又做唯一审核者。让不同模型的能力互补，减少同源盲区。' : 'Avoid making the author the only reviewer. Combine different model perspectives to reduce shared blind spots.'}</p></div>
          <div className="team-project"><span>{zh ? '本地项目' : 'LOCAL PROJECT'}</span><strong>{zh ? '订单结算与退款保护' : 'Order settlement & refund protection'}</strong><span>{zh ? '共享文件 · 独立视角' : 'Shared files · independent perspectives'}</span></div>
          <ol className="team-roles">{roles.map((role, i) => <li key={role.model}><div className="team-role__heading"><role.icon size={25} aria-hidden="true"/><span>0{i + 1}</span></div><h3>{pick(role.title)}</h3><p className="team-mode">{pick(role.mode)}</p><code>{role.model}</code><p>{pick(role.copy)}</p>{i < 2 && <ChevronRight className="team-arrow" size={21} aria-hidden="true"/>}</li>)}</ol>
          <p className="team-loop"><ShieldCheck size={16}/>{zh ? '审核发现问题 → 主力修复 → 再由独立模型复核' : 'Reviewer identifies issues → implementer fixes → independent review again'}</p>
          <h3 className="team-entry-title">{zh ? '在 ZTAPI Workbench 中如何开启？' : 'How to start in ZTAPI Workbench'}</h3>
          <div className="team-entries">{entryModes.map(entry => <div key={entry.title.en}><h4>{pick(entry.title)}</h4><p>{pick(entry.copy)}</p></div>)}</div>
          <p className="team-note">{zh ? '这是跨会话、跨阶段的角色分工。单轮内部自动派生的子代理仍默认跟随本轮主模型与思考强度，不自动降级或擅自换模。' : 'These are roles across chats or stages. Within a single turn, automatically spawned subagents still inherit that turn’s primary model and reasoning effort by default; no automatic downgrade or model substitution.'}</p>
          <button className="button-link button-link--primary" onClick={() => setSelected(teamCase)} type="button">{zh ? '查看 TEAM RELAY 三幕实战' : 'Explore TEAM RELAY in three acts'}<ArrowRight size={17}/></button>
        </div>
      </section>
      <section className="public-shell showcase-gallery" id="cases" aria-labelledby="gallery-title">
        <div className="showcase-section-heading showcase-gallery__heading"><div><p className="case-kicker">SELECTED PROJECTS / 08</p><h2 id="gallery-title">{zh ? '选一个与你有关的场景' : 'Find your kind of project'}</h2></div><span className="case-count"><Check size={15}/>{zh ? '八个离线复现 · 可互动' : 'Eight working offline demos'}</span></div>
        <nav className="showcase-filters" aria-label={zh ? '案例分类' : 'Case categories'}>
          <button type="button" aria-pressed={category === 'all'} onClick={() => setCategory('all')}>{zh ? '全部' : 'All'}</button>
          {showcaseCases.map(item => <button type="button" key={item.id} aria-pressed={category === item.id} onClick={() => setCategory(item.id)}>{pick(item.category)}</button>)}
        </nav>
        <div className="showcase-grid">
          {filtered.map(item => <button className="showcase-card" data-case={item.id} type="button" key={item.id} onClick={() => setSelected(item)} aria-label={`${zh ? '查看案例' : 'View case'} ${item.name}`}>
            <div className="showcase-card__visual"><img src={imageOf(item.id)} alt={`${item.name} ${zh ? '成品实拍' : 'working demo capture'}`} loading="lazy" width={1600} height={1000}/><span className="showcase-card__label">{pick(item.category)}</span><span className="showcase-card__play"><Play size={15}/></span></div>
            <div className="showcase-card__copy"><p className="case-kicker">{item.name}</p><h3>{pick(item.title)}</h3><p>{pick(item.summary)}</p><span className="showcase-card__link">{zh ? '查看蜕变三幕剧' : 'View the three acts'}<ArrowRight size={16}/></span></div>
          </button>)}
        </div>
        <p className="case-disclaimer">{zh ? '案例为可运行的离线复现，追问与步骤为参考示例；历史参考耗费不构成价格承诺。' : 'Cases are working offline reproductions. Questions and steps are illustrative; reference costs are not price guarantees.'}</p>
      </section>
      <section className="showcase-bottom"><div className="public-shell showcase-bottom__inner"><div><p className="case-kicker">ZTAPI WORKBENCH / RC81</p><h2>{zh ? '现在，轮到你的想法了。' : 'Now it is your idea.'}</h2></div><a href="/client" className="button-link button-link--primary">{zh ? '下载 Windows 桌面工作台' : 'Download the Windows Workbench'}<ArrowRight size={18}/></a></div></section>
    </main>
    {selected && <CaseDetail key={selected.id} item={selected} dismiss={() => setSelected(null)}/>}
  </div>;
}
