import { Check, Copy } from 'lucide-react';
import { useEffect, useRef, useState } from 'react';
import { useLocale } from '../i18n/locale';
import { copyTextToClipboard } from '../utils/clipboard';

export function CopyAction({ value, label, text, className }: {
  value: string; label: string; text?: string; className?: string;
}) {
  const { t } = useLocale();
  const [state, setState] = useState<'idle' | 'copied' | 'failed'>('idle');
  const sequence = useRef<symbol | null>(null);
  const timer = useRef<number>(undefined);
  useEffect(() => {
    setState('idle');
    return () => {
      sequence.current = null;
      window.clearTimeout(timer.current);
    };
  }, [value]);
  async function copy() {
    const id = Symbol();
    sequence.current = id;
    window.clearTimeout(timer.current);
    setState('idle');
    try {
      await copyTextToClipboard(value);
      if (id !== sequence.current) return;
      setState('copied');
    } catch {
      if (id !== sequence.current) return;
      setState('failed');
    }
    timer.current = window.setTimeout(() => setState('idle'), 2600);
  }
  return <button type="button" className={className ?? 'q-copy'} aria-label={label} title={label} onClick={copy}>
    {state === 'copied' ? <Check size={16} aria-hidden /> : <Copy size={16} aria-hidden />}
    {text && <span>{text}</span>}
    {state !== 'idle' && <span role="status" className={state === 'failed' ? 'q-copy-error' : 'sr-only'}>
      {t(state === 'failed' ? '复制失败，请手动复制' : '已复制')}
    </span>}
  </button>;
}
