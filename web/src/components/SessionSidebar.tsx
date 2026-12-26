import { Plus, Trash2 } from 'lucide-react';
import type { SessionSummary } from '../types';

interface SessionSidebarProps {
  open: boolean;
  sessions: SessionSummary[];
  activeId: string | null;
  disabled: boolean;
  onSelect: (id: string) => void;
  onCreate: () => void;
  onDelete: (id: string) => void;
}

function formatRelativeTime(iso: string): string {
  const ts = Date.parse(iso);
  if (!Number.isFinite(ts)) return '';
  const diffSec = Math.max(0, Math.floor((Date.now() - ts) / 1000));
  if (diffSec < 60) return 'just now';
  const diffMin = Math.floor(diffSec / 60);
  if (diffMin < 60) return `${diffMin}m ago`;
  const diffHr = Math.floor(diffMin / 60);
  if (diffHr < 24) return `${diffHr}h ago`;
  const diffDay = Math.floor(diffHr / 24);
  if (diffDay < 30) return `${diffDay}d ago`;
  return new Date(ts).toLocaleDateString();
}

export function SessionSidebar({
  open,
  sessions,
  activeId,
  disabled,
  onSelect,
  onCreate,
  onDelete,
}: SessionSidebarProps) {
  if (!open) return null;

  return (
    <aside className="session-sidebar">
      <div className="sidebar-header">
        <span>Sessions</span>
        <button
          type="button"
          className="icon-btn sidebar-new-btn"
          onClick={onCreate}
          disabled={disabled}
          title="New Session"
        >
          <Plus size={14} />
          <span>New</span>
        </button>
      </div>
      <div className="session-list">
        {sessions.length === 0 ? (
          <div className="session-empty">No saved sessions</div>
        ) : (
          sessions.map((sess) => {
            const active = sess.id === activeId;
            return (
              <div
                key={sess.id}
                className={`session-item${active ? ' active' : ''}${disabled ? ' disabled' : ''}`}
                onClick={() => {
                  if (!disabled && !active) {
                    onSelect(sess.id);
                  }
                }}
              >
                <div className="session-item-main">
                  <div className="session-title" title={sess.title || 'New session'}>
                    {sess.title || 'New session'}
                  </div>
                  <div className="session-meta">
                    <span>{sess.message_count} msgs</span>
                    <span>·</span>
                    <span>{formatRelativeTime(sess.updated_at || sess.created_at)}</span>
                  </div>
                </div>
                <button
                  type="button"
                  className="session-del-btn"
                  title="Delete session"
                  disabled={disabled}
                  onClick={(e) => {
                    e.stopPropagation();
                    if (!disabled) {
                      onDelete(sess.id);
                    }
                  }}
                >
                  <Trash2 size={13} />
                </button>
              </div>
            );
          })
        )}
      </div>
    </aside>
  );
}
