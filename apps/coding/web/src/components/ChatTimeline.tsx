import { useCallback, useEffect, useRef, useState } from 'react';
import { ArrowDown } from 'lucide-react';
import { CompactionCard } from './CompactionCard';
import { CopyButton } from './CopyButton';
import { MarkdownView } from './MarkdownView';
import { SubagentResultCard } from './SubagentResultCard';
import { ThinkingCard } from './ThinkingCard';
import { ToolCard } from './ToolCard';
import { toolIsExpanded } from '../state/workspace';
import type { QueuedInput, RunStatus, TimelineItem, ToolExpansionState } from '../state/types';

const STICKY_THRESHOLD_PX = 48;

interface ChatTimelineProps {
  items: TimelineItem[];
  queuedInputs: QueuedInput[];
  runStatus: RunStatus | null;
  toolExpansion: ToolExpansionState;
  resetScrollKey: number;
  onOpenSession?: (id: string) => void;
  openSessionDisabled?: boolean;
  onToolOpenChange: (id: string, open: boolean) => void;
}

export function ChatTimeline({
  items,
  queuedInputs,
  runStatus,
  toolExpansion,
  resetScrollKey,
  onOpenSession,
  openSessionDisabled = false,
  onToolOpenChange,
}: ChatTimelineProps) {
  const [showJumpToBottom, setShowJumpToBottom] = useState(false);
  const chatRef = useRef<HTMLElement | null>(null);
  const pinnedRef = useRef(true);

  const scrollToBottom = useCallback((behavior: ScrollBehavior = 'auto') => {
    const el = chatRef.current;
    if (!el) return;
    el.scrollTo({ top: el.scrollHeight, behavior });
    pinnedRef.current = true;
    setShowJumpToBottom(false);
  }, []);

  const handleScroll = useCallback(() => {
    const el = chatRef.current;
    if (!el) return;
    const distance = el.scrollHeight - el.scrollTop - el.clientHeight;
    const pinned = distance < STICKY_THRESHOLD_PX;
    pinnedRef.current = pinned;
    setShowJumpToBottom(!pinned);
  }, []);

  useEffect(() => {
    pinnedRef.current = true;
    setShowJumpToBottom(false);
    const el = chatRef.current;
    if (el) {
      el.scrollTop = el.scrollHeight;
    }
  }, [resetScrollKey]);

  useEffect(() => {
    if (pinnedRef.current) {
      const el = chatRef.current;
      if (el) {
        el.scrollTop = el.scrollHeight;
      }
    }
  }, [items, queuedInputs, runStatus]);

  let lastAssistantIndex = -1;
  for (let i = items.length - 1; i >= 0; i--) {
    if (items[i].kind === 'assistant') {
      lastAssistantIndex = i;
      break;
    }
  }

  return (
    <div className="chat-wrap">
      <main ref={chatRef} className="chat-scroll" onScroll={handleScroll}>
        <div className="chat-column">
          {items.map((item, idx) => {
            switch (item.kind) {
              case 'user':
                return (
                  <div key={item.id} className="turn-user">
                    <div className="msg-user-bubble">{item.text}</div>
                    <div className="msg-actions">
                      <CopyButton text={item.text} />
                    </div>
                  </div>
                );
              case 'thinking':
                return <ThinkingCard key={item.id} item={item} />;
              case 'assistant': {
                const isLatest = idx === lastAssistantIndex && !item.streaming;
                return (
                  <div key={item.id} className="turn-assistant">
                    <div className={`msg-assistant${item.streaming ? ' streaming' : ''}`}>
                      <MarkdownView content={item.text} />
                    </div>
                    {!item.streaming && (
                      <div className={`msg-actions${isLatest ? ' always-visible' : ''}`}>
                        <CopyButton text={item.text} />
                      </div>
                    )}
                  </div>
                );
              }
              case 'tool':
                return (
                  <ToolCard
                    key={item.id}
                    item={item}
                    open={toolIsExpanded(toolExpansion, item.id)}
                    onOpenChange={onToolOpenChange}
                  />
                );
              case 'compaction':
                return <CompactionCard key={item.id} item={item} />;
              case 'notification':
                return (
                  <SubagentResultCard
                    key={item.id}
                    item={item}
                    onOpenChild={onOpenSession}
                    disabled={openSessionDisabled}
                  />
                );
              case 'error':
                return (
                  <div key={item.id} className="alert msg-error" role="alert">
                    {item.text}
                  </div>
                );
              case 'notice':
                return (
                  <div key={item.id} className="system-notice" role="status">
                    <span className="system-notice-label">
                      {item.variant === 'canceled' ? 'Canceled' : 'Compaction instructions'}
                    </span>
                    {item.text && <span className="system-notice-text">{item.text}</span>}
                  </div>
                );
            }
          })}
          {queuedInputs.map((input) => (
            <div key={input.id} className="turn-user queued-turn" aria-label="Queued input">
              <div className="msg-user-bubble queued-bubble">
                {input.kind === 'compact' && <span className="tag queued-kind">Compact</span>}
                <span>{input.text || (input.kind === 'compact' ? '/compact' : '')}</span>
              </div>
              <span className="queued-label" role="status">
                Queued
              </span>
            </div>
          ))}
        </div>
      </main>

      {showJumpToBottom && (
        <button
          type="button"
          className="icon-btn jump-latest-btn"
          onClick={() => scrollToBottom('smooth')}
          title="Jump to latest"
          aria-label="Jump to latest"
        >
          <ArrowDown size={15} />
        </button>
      )}
    </div>
  );
}
