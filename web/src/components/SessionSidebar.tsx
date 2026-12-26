import { memo, useEffect, useRef, useState, type PointerEvent as ReactPointerEvent } from 'react';
import { Monitor, Moon, PanelLeftClose, Pencil, Plus, Sun, Trash2 } from 'lucide-react';
import { MAX_SIDEBAR_WIDTH, MIN_SIDEBAR_WIDTH } from '../state/storage';
import type { SessionSummary, ThemeMode } from '../state/types';

export interface SidebarLayoutProps {
  open: boolean;
  width: number;
  onWidthChange: (width: number) => void;
  onClose: () => void;
}

export interface SidebarSessionsProps {
  items: SessionSummary[];
  activeId: string | null;
  disabled: boolean;
  onSelect: (id: string) => void;
  onCreate: () => void;
  onRename: (id: string, title: string) => Promise<void>;
  onDelete: (id: string) => void;
}

export interface SidebarEnvProps {
  workdir: string;
  tools: string[];
}

export interface SidebarThemeProps {
  mode: ThemeMode;
  onCycle: () => void;
}

interface SessionSidebarProps {
  layout: SidebarLayoutProps;
  sessions: SidebarSessionsProps;
  env: SidebarEnvProps;
  theme: SidebarThemeProps;
}

function clampWidth(w: number): number {
  return Math.max(MIN_SIDEBAR_WIDTH, Math.min(MAX_SIDEBAR_WIDTH, Math.round(w)));
}

function shortenPath(p: string): string {
  const parts = p.split('/').filter(Boolean);
  if (parts.length <= 2) return p;
  return `…/${parts.slice(-2).join('/')}`;
}

