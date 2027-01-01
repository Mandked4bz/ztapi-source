import { cleanup, waitFor, fireEvent, render, screen, within } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';
import { afterEach, expect, it, vi } from 'vitest';
import { clearAuthSession, setAuthSession } from '../../api/client';
import { LocaleProvider } from '../../i18n/locale';
import { ModelsPage } from './ModelsPage';
import { SupportedModelsPage } from './SupportedModelsPage';
import { readFileSync } from 'node:fs';
import { PlaygroundPage } from '../playground/PlaygroundPage';
import { parsePricingEnvelope, parseUserModelCatalog } from '../../api/contracts';
import { inlineImageURL, imageDownloadName } from '../../utils/image-url';

const path = process.env.S89_CATALOG_FIXTURE;
const fixture = path && JSON.parse(readFileSync(path, 'utf8'));
const linked = it.skipIf(!fixture);
const model = 'zt-nano-banana-2';

afterEach(() => {
  cleanup();
  clearAuthSession();
  localStorage.clear();
  vi.unstubAllGlobals();
});

it.each([['/9j/', 'jpeg', 'jpg'], ['iVBORw==', 'png', 'png'], ['UklGRg==', 'webp', 'webp']])(
  'detects %s media type and suffix', (magic, type, extension) => {
    const url = inlineImageURL(magic);
    expect(url).toBe('data:image/' + type + ';base64,' + magic);
    expect(imageDownloadName(url, 'sample')).toBe('sample.' + extension);
  },
);

linked('accepts the isolated HTTP pricing, market and account responses without rewriting', () => {
  for (const key of ['/api/pricing', '/api/market/models']) parsePricingEnvelope(fixture.catalogs[key]);
  parseUserModelCatalog(fixture.catalogs['/api/user/models']);
});

function mount(view) {
  const generated = vi.fn();
  setAuthSession({access_token:'offline', expires_in:900, user:{id:9, username:'fixture',role:1,group:'default'}});
  vi.stubGlobal('fetch', async (input, init) => {
    const url = new URL(String(input),'http://localhost').pathname;
    let body = fixture.catalogs[url];
    if (url === '/api/status') body = {success:true,data:{quota_per_unit:500000,usd_exchange_rate:7}};
    if (url.startsWith('/api/token/')) body = {success:true,data:{page:1,page_size:100,total:1,items:[{
      id:15,user_id:9,status:1,name:'workbench',created_time:1,accessed_time:0,expired_time:-1,
      remain_quota:100,unlimited_quota:true,model_limits_enabled:false,model_limits:'',allow_ips:'',key_prefix:'sk-zt-offline...',
    }]}};
    if (url === '/pg/images/generations') {
      generated(JSON.parse(init.body));
      body = fixture.result;
    }
    if (!body) throw Error('unexpected offline route: '+url);
    return Response.json(body);
  });
  render(<LocaleProvider><MemoryRouter initialEntries={['/?model='+model]}>{view}</MemoryRouter></LocaleProvider>);
  return generated;
}

linked.each(['public','account'])('shows per-image price and single input column: %s',async view => {
  mount(view === 'public' ? <ModelsPage/> : <SupportedModelsPage/>);
  const card = await screen.findByRole('article',{name:model});
  if (view === 'public' || screen.getByRole('button',{name:'人民币'}).getAttribute('aria-pressed') === 'true') {
    expect(card).toHaveTextContent('0.56 元 / 张');
    expect(card).toHaveTextContent('0.08 U');
    fireEvent.click(screen.getByRole('button',{name:'U'}));
  }
  expect(card).toHaveTextContent('0.08 U / 张');
  expect(within(card).getByLabelText('仅输入计费')).toHaveTextContent('—');
  fireEvent.click(within(card).getByRole('button',{name:'查看 '+model+' 完整价格'}));
  expect(screen.getByRole('dialog')).toHaveTextContent('1024x1024');
});

linked('uses the ratio and resolution controls and downloads actual JPEG', async () => {
  const generated = mount(<PlaygroundPage initialMode="image" workbench/>);
  expect(await screen.findByLabelText('图片比例')).toHaveValue('1:1');
  expect(screen.getByLabelText('图片分辨率')).toHaveValue('1K');
  fireEvent.change(screen.getByLabelText('图片提示词'),{target:{value:'cup'}});
  const run = screen.getByRole('button',{name:'生成图片'});
  await waitFor(()=>expect(run).toBeEnabled());
  fireEvent.click(run);
  await waitFor(()=>expect(generated).toHaveBeenCalledTimes(1));
  expect(generated.mock.calls[0][0]).toMatchObject({model,size:'1024x1024',quality:'standard',n:1});
  const image = await screen.findByRole('img',{name:'生成结果 1'});
  expect(image.src.startsWith('data:image/jpeg;base64,/9j/')).toBe(true);
  expect(document.querySelector('a[download$=".jpg"]')?.href===image.src).toBe(true);
});
