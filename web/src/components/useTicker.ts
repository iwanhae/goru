import { useEffect, useState } from 'react';

const TICK_INTERVAL_MS = 100;

export function useTicker(enabled: boolean): number {
  const [now, setNow] = useState(() => Date.now());

  useEffect(() => {
    if (!enabled) return;
    const timer = window.setInterval(() => setNow(Date.now()), TICK_INTERVAL_MS);
    return () => window.clearInterval(timer);
  }, [enabled]);

  return now;
}
