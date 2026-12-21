import { useEffect, useRef, useState } from 'react';
import { ArrowDown, ArrowRight, Check, ChevronRight, Play, X } from 'lucide-react';
import { PublicHeader } from '../../components/layout/PublicHeader';
import { useLocale } from '../../i18n/locale';
import { usePublicPageMeta } from '../../utils/pageMeta';
import { showcaseCases, type ShowcaseCase } from './cases';
import './showcase.css';

const base = '/brand/showcase-20261221/';
type Pair = { zh: string; en: string };
const workflow = [
  { title: { zh: '大白话抛念头', en: 'Say what you want' }, copy: { zh: '像和技术合伙人聊天，说出困扰或想法，不用背提示词。', en: 'Describe the problem or idea as you would to a technical partner.' } },
  { title: { zh: 'AI 追问定方案', en: 'Clarify the plan' }, copy: { zh: '先用只读模式，让 AI 追问关键约束，确认目标和验收标准。', en: 'Start read-only; clarify constraints, goals and acceptance criteria.' } },
  { title: { zh: '本机动手落地', en: 'Build on your computer' }, copy: { zh: '确认方案后授权动手或全权，写代码、跑测试、打开浏览器验收。', en: 'After approval, authorize work: write code, run tests and inspect browser results.' } },
];

function imageOf(id: string) { return `${base}${id}.png`; }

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
          <figure className="case-client-proof"><img src={`${base}rc73-handoff.png`} alt={zh ? 'RC73 客户端跨模型接力回归截图（离线测试数据）' : 'RC73 cross-model handoff regression screenshot with offline fixture data'} loading="lazy"/><figcaption>{zh ? 'RC73 客户端真机回归截图（离线夹具，不是这条案例的原始历史会话）' : 'Actual RC73 client regression capture (offline fixture, not the original case conversation)'}</figcaption></figure>
          <p className="case-reference"><code>{item.model}</code> · {pick(item.reference)}</p>
        </div>
      </section>
      <section className="case-act">
        <span className="case-act__number">03</span><div><h3>{zh ? '第三幕 · 落地成品' : 'Act 3 · The result'}</h3><p>{pick(item.outcome)}</p>
          {play ? <iframe className="case-sandbox" title={`${item.name} ${zh ? '离线沙盒' : 'offline sandbox'}`} src={`${base}demo.html?case=${item.id}&lang=${zh ? 'zh' : 'en'}`} sandbox="allow-scripts allow-downloads" referrerPolicy="no-referrer" /> : <img className="case-result" src={imageOf(item.id)} alt={`${item.name} ${zh ? '浏览器实拍' : 'browser capture'}`} />}
          {item.interactive && <button className="button-link button-link--primary case-play" type="button" onClick={() => setPlay(!play)}>{play ? <X size={16} /> : <Play size={16} />}{play ? (zh ? '关闭试玩' : 'Close demo') : (zh ? '在线互动试玩' : 'Try the interactive demo')}</button>}
          <p className="case-disclaimer">{zh ? '离线复现 · 使用示例数据，不调用付费模型、不读取本机文件。' : 'Offline reproduction · sample data only, no model calls or local file access.'}</p>
        </div>
      </section>
      <footer className="case-detail__footer"><a className="button-link button-link--primary" href="/client">{zh ? '下载 Windows 客户端，把你的想法聊出来' : 'Download the Windows client and build your idea'}<ArrowRight size={17} /></a></footer>
    </div>
  </dialog>;
}

