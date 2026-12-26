import { useEffect, useRef, useState, type PropsWithChildren } from 'react';

export function GatewayMotion({ className, children }: PropsWithChildren<{ className: string }>) {
  const root = useRef<HTMLDivElement>(null);
  const [playing, setPlaying] = useState(true);
  useEffect(() => {
    const el = root.current;
    if (!el || !window.IntersectionObserver) return;
    let visible = true;
    const sync = () => setPlaying(visible && !document.hidden);
    const observer = new IntersectionObserver(([entry]) => {
      visible = entry.isIntersecting;
      sync();
    });
    observer.observe(el);
    document.addEventListener('visibilitychange', sync);
    return () => {
      observer.disconnect();
      document.removeEventListener('visibilitychange', sync);
    };
  }, []);
  return <div className={className} ref={root} data-motion={playing ? 'play' : 'pause'}>{children}</div>;
}
