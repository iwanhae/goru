import { memo } from 'react';
import { LoadingDots } from './LoadingDots';
import { useTicker } from './useTicker';
import type { RunStatus } from '../state/types';

interface StatusBarProps {
  status: RunStatus;
}

export const StatusBar = memo(function StatusBar({ status }: StatusBarProps) {
  const now = useTicker(true);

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
    <div className="status-bar">
      <LoadingDots />
      <span className="status-live" role="status" aria-live="polite">
        <span className="status-step">{stepLabel}</span>
        <span className="status-sep">·</span>
        <span>{phaseLabel}</span>
      </span>
      <span className="status-elapsed" aria-hidden="true">
        {elapsed}s
      </span>
    </div>
  );
});
