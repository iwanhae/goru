import { useEffect, useState } from 'react';
import { ChevronRight } from 'lucide-react';
import type { ThinkingItem } from '../state/types';

interface ThinkingCardProps {
  item: ThinkingItem;
}

function formatDuration(ms: number): string {
  const sec = Math.max(0.1, ms / 1000);
  if (sec < 60) {
    return `${sec.toFixed(1)}s`;
  }
  const mins = Math.floor(sec / 60);
  const remSec = Math.floor(sec % 60);
  return `${mins}m ${remSec}s`;
}

export function ThinkingCard({ item }: ThinkingCardProps) {
  const [open, setOpen] = useState(false);
  const [now, setNow] = useState(() => Date.now());

  useEffect(() => {
    if (!item.active) return;
    const timer = window.setInterval(() => setNow(Date.now()), 100);
    return () => window.clearInterval(timer);
  }, [item.active]);

  const elapsedMs = (item.endedAt ?? now) - item.startedAt;
  const label = item.active
    ? `Thinking ${formatDuration(elapsedMs)}`
    : `Thought for ${formatDuration(elapsedMs)}`;

  return (
    <div className="thinking-block">
      <button
        type="button"
        className="thinking-toggle"
        aria-expanded={open}
        onClick={() => setOpen((prev) => !prev)}
      >
        <span>{label}</span>
        {item.active && (
          <span className="loading-dots" aria-hidden="true">
            <span />
            <span />
            <span />
          </span>
        )}
        <ChevronRight size={14} className={`chevron${open ? ' open' : ''}`} />
      </button>
      {open && <div className="thinking-body">{item.text}</div>}
    </div>
  );
}
