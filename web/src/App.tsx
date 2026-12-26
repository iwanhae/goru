import {
  useCallback,
  useEffect,
  useRef,
  useState,
  type FormEvent,
  type KeyboardEvent,
} from 'react';
import {
  AlertTriangle,
  ArrowDown,
  ChevronsDownUp,
  ChevronsUpDown,
  Minimize2,
  PanelLeft,
  RefreshCw,
} from 'lucide-react';
import {
  cancelSession,
  compactSession,
  createSession,
  deleteSession,
  fetchConfig,
  getSession,
  listSessions,
  patchSession,
  streamChat,
  updateModelContextWindow,
} from './api';
import { CompactionCard } from './components/CompactionCard';
import { MarkdownView } from './components/MarkdownView';
import { SessionSidebar } from './components/SessionSidebar';
import { StatusBar } from './components/StatusBar';
import { ThinkingCard } from './components/ThinkingCard';
import { ToolCard } from './components/ToolCard';
import {
  compactionEntryToItem,
  extractLatestUsageTokens,
  messagesToTimeline,
} from './sessionRestore';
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
const DEFAULT_CONTEXT_WINDOW = 128000;
const CONTEXT_PRESETS = [32000, 64000, 128000, 200000, 1000000];

function formatTokensCompact(n: number): string {
  if (n >= 1_000_000) {
    const val = n / 1_000_000;
    return `${Number.isInteger(val) ? val : val.toFixed(1)}M`;
  }
  if (n >= 1000) {
    const val = n / 1000;
    return `${Number.isInteger(val) ? val : val.toFixed(1)}k`;
  }
  return String(n);
}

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
  const [contextTokens, setContextTokens] = useState<number>(0);
  const [contextWindow, setContextWindow] = useState<number>(DEFAULT_CONTEXT_WINDOW);
  const [contextWindowDefault, setContextWindowDefault] = useState<boolean>(true);
  const [ctxPopoverOpen, setCtxPopoverOpen] = useState<boolean>(false);
  const [ctxInput, setCtxInput] = useState<string>(String(DEFAULT_CONTEXT_WINDOW));
  const [savingCtxWindow, setSavingCtxWindow] = useState<boolean>(false);

  const chatRef = useRef<HTMLElement | null>(null);
  const textareaRef = useRef<HTMLTextAreaElement | null>(null);
  const pinnedRef = useRef(true);
  const sessionIdRef = useRef<string | null>(null);
  const streamingRef = useRef(false);
  const configRef = useRef<Config | null>(null);
  const initializedRef = useRef(false);
  const openSessionRef = useRef<(id: string) => Promise<void>>(async () => {});
  const startNewSessionRef = useRef<(preferredModel?: string) => Promise<void>>(async () => {});

  // Active streaming item IDs for the current run turn.
  const activeThinkingIdRef = useRef<string | null>(null);
  const activeAssistantIdRef = useRef<string | null>(null);
  const toolItemIdByCallIdRef = useRef<Map<string, string>>(new Map());

  sessionIdRef.current = sessionId;
  streamingRef.current = streaming;
  configRef.current = config;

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
      const msgs = detail.messages || [];
      setItems(messagesToTimeline(msgs, detail.compactions || []));
      setContextTokens(extractLatestUsageTokens(msgs));
      if (typeof detail.context_window === 'number' && detail.context_window > 0) {
        setContextWindow(detail.context_window);
        setCtxInput(String(detail.context_window));
        setContextWindowDefault(Boolean(detail.context_window_default));
      } else {
        setContextWindow(DEFAULT_CONTEXT_WINDOW);
        setCtxInput(String(DEFAULT_CONTEXT_WINDOW));
        setContextWindowDefault(true);
      }
      resetViewRefs();
      textareaRef.current?.focus();
    },
    [resetViewRefs],
  );

  const startNewSession = useCallback(
    async (preferredModel?: string) => {
      const created = await createSession(preferredModel);
      setSessionId(created.id);
      const nextModel = created.model || preferredModel || '';
      setSessionModel(nextModel);
      persistActiveSessionId(created.id);
      setItems([]);
      setContextTokens(0);
      const opt = configRef.current?.models?.find((m) => m.id === nextModel);
      const win = opt?.context_window || DEFAULT_CONTEXT_WINDOW;
      setContextWindow(win);
      setCtxInput(String(win));
      setContextWindowDefault(opt ? Boolean(opt.context_window_default) : true);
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
      const opt = configRef.current?.models?.find((m) => m.id === nextModel);
      const win = opt?.context_window || DEFAULT_CONTEXT_WINDOW;
      setContextWindow(win);
      setCtxInput(String(win));
      setContextWindowDefault(opt ? Boolean(opt.context_window_default) : true);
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

  openSessionRef.current = openSession;
  startNewSessionRef.current = startNewSession;

  useEffect(() => {
    if (initializedRef.current) return;
    initializedRef.current = true;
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
          await openSessionRef.current(preferred);
        } else {
          await startNewSessionRef.current(loadedCfg?.default_model || loadedCfg?.model || undefined);
        }
      } catch (err) {
        const message = err instanceof Error ? err.message : String(err);
        setItems((prev) => [...prev, { id: makeId('err'), kind: 'error', text: message }]);
      }
    })();
  }, []);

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
        const sid = sessionIdRef.current;
        if (sid) {
          void cancelSession(sid).catch(() => {
            // Ignore cancel transport error; SSE stream teardown will report completion.
          });
        }
        return;
      }
      if ((e.ctrlKey || e.metaKey) && !e.shiftKey && !e.altKey && e.key.toLowerCase() === 'o') {
        e.preventDefault();
        setGlobalExpand((prev) => ({
          version: prev.version + 1,
          open: !prev.open,
        }));
      }
    };
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, []);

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
        case 'usage': {
          if (typeof ev.context_tokens === 'number' && ev.context_tokens > 0) {
            setContextTokens(ev.context_tokens);
          } else if (ev.usage) {
            const total =
              ev.usage.total_tokens ||
              (ev.usage.prompt_tokens || 0) + (ev.usage.completion_tokens || 0);
            if (total > 0) setContextTokens(total);
          }
          if (typeof ev.context_window === 'number' && ev.context_window > 0) {
            setContextWindow(ev.context_window);
            setContextWindowDefault(Boolean(ev.context_window_default));
          }
          break;
        }
        case 'compaction_start': {
          finalizeActiveStreamBlocks(now);
          setRunStatus((prev) => ({
            step: prev?.step ?? 1,
            maxSteps: prev?.maxSteps ?? config?.max_steps ?? 0,
            phase: 'compact',
            startedAt: prev?.startedAt ?? now,
          }));
          break;
        }
        case 'compaction_end': {
          if (ev.compaction) {
            setItems((prev) => [...prev, compactionEntryToItem(ev.compaction!)]);
          }
          setRunStatus((prev) =>
            prev ? { ...prev, phase: 'model', toolName: undefined } : prev,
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

  const handleCompact = useCallback(
    async (instructions?: string) => {
      const sid = sessionIdRef.current;
      if (!sid || streamingRef.current) return;
      setStreaming(true);
      setRunStatus({
        step: 1,
        maxSteps: 0,
        phase: 'compact',
        startedAt: Date.now(),
      });
      try {
        const entry = await compactSession(sid, instructions);
        setItems((prev) => [...prev, compactionEntryToItem(entry)]);
        await refreshSessions();
      } catch (err) {
        const message = err instanceof Error ? err.message : String(err);
        setItems((prev) => [...prev, { id: makeId('err'), kind: 'error', text: message }]);
      } finally {
        setStreaming(false);
        setRunStatus(null);
        window.setTimeout(() => textareaRef.current?.focus(), 0);
      }
    },
    [refreshSessions],
  );

  const handleSaveContextWindow = useCallback(
    async (value: number) => {
      const modelKey = sessionModel || config?.default_model || config?.model || '';
      if (!modelKey || !Number.isFinite(value) || value <= 0) return;
      setSavingCtxWindow(true);
      try {
        const updated = await updateModelContextWindow(modelKey, Math.round(value));
        setContextWindow(updated.context_window);
        setCtxInput(String(updated.context_window));
        setContextWindowDefault(updated.context_window_default);
        const refreshed = await fetchConfig();
        setConfig(refreshed);
        setCtxPopoverOpen(false);
      } catch (err) {
        const message = err instanceof Error ? err.message : String(err);
        setItems((prev) => [...prev, { id: makeId('err'), kind: 'error', text: message }]);
      } finally {
        setSavingCtxWindow(false);
      }
    },
    [config?.default_model, config?.model, sessionModel],
  );

  const sendMessage = async (text: string) => {
    if (text === '/compact' || text.startsWith('/compact ')) {
      const instructions = text.slice('/compact'.length).trim();
      await handleCompact(instructions || undefined);
      return;
    }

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
                <div className="ctx-meter-wrap">
                  <button
                    type="button"
                    className={`ctx-meter-btn${contextWindowDefault ? ' is-default' : ''}`}
                    onClick={() => {
                      setCtxInput(String(contextWindow));
                      setCtxPopoverOpen((prev) => !prev);
                    }}
                    title={
                      contextWindowDefault
                        ? `Using default 128k context window. Explicit configuration is recommended — click to set context_window.`
                        : `Context window: ${contextWindow.toLocaleString()} tokens — click to edit.`
                    }
                  >
                    {contextWindowDefault && <AlertTriangle size={12} className="ctx-warn-icon" />}
                    <span>
                      {formatTokensCompact(contextTokens)} / {formatTokensCompact(contextWindow)}
                    </span>
                    {contextWindow > 0 && contextTokens > 0 && (
                      <span className="ctx-pct">
                        ({Math.min(999, Math.round((contextTokens / contextWindow) * 100))}%)
                      </span>
                    )}
                  </button>
                  {ctxPopoverOpen && (
                    <div className="ctx-popover">
                      <div className="ctx-popover-title">Context Window</div>
                      {contextWindowDefault && (
                        <div className="ctx-popover-warn">
                          Default 128k is active. Setting an explicit value for this model is recommended for accurate auto-compaction.
                        </div>
                      )}
                      <div className="ctx-presets">
                        {CONTEXT_PRESETS.map((preset) => (
                          <button
                            key={preset}
                            type="button"
                            className="ctx-preset-btn"
                            disabled={savingCtxWindow}
                            onClick={() => {
                              setCtxInput(String(preset));
                              void handleSaveContextWindow(preset);
                            }}
                          >
                            {formatTokensCompact(preset)}
                          </button>
                        ))}
                      </div>
                      <form
                        className="ctx-custom-form"
                        onSubmit={(e) => {
                          e.preventDefault();
                          const n = Number(ctxInput);
                          if (Number.isFinite(n) && n > 0) {
                            void handleSaveContextWindow(n);
                          }
                        }}
                      >
                        <input
                          type="number"
                          min={1024}
                          step={1024}
                          value={ctxInput}
                          onChange={(e) => setCtxInput(e.target.value)}
                          placeholder="e.g. 65536"
                        />
                        <button type="submit" className="primary" disabled={savingCtxWindow}>
                          Save
                        </button>
                        <button
                          type="button"
                          onClick={() => setCtxPopoverOpen(false)}
                          disabled={savingCtxWindow}
                        >
                          Close
                        </button>
                      </form>
                    </div>
                  )}
                </div>
                {config.workdir && (
                  <span className="badge workdir" title={config.workdir}>
                    {config.workdir}
                  </span>
                )}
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
            onClick={() => void handleCompact()}
            disabled={streaming || !sessionId || items.length === 0}
            title="Compact conversation context (/compact)"
          >
            <Minimize2 size={14} />
            <span>Compact</span>
          </button>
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
                    case 'compaction':
                      return <CompactionCard key={item.id} item={item} />;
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
