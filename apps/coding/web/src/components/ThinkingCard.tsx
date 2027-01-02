import { useState } from 'react';
import { ChevronRight } from 'lucide-react';
import { LoadingDots } from './LoadingDots';
import { useTicker } from './useTicker';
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
  const now = useTicker(item.active);

  const elapsedMs = item.active ? now - item.startedAt : item.endedAt - item.startedAt;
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
        {item.active && <LoadingDots />}
        <ChevronRight size={14} className={`chevron${open ? ' open' : ''}`} />
      </button>
      {open && <div className="thinking-body">{item.text}</div>}
    </div>
  );
}
