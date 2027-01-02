import {
  memo,
  useEffect,
  useMemo,
  useRef,
  useState,
  type PointerEvent as ReactPointerEvent,
} from 'react';
import {
  ChevronRight,
  Monitor,
  Moon,
  PanelLeftClose,
  Pencil,
  Plus,
  Settings,
  Sun,
  Trash2,
} from 'lucide-react';
import { SessionStatusBadge } from './SessionStatusBadge';
import { MAX_SIDEBAR_WIDTH, MIN_SIDEBAR_WIDTH } from '../state/storage';
import { ancestorIds, buildSessionTree, visibleSessionNodes } from '../state/sessionTree';
import type { SessionSummary, ThemeMode } from '../state/types';
import { renameCommit } from '../state/workspace';

interface SidebarLayoutProps {
  open: boolean;
  width: number;
  onWidthChange: (width: number) => void;
  onClose: () => void;
}

interface SidebarSessionsProps {
  items: SessionSummary[];
  activeId: string | null;
  disabled: boolean;
  onSelect: (id: string) => void;
  onCreate: () => void;
  onRename: (id: string, title: string) => Promise<void>;
  onDelete: (id: string) => void;
}

interface SidebarEnvProps {
  workdir: string;
  tools: string[];
}

interface SidebarThemeProps {
  mode: ThemeMode;
  onCycle: () => void;
}

interface SessionSidebarProps {
  layout: SidebarLayoutProps;
  sessions: SidebarSessionsProps;
  env: SidebarEnvProps;
  theme: SidebarThemeProps;
  onOpenSettings: () => void;
}