export const SessionSidebar = memo(function SessionSidebar({
  layout,
  sessions,
  env,
  theme,
}: SessionSidebarProps) {
  const [editingId, setEditingId] = useState<string | null>(null);
  const [editingTitle, setEditingTitle] = useState('');
  const [dragging, setDragging] = useState(false);

  const editInputRef = useRef<HTMLInputElement | null>(null);
  const dragStartRef = useRef<{ x: number; startWidth: number } | null>(null);
  const onWidthChangeRef = useRef(layout.onWidthChange);
  onWidthChangeRef.current = layout.onWidthChange;

  useEffect(() => {
    if (editingId && editInputRef.current) {
      editInputRef.current.focus();
      editInputRef.current.select();
    }
  }, [editingId]);

  useEffect(() => {
    if (!dragging) return;

    const handleMove = (e: PointerEvent) => {
      const start = dragStartRef.current;
      if (!start) return;
      onWidthChangeRef.current(clampWidth(start.startWidth + (e.clientX - start.x)));
    };

    const handleUp = () => {
      dragStartRef.current = null;
      setDragging(false);
    };

    document.body.style.userSelect = 'none';
    document.body.style.cursor = 'col-resize';
    window.addEventListener('pointermove', handleMove);
    window.addEventListener('pointerup', handleUp);
    window.addEventListener('pointercancel', handleUp);
    return () => {
      document.body.style.userSelect = '';
      document.body.style.cursor = '';
      window.removeEventListener('pointermove', handleMove);
      window.removeEventListener('pointerup', handleUp);
      window.removeEventListener('pointercancel', handleUp);
    };
  }, [dragging]);

  if (!layout.open) return null;

  const beginRename = (sess: SessionSummary) => {
    if (sessions.disabled) return;
    setEditingId(sess.id);
    setEditingTitle(sess.title || 'New session');
  };

  const commitRename = async (sess: SessionSummary) => {
    const trimmed = editingTitle.trim();
    setEditingId(null);
    if (!trimmed || trimmed === (sess.title || '')) return;
    await sessions.onRename(sess.id, trimmed);
  };

  const handleResizeStart = (e: ReactPointerEvent<HTMLDivElement>) => {
    e.preventDefault();
    dragStartRef.current = { x: e.clientX, startWidth: layout.width };
    setDragging(true);
  };

  const ThemeIcon = theme.mode === 'light' ? Sun : theme.mode === 'dark' ? Moon : Monitor;
  const themeLabel =
    theme.mode === 'light' ? 'Light' : theme.mode === 'dark' ? 'Dark' : 'System';

  return (
    <>
      <div className="sidebar-backdrop" onClick={layout.onClose} aria-hidden="true" />
      <aside className="session-sidebar" style={{ width: `${layout.width}px` }}>
        <div className="sidebar-top">
          <span className="sidebar-brand">goru</span>
          <button
            type="button"
            className="ghost-icon-btn"
            onClick={layout.onClose}
            title="Hide sidebar (Ctrl+B)"
            aria-label="Hide sidebar"
          >
            <PanelLeftClose size={16} />
          </button>
        </div>

        <div className="sidebar-primary-action">
          <button
            type="button"
            className="sidebar-new-row"
            onClick={sessions.onCreate}
            disabled={sessions.disabled}
          >
            <Plus size={16} />
            <span>New chat</span>
          </button>
        </div>

        <div className="sidebar-section-label">Recent</div>

        <div className="session-list">
          {sessions.items.length === 0 ? (
            <div className="session-empty">No saved sessions</div>
          ) : (
            sessions.items.map((sess) => {
              const active = sess.id === sessions.activeId;
              const isEditing = sess.id === editingId;
              const displayTitle = sess.title || 'New session';
              const selectSession = () => {
                if (!sessions.disabled && !active && !isEditing) {
                  sessions.onSelect(sess.id);
                }
              };
              return (
                <div
                  key={sess.id}
                  className={`session-item${active ? ' active' : ''}${sessions.disabled ? ' disabled' : ''}`}
                  role="button"
                  tabIndex={isEditing ? -1 : 0}
                  aria-current={active ? 'true' : undefined}
                  aria-disabled={sessions.disabled || undefined}
                  onClick={selectSession}
                  onKeyDown={(e) => {
                    if (e.target !== e.currentTarget) return;
                    if (e.key === 'Enter' || e.key === ' ') {
                      e.preventDefault();
                      selectSession();
                    }
                  }}
                >
                  {isEditing ? (
                    <input
                      ref={editInputRef}
                      type="text"
                      className="session-rename-input"
                      value={editingTitle}
                      onClick={(e) => e.stopPropagation()}
                      onChange={(e) => setEditingTitle(e.target.value)}
                      onBlur={() => {
                        void commitRename(sess);
                      }}
                      onKeyDown={(e) => {
                        if (e.nativeEvent.isComposing || e.keyCode === 229) return;
                        if (e.key === 'Enter') {
                          e.preventDefault();
                          void commitRename(sess);
                        } else if (e.key === 'Escape') {
                          e.preventDefault();
                          setEditingId(null);
                        }
                      }}
                      aria-label="Rename session"
                    />
                  ) : (
                    <>
                      <span
                        className="session-title"
                        title={displayTitle}
                        onDoubleClick={(e) => {
                          e.stopPropagation();
                          beginRename(sess);
                        }}
                      >
                        {displayTitle}
                      </span>
                      <div className="session-item-actions">
                        <button
                          type="button"
                          className="session-action-btn"
                          title="Rename session"
                          aria-label="Rename session"
                          disabled={sessions.disabled}
                          onClick={(e) => {
                            e.stopPropagation();
                            beginRename(sess);
                          }}
                        >
                          <Pencil size={13} />
                        </button>
                        <button
                          type="button"
                          className="session-action-btn danger"
                          title="Delete session"
                          aria-label="Delete session"
                          disabled={sessions.disabled}
                          onClick={(e) => {
                            e.stopPropagation();
                            if (!sessions.disabled) {
                              sessions.onDelete(sess.id);
                            }
                          }}
                        >
                          <Trash2 size={13} />
                        </button>
                      </div>
                    </>
                  )}
                </div>
              );
            })
          )}
        </div>

        <div className="sidebar-footer">
          {env.workdir && (
            <div className="sidebar-env">
              <span className="sidebar-workdir" title={env.workdir}>
                {shortenPath(env.workdir)}
              </span>
              {env.tools.length > 0 && (
                <span
                  className="sidebar-tools-pill"
                  title={`Active tools: ${env.tools.join(', ')}`}
                >
                  {env.tools.length} tools
                </span>
              )}
            </div>
          )}

          <button
            type="button"
            className="sidebar-theme-btn"
            onClick={theme.onCycle}
            title={`Theme: ${themeLabel} (click to cycle System / Light / Dark)`}
          >
            <ThemeIcon size={15} />
            <span>Theme</span>
            <span className="sidebar-theme-mode">{themeLabel}</span>
          </button>
        </div>

        <div
          role="separator"
          aria-orientation="vertical"
          aria-label="Resize sidebar"
          className={`sidebar-resize-handle${dragging ? ' dragging' : ''}`}
          onPointerDown={handleResizeStart}
        />
      </aside>
    </>
  );
});