export function ShowcasePage() {
  const { locale } = useLocale();
  const zh = locale !== 'en';
  const pick = (pair: Pair) => zh ? pair.zh : pair.en;
  const [category, setCategory] = useState('all');
  const [selected, setSelected] = useState<ShowcaseCase | null>(null);
  usePublicPageMeta({
    title: zh ? 'ZTAPI 精品实战案例馆 | 从一句话到成品' : 'ZTAPI Showcase | From an idea to a working project',
    description: zh ? '六个可运行的离线实战复现，探索从大白话、AI 追问到本机开发的三个阶段。' : 'Six working offline demos, from plain language and AI clarification to local development.',
    canonicalPath: '/showcase', image: `https://ztapi.vip/brand/ztapi-showcase-og-20261221.png`,
    imageAlt: zh ? 'ZTAPI 实战案例馆的真实浏览器复现画面' : 'Browser captures of working ZTAPI showcase demos',
  });
  const filtered = showcaseCases.filter((item) => category === 'all' || item.id === category);
  return <div className="showcase-page"><PublicHeader />
    <main>
      <section className="showcase-hero" aria-labelledby="showcase-title">
        <img className="showcase-hero__image" src={imageOf('neon')} alt="" fetchPriority="high" />
        <div className="showcase-hero__shade" />
        <div className="public-shell showcase-hero__body">
          <p className="case-kicker">ZTAPI WORKBENCH / SHOWCASE / 01–06</p>
          <h1 id="showcase-title">{zh ? '精品实战案例馆' : 'The ZTAPI Showcase'}</h1>
          <p>{zh ? '一句普通话，变成你能亲手操作的成品。六种真实浏览器复现，看看从想法到落地究竟怎么发生。' : 'Turn ordinary language into something you can actually use. Six working browser reproductions show the path from idea to result.'}</p>
          <div className="showcase-hero__actions"><a href="#cases" className="button-link button-link--primary">{zh ? '浏览六个案例' : 'Explore six cases'}<ArrowDown size={17}/></a><button type="button" className="showcase-featured" onClick={() => setSelected(showcaseCases[0])}><Play size={16} /> NEON PULSE <ChevronRight size={15}/></button></div>
        </div>
        <span className="showcase-hero__caption">01 / NEON PULSE · {zh ? '浏览器实拍' : 'Browser capture'}</span>
      </section>
      <section className="public-shell showcase-workflow" aria-labelledby="workflow-title">
        <div className="showcase-section-heading"><p className="case-kicker">WORKFLOW / 01–03</p><h2 id="workflow-title">{zh ? '三步把模糊念头变成真实软件' : 'Three steps from a fuzzy idea to software'}</h2></div>
        <ol>{workflow.map((step, i) => <li key={step.title.en}><span className="workflow-number">0{i + 1}</span><div><h3>{pick(step.title)}</h3><p>{pick(step.copy)}</p></div>{i < 2 && <ChevronRight className="workflow-arrow" size={20} aria-hidden="true"/>}</li>)}</ol>
      </section>
      <section className="public-shell showcase-gallery" id="cases" aria-labelledby="gallery-title">
        <div className="showcase-section-heading showcase-gallery__heading"><div><p className="case-kicker">SELECTED PROJECTS / 06</p><h2 id="gallery-title">{zh ? '选一个与你有关的场景' : 'Find your kind of project'}</h2></div><span className="case-count"><Check size={15}/>{zh ? '六个离线复现 · 可互动' : 'Six working offline demos'}</span></div>
        <nav className="showcase-filters" aria-label={zh ? '案例分类' : 'Case categories'}>
          <button type="button" aria-pressed={category === 'all'} onClick={() => setCategory('all')}>{zh ? '全部' : 'All'}</button>
          {showcaseCases.map(item => <button type="button" key={item.id} aria-pressed={category === item.id} onClick={() => setCategory(item.id)}>{pick(item.category)}</button>)}
        </nav>
        <div className="showcase-grid">
          {filtered.map(item => <button className="showcase-card" type="button" key={item.id} onClick={() => setSelected(item)} aria-label={`${zh ? '查看案例' : 'View case'} ${item.name}`}>
            <div className="showcase-card__visual"><img src={imageOf(item.id)} alt={`${item.name} ${zh ? '成品实拍' : 'working demo capture'}`} loading="lazy" width={1600} height={1000}/><span className="showcase-card__label">{pick(item.category)}</span><span className="showcase-card__play"><Play size={15}/></span></div>
            <div className="showcase-card__copy"><p className="case-kicker">{item.name}</p><h3>{pick(item.title)}</h3><p>{pick(item.summary)}</p><span className="showcase-card__link">{zh ? '查看蜕变三幕剧' : 'View the three acts'}<ArrowRight size={16}/></span></div>
          </button>)}
        </div>
        <p className="case-disclaimer">{zh ? '案例为可运行的离线复现，追问与步骤为参考示例；历史参考耗费不构成价格承诺。' : 'Cases are working offline reproductions. Questions and steps are illustrative; reference costs are not price guarantees.'}</p>
      </section>
      <section className="showcase-bottom"><div className="public-shell showcase-bottom__inner"><div><p className="case-kicker">ZTAPI WORKBENCH / RC73</p><h2>{zh ? '现在，轮到你的想法了。' : 'Now it is your idea.'}</h2></div><a href="/client" className="button-link button-link--primary">{zh ? '下载 Windows 桌面工作台' : 'Download the Windows Workbench'}<ArrowRight size={18}/></a></div></section>
    </main>
    {selected && <CaseDetail key={selected.id} item={selected} dismiss={() => setSelected(null)}/>}
  </div>;
}
