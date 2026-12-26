import { useEffect, useState } from 'react';
import { Brain, ChevronRight } from 'lucide-react';
import type { ThinkingItem } from '../types';

interface ThinkingCardProps {
  item: ThinkingItem;
}

function formatSeconds(ms: number): string {
  return `${Math.max(0.1, ms / 1000).toFixed(1)}s`;
}

export function ThinkingCard({ item }: ThinkingCardProps) {
  const [open, setOpen] = useState(true);
  const [manualToggle, setManualToggle] = useState(false);
  const [now, setNow] = useState(() => Date.now());

  useEffect(() => {
    if (!item.active) return;
    const timer = window.setInterval(() => setNow(Date.now()), 100);
    return () => window.clearInterval(timer);
  }, [item.active]);

  useEffect(() => {
    if (!item.active && !manualToggle) {
      setOpen(false);
    }
  }, [item.active, manualToggle]);

  const elapsedMs = (item.endedAt ?? now) - item.startedAt;
  const label = item.active
    ? `Thinking... ${formatSeconds(elapsedMs)}`
    : `Thought for ${formatSeconds(elapsedMs)}`;

  return (
    <details
      className={`thinking-card${item.active ? ' active' : ''}`}
      open={open}
      onToggle={(e) => {
        const nextOpen = (e.currentTarget as HTMLDetailsElement).open;
        if (nextOpen !== open) {
          setManualToggle(true);
          setOpen(nextOpen);
        }
      }}
    >
      <summary>
        <span className="thinking-title">
          <ChevronRight size={14} className="chevron" />
          <Brain size={14} />
          <span>{label}</span>
        </span>
      </summary>
      <div className="thinking-body">{item.text}</div>
    </details>
  );
}
