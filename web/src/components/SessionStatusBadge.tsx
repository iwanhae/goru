import type { SessionStatus } from '../state/types';

interface SessionStatusBadgeProps {
  status: SessionStatus;
  showLabel?: boolean;
}

const STATUS_LABELS: Record<SessionStatus, string> = {
  queued: 'Queued',
  running: 'Running',
  idle: 'Idle',
};

export function SessionStatusBadge({ status, showLabel = false }: SessionStatusBadgeProps) {
  const label = STATUS_LABELS[status];
  return (
    <span
      className={`session-status ${status}`}
      role="img"
      aria-label={`Status: ${label}`}
      title={`Status: ${label}`}
    >
      <span className="session-status-dot" aria-hidden="true" />
      {showLabel && <span className="session-status-label">{label}</span>}
    </span>
  );
}
