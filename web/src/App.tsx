import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { PanelLeft } from 'lucide-react';
import { ChatTimeline } from './components/ChatTimeline';
import { Composer } from './components/Composer';
import { EmptyState } from './components/EmptyState';
import { SessionSidebar } from './components/SessionSidebar';
import { useChatStream } from './hooks/useChatStream';
import { useTheme } from './hooks/useTheme';
import { useWorkspace } from './hooks/useWorkspace';
import { readSidebarWidth, writeSidebarWidth } from './state/storage';
import type { GlobalExpandState, SessionDetail } from './state/types';

function errorMessage(err: unknown): string {
  return err instanceof Error ? err.message : String(err);
}

export default function App() {
  const [sidebarOpen, setSidebarOpen] = useState<boolean>(() => window.innerWidth > 720);
  const [sidebarWidth, setSidebarWidth] = useState<number>(readSidebarWidth);
  const [input, setInput] = useState('');
  const [globalExpand, setGlobalExpand] = useState<GlobalExpandState>({
    version: 0,
    open: false,
  });
  const [resetScrollKey, setResetScrollKey] = useState(0);

  const textareaRef = useRef<HTMLTextAreaElement | null>(null);

  const { themeMode, cycleTheme } = useTheme();
  const chat = useChatStream();
  const { appendError, streaming, items, runStatus, contextTokens } = chat;

  const workspace = useWorkspace({
    onSessionLoaded: (detail: SessionDetail) => {
      chat.loadSession(detail);
      setGlobalExpand({ version: 0, open: false });
      setResetScrollKey((k) => k + 1);
    },
    onSessionReset: () => {
      chat.reset();
      setGlobalExpand({ version: 0, open: false });
      setResetScrollKey((k) => k + 1);
    },
    onError: appendError,
    onMobileCloseSidebar: () => setSidebarOpen(false),
  });
  const {
    config,
    sessions,
    sessionId,
    activeModel,
    modelOptions,
    discoveryErrors,
    refreshingModels,
    contextWindow,
    contextWindowDefault,
    savingCtxWindow,
    initError,
    busy,
    ensureSession,
    applyContextWindow,
    refreshModels,
    changeModel,
    saveContextWindow,
    refreshSessions,
    openSession,
    startNewSession,
    renameSession,
    deleteSession,
  } = workspace;

  const locked = streaming || busy;

  useEffect(() => {
    textareaRef.current?.focus();
  }, [resetScrollKey]);

  const finishTurn = useCallback(async () => {
    await refreshSessions();
    window.setTimeout(() => textareaRef.current?.focus(), 0);
  }, [refreshSessions]);

  const handleSidebarWidthChange = useCallback((w: number) => {
    setSidebarWidth(w);
    writeSidebarWidth(w);
  }, []);

  const toggleAllTools = useCallback(() => {
    setGlobalExpand((prev) => ({
      version: prev.version + 1,
      open: !prev.open,
    }));
  }, []);

  const keyCancelRef = useRef({ streaming, sessionId, cancel: chat.cancel });
  keyCancelRef.current = { streaming, sessionId, cancel: chat.cancel };

  useEffect(() => {
    const onKeyDown = (e: globalThis.KeyboardEvent) => {
      if (e.key === 'Escape' && keyCancelRef.current.streaming) {
        e.preventDefault();
        void keyCancelRef.current.cancel(keyCancelRef.current.sessionId);
        return;
      }
      if ((e.ctrlKey || e.metaKey) && !e.shiftKey && !e.altKey) {
        if (e.code === 'KeyO') {
          e.preventDefault();
          setGlobalExpand((prev) => ({
            version: prev.version + 1,
            open: !prev.open,
          }));
        } else if (e.code === 'KeyB') {
          e.preventDefault();
          setSidebarOpen((prev) => !prev);
        }
      }
    };
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, []);

  const handleSubmit = () => {
    if (locked) return;
    const text = input.trim();
    if (!text) return;
    setInput('');
    if (textareaRef.current) {
      textareaRef.current.style.height = 'auto';
    }
    void chat.send(text, {
      sessionId,
      maxSteps: config?.max_steps ?? 0,
      ensureSession,
      onBeforeSend: () => setResetScrollKey((k) => k + 1),
      onContextWindow: applyContextWindow,
      onComplete: finishTurn,
    });
  };

  const hasToolItems = items.some((it) => it.kind === 'tool');

  const sidebarProps = useMemo(
    () => ({
      layout: {
        open: sidebarOpen,
        width: sidebarWidth,
        onWidthChange: handleSidebarWidthChange,
        onClose: () => setSidebarOpen(false),
      },
      sessions: {
        items: sessions,
        activeId: sessionId,
        disabled: locked,
        onSelect: (id: string) => {
          void openSession(id).catch((err: unknown) => {
            appendError(errorMessage(err));
          });
        },
        onCreate: () => {
          void startNewSession(config?.default_model || undefined).catch((err: unknown) => {
            appendError(errorMessage(err));
          });
        },
        onRename: renameSession,
        onDelete: (id: string) => void deleteSession(id),
      },
      env: {
        workdir: config?.workdir || '',
        tools: config?.tools || [],
      },
      theme: {
        mode: themeMode,
        onCycle: cycleTheme,
      },
    }),
    [
      appendError,
      config,
      cycleTheme,
      deleteSession,
      handleSidebarWidthChange,
      locked,
      openSession,
      renameSession,
      sessionId,
      sessions,
      sidebarOpen,
      sidebarWidth,
      startNewSession,
      themeMode,
    ],
  );

  const renderComposer = (variant: 'centered' | 'docked') => (
    <Composer
      variant={variant}
      draft={{
        input,
        onInputChange: setInput,
        onSubmit: handleSubmit,
        onCancel: () => void chat.cancel(sessionId),
        textareaRef,
      }}
      model={{
        models: modelOptions,
        activeModel,
        refreshing: refreshingModels,
        onChange: (id) => void changeModel(id),
        onRefresh: () => void refreshModels(),
        discoveryErrors,
      }}
      context={{
        tokens: contextTokens,
        window: contextWindow,
        isDefault: contextWindowDefault,
        saving: savingCtxWindow,
        canCompact: Boolean(sessionId) && items.length > 0,
        onSaveWindow: (val) => void saveContextWindow(val),
        onCompact: () => void chat.compact(sessionId, undefined, finishTurn),
      }}
      tools={{
        hasToolItems,
        expanded: globalExpand.open,
        onToggleAll: toggleAllTools,
      }}
      streaming={streaming}
      disabled={busy}
      runStatus={runStatus}
    />
  );

  return (
    <div className="app">
      <SessionSidebar {...sidebarProps} />

      <div className="main-column">
        {!sidebarOpen && (
          <button
            type="button"
            className="ghost-icon-btn sidebar-reopen-btn"
            onClick={() => setSidebarOpen(true)}
            title="Show sidebar (Ctrl+B)"
            aria-label="Show sidebar"
          >
            <PanelLeft size={18} />
          </button>
        )}

        {initError && (
          <div className="init-error-banner" role="alert">
            {initError}
          </div>
        )}

        {items.length === 0 ? (
          <EmptyState>{renderComposer('centered')}</EmptyState>
        ) : (
          <>
            <ChatTimeline
              key={sessionId ?? 'new'}
              items={items}
              runStatus={runStatus}
              globalExpand={globalExpand}
              resetScrollKey={resetScrollKey}
            />

            <div className="composer-dock">
              <div className="composer-dock-inner">{renderComposer('docked')}</div>
            </div>
          </>
        )}
      </div>
    </div>
  );
}
