import { Download, Image as ImageIcon, Square } from 'lucide-react';
import { useState } from 'react';
import { imageDownloadName, safeImageURL } from '../../utils/image-url';
import { useLocale } from '../../i18n/locale';
import { cropNativeImage, type ImageCrop, type ImageScenario } from './native-image-tools';

export type ImageBatchProgress = {
  sequence: number;
  total: number;
  sent: number;
  completed: number;
  failed: number;
  bills: Record<string, number>;
  running: boolean;
  stop: 'manual' | 'balance' | 'auth' | null;
};

export function ImageBatchSummary({ batch, onStop }: { batch: ImageBatchProgress; onStop: () => void }) {
  const successful = batch.completed - batch.failed;
  const bills = Object.values(batch.bills);
  const pending = Math.max(0, successful - bills.length);
  const unsubmitted = batch.total - batch.sent;
  return (
    <div className="zt-image-batch">
      <div aria-live="polite" role="status" className="zt-image-batch__status">
        <strong>{batch.running ? '生成中' : '本批已结束'}（已完成 {batch.completed} / {batch.total} 张）</strong>
        <span>成功 {successful} 张 · 失败 {batch.failed} 张
          {batch.stop && unsubmitted > 0 ? ` · 未派发 ${unsubmitted} 张` : ''}
        </span>
        <span>本批已确认费用：{bills.length === 0 ? '暂无' : `${bills.reduce((sum, bill) => sum + bill, 0).toFixed(6)} U`}
          {pending > 0 ? ` · ${pending} 笔待确认` : ''}
        </span>
        {batch.stop === 'balance' && <span>余额不足，已停止派发剩余请求。</span>}
        {batch.stop === 'auth' && <span>登录已失效，已停止派发剩余请求。</span>}
        {(batch.running || batch.stop || batch.failed > 0) && <span>停止仅取消未派发的请求；已发出的请求仍可能计费。</span>}
      </div>
      {batch.running && !batch.stop && unsubmitted > 0 && (
        <button className="console-button console-button--secondary" onClick={onStop} type="button">
          <Square size={14} aria-hidden="true" />停止剩余生成
        </button>
      )}
    </div>
  );
}

export function ImageWorkbenchResult({ source, scenario, number, caption, workbench }: {
  source: string;
  scenario?: ImageScenario;
  number: number;
  caption?: string;
  workbench: boolean;
}) {
  const { t } = useLocale();
  const [crop, setCrop] = useState<ImageCrop | null>(null);
  const [original, setOriginal] = useState(false);
  const safeSource = safeImageURL(source);
  const cropURL = crop?.status === 'cropped' ? safeImageURL(crop.url) : undefined;
  const target = scenario && 'crop' in scenario && safeSource?.startsWith('data:image/png;base64,') ? scenario.crop : undefined;
  const displayed = !original && cropURL ? cropURL : safeSource;
  if (!safeSource) return <p className="console-state console-state--error" role="status">{t('图片地址不可用。')}</p>;
  return (
    <figure className={workbench ? 'zt-workbench__gallery-card' : 'playground-media-card'}>
      <img alt={`生成结果 ${number}`} src={displayed} onLoad={(event) => {
        if (target && !crop) setCrop(cropNativeImage(event.currentTarget, target));
      }} />
      {crop?.status === 'direction-mismatch' && <p className="zt-image-result__note">上游返回的方向与所选比例不符，已保留原图。精绘（超清）通常更稳定，但不保证方向。</p>}
      {crop?.status === 'unavailable' && <p className="zt-image-result__note">未能在浏览器裁切，已保留原图。</p>}
      <figcaption className={cropURL ? 'zt-image-result__caption' : undefined}>
        <span>{caption || '生成结果'}</span>
        {cropURL ? (
          <div className="zt-image-result__actions">
            <a download={`image-${number}-${scenario?.ratio.replace(':', 'x')}.png`} href={cropURL}>
              <Download aria-hidden="true" size={14} />下载 {scenario?.ratio} 图
            </a>
            <button className="console-icon-action" type="button" onClick={() => setOriginal(!original)}>
              <ImageIcon aria-hidden="true" size={14} />{original ? '查看裁切图' : '查看原图'}
            </button>
            <a download={imageDownloadName(safeSource, `image-${number}-original`)} href={safeSource}><Download aria-hidden="true" size={14} />下载原图</a>
          </div>
        ) : <a download={imageDownloadName(safeSource, `image-${number}`)} href={safeSource} rel="noreferrer" target="_blank"><Download aria-hidden="true" size={14} />{workbench ? '下载' : `下载图片 ${number}`}</a>}
      </figcaption>
    </figure>
  );
}
