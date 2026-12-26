import {
  useCallback,
  useEffect,
  useRef,
  useState,
  type FormEvent,
  type KeyboardEvent,
} from 'react';
import { ArrowDown, ChevronsDownUp, ChevronsUpDown, PanelLeft, RefreshCw } from 'lucide-react';
import {
  cancelSession,
  createSession,
  deleteSession,
  fetchConfig,
  getSession,
  listSessions,
  patchSession,
  streamChat,
} from './api';
import { MarkdownView } from './components/MarkdownView';
import { SessionSidebar } from './components/SessionSidebar';
import { StatusBar } from './components/StatusBar';
import { ThinkingCard } from './components/ThinkingCard';
import { ToolCard } from './components/ToolCard';
import { messagesToTimeline } from './sessionRestore';
import type {
  AgentEvent,
  Config,
  RunStatus,
  SessionSummary,
  TimelineItem,
} from './types';

const STICKY_THRESHOLD_PX = 48;
const MAX_LIVE_TOOL_OUTPUT = 50 * 1024;
const LAST_SESSION_KEY = 'goru.lastSessionId';

let nextItemSeq = 1;
function makeId(prefix: string): string {
  return `${prefix}-${nextItemSeq++}`;
}

function readHashSessionId(): string | null {
  const m = window.location.hash.match(/^#session=([a-f0-9]+)$/);
  return m ? m[1] : null;
}

function persistActiveSessionId(id: string | null) {
  if (id) {
    window.history.replaceState(null, '', `#session=${id}`);
    try {
      localStorage.setItem(LAST_SESSION_KEY, id);
    } catch {
      // Ignore storage quota/access errors.
    }
  } else {
    window.history.replaceState(null, '', window.location.pathname + window.location.search);
    try {
      localStorage.removeItem(LAST_SESSION_KEY);
    } catch {
      // Ignore storage errors.
    }
  }
}

export default function App() {
  const [config, setConfig] = useState<Config | null>(null);
  const [sessions, setSessions] = useState<SessionSummary[]>([]);
  const [sessionId, setSessionId] = useState<string | null>(null);
  const [sessionModel, setSessionModel] = useState<string>('');
  const [sidebarOpen, setSidebarOpen] = useState<boolean>(true);
  const [refreshingModels, setRefreshingModels] = useState<boolean>(false);
  const [items, setItems] = useState<TimelineItem[]>([]);
  const [input, setInput] = useState('');
  const [streaming, setStreaming] = useState(false);
  const [runStatus, setRunStatus] = useState<RunStatus | null>(null);
  const [globalExpand, setGlobalExpand] = useState({ version: 0, open: false });
  const [showJumpToBottom, setShowJumpToBottom] = useState(false);

  const chatRef = useRef<HTMLElement | null>(null);
  const textareaRef = useRef<HTMLTextAreaElement | null>(null);
  const pinnedRef = useRef(true);
  const sessionIdRef = useRef<string | null>(null);
  const streamingRef = useRef(false);

  // Active streaming item IDs for the current run turn.
  const activeThinkingIdRef = useRef<string | null>(null);
  const activeAssistantIdRef = useRef<string | null>(null);
  const toolItemIdByCallIdRef = useRef<Map<string, string>>(new Map());

  sessionIdRef.current = sessionId;
  streamingRef.current = streaming;

  const hasToolItems = items.some((it) => it.kind === 'tool');
  const modelOptions = config?.models ?? [];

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
    if (pinnedRef.current) {
      const el = chatRef.current;
      if (el) {
        el.scrollTop = el.scrollHeight;
      }
    }
  }, [items, runStatus]);

  const resetViewRefs = useCallback(() => {
    setRunStatus(null);
    setGlobalExpand({ version: 0, open: false });
    activeThinkingIdRef.current = null;
    activeAssistantIdRef.current = null;
    toolItemIdByCallIdRef.current.clear();
    pinnedRef.current = true;
    setShowJumpToBottom(false);
  }, []);

  const refreshSessions = useCallback(async () => {
    try {
      const list = await listSessions();
      setSessions(list);
      return list;
    } catch {
      return null;
    }
  }, []);

  const openSession = useCallback(
    async (id: string) => {
      const detail = await getSession(id);
      setSessionId(detail.id);
      setSessionModel(detail.model || '');
      persistActiveSessionId(detail.id);
      setItems(messagesToTimeline(detail.messages || []));
      resetViewRefs();
      textareaRef.current?.focus();
    },
    [resetViewRefs],
  );

  const startNewSession = useCallback(
    async (preferredModel?: string) => {
      const created = await createSession(preferredModel);
      setSessionId(created.id);
      setSessionModel(created.model || preferredModel || '');
      persistActiveSessionId(created.id);
      setItems([]);
      resetViewRefs();
      await refreshSessions();
      textareaRef.current?.focus();
    },
    [refreshSessions, resetViewRefs],
  );

  const handleDeleteSession = useCallback(
    async (id: string) => {
      await deleteSession(id);
      const list = (await refreshSessions()) ?? [];
      if (sessionIdRef.current === id) {
        if (list.length > 0) {
          await openSession(list[0].id);
        } else {
          await startNewSession();
        }
      }
    },
    [openSession, refreshSessions, startNewSession],
  );

  const handleRefreshModels = useCallback(async () => {
    setRefreshingModels(true);
    try {
      const cfg = await fetchConfig(true);
      setConfig(cfg);
    } catch (err) {
      const message = err instanceof Error ? err.message : String(err);
      setItems((prev) => [...prev, { id: makeId('err'), kind: 'error', text: message }]);
    } finally {
      setRefreshingModels(false);
    }
  }, []);

  const handleModelChange = useCallback(
    async (nextModel: string) => {
      setSessionModel(nextModel);
      const sid = sessionIdRef.current;
      if (!sid) return;
      try {
        await patchSession(sid, { model: nextModel });
        await refreshSessions();
      } catch (err) {
        const message = err instanceof Error ? err.message : String(err);
        setItems((prev) => [...prev, { id: makeId('err'), kind: 'error', text: message }]);
      }
    },
    [refreshSessions],
  );

  useEffect(() => {
    (async () => {
      let loadedCfg: Config | null = null;
      try {
        loadedCfg = await fetchConfig();
        setConfig(loadedCfg);
      } catch (err) {
        const message = err instanceof Error ? err.message : String(err);
        setItems([{ id: makeId('err'), kind: 'error', text: message }]);
      }

      try {
        const list = await listSessions();
        setSessions(list);

        const hashId = readHashSessionId();
        let storedId: string | null = null;
        try {
          storedId = localStorage.getItem(LAST_SESSION_KEY);
        } catch {
          storedId = null;
        }
        const preferred =
          (hashId && list.some((s) => s.id === hashId) ? hashId : null) ||
          (storedId && list.some((s) => s.id === storedId) ? storedId : null) ||
          (list.length > 0 ? list[0].id : null);

        if (preferred) {
          await openSession(preferred);
        } else {
          await startNewSession(loadedCfg?.default_model || loadedCfg?.model || undefined);
        }
      } catch (err) {
        const message = err instanceof Error ? err.message : String(err);
        setItems((prev) => [...prev, { id: makeId('err'), kind: 'error', text: message }]);
      }
    })();
  }, [openSession, startNewSession]);

  const toggleAllTools = useCallback(() => {
    setGlobalExpand((prev) => ({
      version: prev.version + 1,
      open: !prev.open,
    }));
  }, []);

  const handleCancel = useCallback(async () => {
    const sid = sessionIdRef.current;
    if (!sid || !streamingRef.current) return;
    try {
      await cancelSession(sid);
    } catch {
      // Ignore cancel transport error; SSE stream teardown will report completion.
    }
  }, []);

  useEffect(() => {
    const onKeyDown = (e: globalThis.KeyboardEvent) => {
      if (e.key === 'Escape' && streamingRef.current) {
        e.preventDefault();
        void handleCancel();
        return;
      }
      if ((e.ctrlKey || e.metaKey) && !e.shiftKey && !e.altKey && e.key.toLowerCase() === 'o') {
        e.preventDefault();
        toggleAllTools();
      }
    };
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, [handleCancel, toggleAllTools]);

  const finalizeActiveStreamBlocks = useCallback((now: number) => {
    const thinkingId = activeThinkingIdRef.current;
    const assistantId = activeAssistantIdRef.current;
    activeThinkingIdRef.current = null;
    activeAssistantIdRef.current = null;

    if (!thinkingId && !assistantId) return;

    setItems((prev) =>
      prev.map((it) => {
        if (it.kind === 'thinking' && it.id === thinkingId && it.active) {
          return { ...it, active: false, endedAt: now };
        }
        if (it.kind === 'assistant' && it.id === assistantId && it.streaming) {
          return { ...it, streaming: false };
        }
        return it;
      }),
    );
  }, []);

  const handleEvent = useCallback(
    (ev: AgentEvent) => {
      const now = Date.now();
      switch (ev.type) {
        case 'step_start': {
          finalizeActiveStreamBlocks(now);
          setRunStatus((prev) => ({
            step: ev.step ?? (prev ? prev.step + 1 : 1),
            maxSteps: ev.max_steps ?? prev?.maxSteps ?? config?.max_steps ?? 0,
            phase: 'model',
            startedAt: prev?.startedAt ?? now,
          }));
          break;
        }
        case 'reasoning_delta': {
          const chunk = ev.text || '';
          if (!chunk) break;
          const existingId = activeThinkingIdRef.current;
          if (!existingId) {
            const id = makeId('think');
            activeThinkingIdRef.current = id;
            setItems((prev) => [
              ...prev,
              { id, kind: 'thinking', text: chunk, active: true, startedAt: now },
            ]);
          } else {
            setItems((prev) =>
              prev.map((it) =>
                it.kind === 'thinking' && it.id === existingId
                  ? { ...it, text: it.text + chunk }
                  : it,
              ),
            );
          }
          break;
        }
        case 'assistant_delta': {
          const chunk = ev.text || '';
          if (!chunk) break;
          const thinkingId = activeThinkingIdRef.current;
          if (thinkingId) {
            activeThinkingIdRef.current = null;
          }
          const existingId = activeAssistantIdRef.current;
          if (!existingId) {
            const id = makeId('asst');
            activeAssistantIdRef.current = id;
            setItems((prev) => {
              const next = thinkingId
                ? prev.map((it) =>
                    it.kind === 'thinking' && it.id === thinkingId && it.active
                      ? { ...it, active: false, endedAt: now }
                      : it,
                  )
                : prev;
              return [...next, { id, kind: 'assistant', text: chunk, streaming: true }];
            });
          } else {
            setItems((prev) =>
              prev.map((it) => {
                if (it.kind === 'thinking' && it.id === thinkingId && it.active) {
                  return { ...it, active: false, endedAt: now };
                }
                if (it.kind === 'assistant' && it.id === existingId) {
                  return { ...it, text: it.text + chunk };
                }
                return it;
              }),
            );
          }
          break;
        }
        case 'tool_call': {
          finalizeActiveStreamBlocks(now);
          const callId = ev.tool_call_id || makeId('call');
          const toolName = ev.tool_name || 'tool';
          const itemId = makeId('tool');
          toolItemIdByCallIdRef.current.set(callId, itemId);
          setItems((prev) => [
            ...prev,
            {
              id: itemId,
              kind: 'tool',
              toolCallId: callId,
              toolName,
              arguments: ev.arguments || '{}',
              output: '',
              status: 'running',
              startedAt: now,
            },
          ]);
          setRunStatus((prev) => ({
            step: prev?.step ?? 1,
            maxSteps: prev?.maxSteps ?? config?.max_steps ?? 0,
            phase: 'tool',
            toolName,
            startedAt: prev?.startedAt ?? now,
          }));
          break;
        }
        case 'tool_output_delta': {
          const callId = ev.tool_call_id;
          const chunk = ev.output || '';
          if (!callId || !chunk) break;
          const itemId = toolItemIdByCallIdRef.current.get(callId);
          if (!itemId) break;
          setItems((prev) =>
            prev.map((it) => {
              if (it.kind !== 'tool' || it.id !== itemId) return it;
              const combined = it.output + chunk;
              const capped =
                combined.length > MAX_LIVE_TOOL_OUTPUT
                  ? combined.slice(combined.length - MAX_LIVE_TOOL_OUTPUT)
                  : combined;
              return { ...it, output: capped };
            }),
          );
          break;
        }
        case 'tool_result': {
          const callId = ev.tool_call_id;
          if (!callId) break;
          const itemId = toolItemIdByCallIdRef.current.get(callId);
          if (!itemId) break;
          setItems((prev) =>
            prev.map((it) =>
              it.kind === 'tool' && it.id === itemId
                ? {
                    ...it,
                    status: ev.is_error ? 'error' : 'ok',
                    output: ev.output ?? '',
                    durationMs: ev.duration_ms,
                  }
                : it,
            ),
          );
          break;
        }
        case 'error': {
          finalizeActiveStreamBlocks(now);
          setItems((prev) => [
            ...prev,
            { id: makeId('err'), kind: 'error', text: ev.error || 'Unknown error' },
          ]);
          break;
        }
        case 'done': {
          finalizeActiveStreamBlocks(now);
          break;
        }
      }
    },
    [config?.max_steps, finalizeActiveStreamBlocks],
  );

  const sendMessage = async (text: string) => {
    let sid = sessionIdRef.current;
    if (!sid) {
      const created = await createSession(sessionModel || undefined);
      sid = created.id;
      setSessionId(sid);
      setSessionModel(created.model || sessionModel);
      persistActiveSessionId(sid);
    }

    pinnedRef.current = true;
    setShowJumpToBottom(false);
    setItems((prev) => [...prev, { id: makeId('user'), kind: 'user', text }]);
    setStreaming(true);
    setRunStatus({
      step: 1,
      maxSteps: config?.max_steps ?? 0,
      phase: 'model',
      startedAt: Date.now(),
    });

    try {
      await streamChat(sid, text, handleEvent);
    } catch (err) {
      finalizeActiveStreamBlocks(Date.now());
      const message = err instanceof Error ? err.message : String(err);
      setItems((prev) => [...prev, { id: makeId('err'), kind: 'error', text: message }]);
    } finally {
      finalizeActiveStreamBlocks(Date.now());
      setStreaming(false);
      setRunStatus(null);
      await refreshSessions();
      window.setTimeout(() => textareaRef.current?.focus(), 0);
    }
  };

  const handleSubmit = (e: FormEvent) => {
    e.preventDefault();
    if (streaming) return;
    const text = input.trim();
    if (!text) return;
    setInput('');
    if (textareaRef.current) {
      textareaRef.current.style.height = 'auto';
    }
    void sendMessage(text);
  };

  const handleInputKeyDown = (e: KeyboardEvent<HTMLTextAreaElement>) => {
    if (e.key === 'Enter' && !e.shiftKey) {
      e.preventDefault();
      if (!streaming) {
        const text = input.trim();
        if (!text) return;
        setInput('');
        e.currentTarget.style.height = 'auto';
        void sendMessage(text);
      }
    }
  };

  const activeModelValue = sessionModel || config?.default_model || config?.model || '';
  const activeModelInOptions = modelOptions.some((m) => m.id === activeModelValue);

  return (
    <div className="app">
      <header>
        <div className="brand">
          <button
            type="button"
            className="icon-btn"
            onClick={() => setSidebarOpen((prev) => !prev)}
            title={sidebarOpen ? 'Hide sessions' : 'Show sessions'}
          >
            <PanelLeft size={15} />
          </button>
          <h1>goru</h1>
          <div className="meta">
            {config ? (
              <>
                <div className="model-picker">
                  <select
                    value={activeModelValue}
                    disabled={streaming || (modelOptions.length === 0 && !activeModelValue)}
                    onChange={(e) => void handleModelChange(e.target.value)}
                    title="Select model for this session"
                  >
                    {modelOptions.length === 0 && (
                      <option value={activeModelValue}>
                        {activeModelValue || 'No models found'}
                      </option>
                    )}
                    {activeModelValue && !activeModelInOptions && modelOptions.length > 0 && (
                      <option value={activeModelValue}>{activeModelValue}</option>
                    )}
                    {modelOptions.map((m) => (
                      <option key={m.id} value={m.id}>
                        {m.name}
                      </option>
                    ))}
                  </select>
                  <button
                    type="button"
                    className="icon-btn model-refresh-btn"
                    onClick={() => void handleRefreshModels()}
                    disabled={refreshingModels || streaming}
                    title="Refresh models (/v1/models & config.json)"
                  >
                    <RefreshCw size={13} className={refreshingModels ? 'spin' : undefined} />
                  </button>
                </div>
                {config.workdir && <span className="badge">{config.workdir}</span>}
                {(config.tools || []).map((t) => (
                  <span key={t} className="badge tool">
                    {t}
                  </span>
                ))}
              </>
            ) : (
              <span className="muted-text">Loading...</span>
            )}
          </div>
        </div>
        <div className="actions">
          <button
            type="button"
            className="icon-btn"
            onClick={toggleAllTools}
            disabled={!hasToolItems}
            title="Toggle all tool cards (Ctrl+O)"
          >
            {globalExpand.open ? <ChevronsDownUp size={14} /> : <ChevronsUpDown size={14} />}
            <span>{globalExpand.open ? 'Collapse Tools' : 'Expand Tools'}</span>
          </button>
          <button
            type="button"
            onClick={() => void startNewSession(config?.default_model || config?.model || undefined)}
            disabled={streaming}
          >
            New Session
          </button>
        </div>
      </header>

      <div className="workspace">
        <SessionSidebar
          open={sidebarOpen}
          sessions={sessions}
          activeId={sessionId}
          disabled={streaming}
          onSelect={(id) => void openSession(id)}
          onCreate={() => void startNewSession(config?.default_model || config?.model || undefined)}
          onDelete={(id) => void handleDeleteSession(id)}
        />

        <div className="main-column">
          <div className="chat-wrap">
            <main ref={chatRef} onScroll={handleScroll}>
              {items.length === 0 ? (
                <div className="empty">
                  Local AI agent harness ready.
                  <br />
                  Tools execute automatically without approval prompts.
                </div>
              ) : (
                items.map((item) => {
                  switch (item.kind) {
                    case 'user':
                      return (
                        <div key={item.id} className="msg user">
                          {item.text}
                        </div>
                      );
                    case 'thinking':
                      return <ThinkingCard key={item.id} item={item} />;
                    case 'assistant':
                      return (
                        <div
                          key={item.id}
                          className={`msg assistant${item.streaming ? ' streaming' : ''}`}
                        >
                          <MarkdownView content={item.text} />
                        </div>
                      );
                    case 'tool':
                      return <ToolCard key={item.id} item={item} globalExpand={globalExpand} />;
                    case 'error':
                      return (
                        <div key={item.id} className="msg error">
                          {item.text}
                        </div>
                      );
                  }
                })
              )}
            </main>

            {showJumpToBottom && (
              <button
                type="button"
                className="jump-latest-btn"
                onClick={() => scrollToBottom('smooth')}
              >
                <ArrowDown size={14} />
                <span>Latest</span>
              </button>
            )}
          </div>

          <footer>
            <div className="footer-inner">
              {runStatus && <StatusBar status={runStatus} />}
              <form className="composer" onSubmit={handleSubmit}>
                <textarea
                  ref={textareaRef}
                  rows={1}
                  value={input}
                  disabled={streaming}
                  placeholder="Ask goru to inspect, edit, or run something... (Enter to send, Shift+Enter for newline)"
                  onChange={(e) => {
                    setInput(e.target.value);
                    e.target.style.height = 'auto';
                    e.target.style.height = `${Math.min(e.target.scrollHeight, 180)}px`;
                  }}
                  onKeyDown={handleInputKeyDown}
                />
                {streaming ? (
                  <button type="button" className="danger" onClick={() => void handleCancel()}>
                    Stop
                  </button>
                ) : (
                  <button type="submit" className="primary">
                    Send
                  </button>
                )}
              </form>
            </div>
          </footer>
        </div>
      </div>
    </div>
  );
}
