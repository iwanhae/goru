import { useEffect, useState } from 'react';
import type { RunStatus } from '../state/types';

interface StatusBarProps {
  status: RunStatus;
}

export function StatusBar({ status }: StatusBarProps) {
  const [now, setNow] = useState(() => Date.now());

  useEffect(() => {
    const timer = window.setInterval(() => setNow(Date.now()), 100);
    return () => window.clearInterval(timer);
  }, []);

  const elapsed = ((now - status.startedAt) / 1000).toFixed(1);
  const stepLabel =
    status.maxSteps > 0 ? `Step ${status.step}/${status.maxSteps}` : `Step ${status.step}`;
  const phaseLabel =
    status.phase === 'compact'
      ? 'Compacting context'
      : status.phase === 'tool' && status.toolName
        ? `Running ${status.toolName}`
        : 'Thinking';

  return (
    <div className="status-bar" role="status" aria-live="polite">
      <span className="loading-dots" aria-hidden="true">
        <span />
        <span />
        <span />
      </span>
      <span className="status-step">{stepLabel}</span>
      <span className="status-sep">·</span>
      <span className="status-phase">{phaseLabel}</span>
      <span className="status-elapsed">{elapsed}s</span>
    </div>
  );
}