const NEW_SESSION_TITLE = 'New session';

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
  onOpenSettings,
}: SessionSidebarProps) {
  const [editingId, setEditingId] = useState<string | null>(null);
  const [editingTitle, setEditingTitle] = useState('');
  const [dragging, setDragging] = useState(false);
  const [collapsed, setCollapsed] = useState<Set<string>>(() => new Set());

  const editInputRef = useRef<HTMLInputElement | null>(null);
  const revealedBranchRef = useRef('');
  const editingIdRef = useRef<string | null>(null);
  const refocusAfterRenameRef = useRef<string | null>(null);
  const [titleButtons] = useState(() => new Map<string, HTMLButtonElement>());
  const dragStartRef = useRef<{ x: number; startWidth: number } | null>(null);
  const onWidthChangeRef = useRef(layout.onWidthChange);
  onWidthChangeRef.current = layout.onWidthChange;

  const tree = useMemo(() => buildSessionTree(sessions.items), [sessions.items]);
  const visibleNodes = useMemo(
    () => visibleSessionNodes(tree, collapsed),
    [tree, collapsed],
  );

  useEffect(() => {
    if (!sessions.activeId) {
      revealedBranchRef.current = '';
      return;
    }
    const ancestors = ancestorIds(tree, sessions.activeId);
    const branchKey = `${sessions.activeId}\u0000${ancestors.join(',')}`;
    if (revealedBranchRef.current === branchKey) return;
    revealedBranchRef.current = branchKey;
    setCollapsed((prev) => {
      if (!ancestors.some((id) => prev.has(id))) return prev;
      const next = new Set(prev);
      for (const id of ancestors) next.delete(id);
      return next;
    });
  }, [sessions.activeId, tree]);

  useEffect(() => {
    if (editingId) {
      editInputRef.current?.focus();
      editInputRef.current?.select();
      return;
    }
    const refocusId = refocusAfterRenameRef.current;
    if (!refocusId) return;
    refocusAfterRenameRef.current = null;
    titleButtons.get(refocusId)?.focus();
  }, [editingId, titleButtons]);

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
    editingIdRef.current = sess.id;
    setEditingId(sess.id);
    setEditingTitle(sess.title ?? '');
  };

  const finishRename = (refocusTitle: boolean) => {
    refocusAfterRenameRef.current = refocusTitle ? editingIdRef.current : null;
    editingIdRef.current = null;
    setEditingId(null);
  };

  const commitRename = async (sess: SessionSummary, refocusTitle: boolean) => {
    const outcome = renameCommit(editingIdRef.current, editingTitle, sess);
    if (outcome.status === 'ignored') return;
    finishRename(refocusTitle);
    if (outcome.status === 'committed') await sessions.onRename(sess.id, outcome.title);
  };

  const toggleCollapsed = (id: string) => {
    setCollapsed((prev) => {
      const next = new Set(prev);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });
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
            className="icon-btn ghost-icon-btn"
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
            className="row-btn sidebar-new-row"
            onClick={sessions.onCreate}
            disabled={sessions.disabled}
          >
            <Plus size={16} />
            <span>New chat</span>
          </button>
        </div>

        <div className="sidebar-section-label">Recent</div>

        <div className="session-list">
          {visibleNodes.length === 0 ? (
            <div className="session-empty">No saved sessions</div>
          ) : (
            visibleNodes.map((node) => {
              const sess = node.session;
              const active = sess.id === sessions.activeId;
              const isEditing = sess.id === editingId;
              const displayTitle = sess.title || NEW_SESSION_TITLE;
              const hasChildren = node.children.length > 0;
              const expanded = !collapsed.has(sess.id);
              const toggleLabel = `${expanded ? 'Collapse' : 'Expand'} child sessions for ${displayTitle}`;
              return (
                <div
                  key={sess.id}
                  className="session-tree-row"
                  style={{ paddingLeft: `${node.depth * 14}px` }}
                >
                  {node.depth > 0 && <span className="session-tree-rail" aria-hidden="true" />}
                  <div
                    className={`session-item${active ? ' active' : ''}${sessions.disabled ? ' disabled' : ''}`}
                  >
                    {hasChildren ? (
                      <button
                        type="button"
                        className={`session-expand-btn${expanded ? ' open' : ''}`}
                        aria-expanded={expanded}
                        aria-label={toggleLabel}
                        title={toggleLabel}
                        onClick={() => toggleCollapsed(sess.id)}
                      >
                        <ChevronRight size={13} aria-hidden="true" />
                      </button>
                    ) : (
                      <span className="session-expand-spacer" aria-hidden="true" />
                    )}
                    {isEditing ? (
                      <input
                        ref={editInputRef}
                        type="text"
                        className="session-rename-input"
                        value={editingTitle}
                        placeholder={NEW_SESSION_TITLE}
                        onChange={(e) => setEditingTitle(e.target.value)}
                        onBlur={() => {
                          void commitRename(sess, false);
                        }}
                        onKeyDown={(e) => {
                          if (e.nativeEvent.isComposing || e.keyCode === 229) return;
                          if (e.key === 'Enter') {
                            e.preventDefault();
                            void commitRename(sess, true);
                          } else if (e.key === 'Escape') {
                            e.preventDefault();
                            e.stopPropagation();
                            finishRename(true);
                          }
                        }}
                        aria-label="Rename session"
                      />
                    ) : (
                      <>
                        <button
                          ref={(el) => {
                            if (el) {
                              titleButtons.set(sess.id, el);
                            } else {
                              titleButtons.delete(sess.id);
                            }
                          }}
                          type="button"
                          className="row-btn session-title-btn"
                          title={displayTitle}
                          aria-current={active ? 'true' : undefined}
                          disabled={sessions.disabled}
                          onClick={() => {
                            if (!active) {
                              sessions.onSelect(sess.id);
                            }
                          }}
                          onDoubleClick={() => beginRename(sess)}
                        >
                          <span className="session-title ellipsis">{displayTitle}</span>
                          {sess.agent && (
                            <span className="session-agent-tag" title={`Agent: ${sess.agent}`}>
                              {sess.agent}
                            </span>
                          )}
                        </button>
                        <SessionStatusBadge status={node.status} showLabel={node.status !== 'idle'} />
                        <div className="session-item-actions">
                          <button
                            type="button"
                            className="session-action-btn"
                            title="Rename session"
                            aria-label="Rename session"
                            disabled={sessions.disabled}
                            onClick={() => beginRename(sess)}
                          >
                            <Pencil size={13} />
                          </button>
                          <button
                            type="button"
                            className="session-action-btn danger"
                            title="Delete session"
                            aria-label="Delete session"
                            disabled={sessions.disabled}
                            onClick={() => sessions.onDelete(sess.id)}
                          >
                            <Trash2 size={13} />
                          </button>
                        </div>
                      </>
                    )}
                  </div>
                </div>
              );
            })
          )}
        </div>

        <div className="sidebar-footer">
          {env.workdir && (
            <div className="sidebar-env">
              <span className="sidebar-workdir ellipsis" title={env.workdir}>
                {shortenPath(env.workdir)}
              </span>
              {env.tools.length > 0 && (
                <span
                  className="tag sidebar-tools-pill"
                  title={`Active tools: ${env.tools.join(', ')}`}
                >
                  {env.tools.length} tools
                </span>
              )}
            </div>
          )}

          <button
            type="button"
            className="row-btn sidebar-settings-btn"
            onClick={onOpenSettings}
            title="Settings"
            aria-label="Settings"
          >
            <Settings size={15} />
            <span>Settings</span>
          </button>

          <button
            type="button"
            className="row-btn sidebar-theme-btn"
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
