import { useCallback, useEffect, useRef, useState } from 'react';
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
    onError: chat.appendError,
    onMobileCloseSidebar: () => setSidebarOpen(false),
    onFocusInput: () => textareaRef.current?.focus(),
  });

  const { refreshSessions } = workspace;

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

  const keyCancelRef = useRef({
    streaming: chat.streaming,
    sessionId: workspace.sessionId,
    cancel: chat.cancel,
  });
  keyCancelRef.current = {
    streaming: chat.streaming,
    sessionId: workspace.sessionId,
    cancel: chat.cancel,
  };

  useEffect(() => {
    const onKeyDown = (e: globalThis.KeyboardEvent) => {
      if (e.key === 'Escape' && keyCancelRef.current.streaming) {
        e.preventDefault();
        void keyCancelRef.current.cancel(keyCancelRef.current.sessionId);
        return;
      }
      if ((e.ctrlKey || e.metaKey) && !e.shiftKey && !e.altKey) {
        const key = e.key.toLowerCase();
        if (key === 'o') {
          e.preventDefault();
          setGlobalExpand((prev) => ({
            version: prev.version + 1,
            open: !prev.open,
          }));
        } else if (key === 'b') {
          e.preventDefault();
          setSidebarOpen((prev) => !prev);
        }
      }
    };
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, []);

  const handleSubmit = () => {
    if (chat.streaming) return;
    const text = input.trim();
    if (!text) return;
    setInput('');
    if (textareaRef.current) {
      textareaRef.current.style.height = 'auto';
    }
    void chat.send(text, {
      sessionId: workspace.sessionId,
      maxSteps: workspace.config?.max_steps ?? 0,
      ensureSession: workspace.ensureSession,
      onBeforeSend: () => setResetScrollKey((k) => k + 1),
      onContextWindow: workspace.applyContextWindow,
      onComplete: finishTurn,
    });
  };

  const hasToolItems = chat.items.some((it) => it.kind === 'tool');

  const renderComposer = (variant: 'centered' | 'docked') => (
    <Composer
      variant={variant}
      draft={{
        input,
        onInputChange: setInput,
        onSubmit: handleSubmit,
        onCancel: () => void chat.cancel(workspace.sessionId),
        textareaRef,
      }}
      model={{
        models: workspace.modelOptions,
        activeModel: workspace.activeModel,
        refreshing: workspace.refreshingModels,
        onChange: (id) => void workspace.changeModel(id),
        onRefresh: () => void workspace.refreshModels(),
      }}
      context={{
        tokens: chat.contextTokens,
        window: workspace.contextWindow,
        isDefault: workspace.contextWindowDefault,
        saving: workspace.savingCtxWindow,
        canCompact: Boolean(workspace.sessionId) && chat.items.length > 0,
        onSaveWindow: (val) => void workspace.saveContextWindow(val),
        onCompact: () => void chat.compact(workspace.sessionId, undefined, finishTurn),
      }}
      tools={{
        hasToolItems,
        expanded: globalExpand.open,
        onToggleAll: toggleAllTools,
      }}
      streaming={chat.streaming}
      runStatus={chat.runStatus}
    />
  );

  return (
    <div className="app">
      <SessionSidebar
        layout={{
          open: sidebarOpen,
          width: sidebarWidth,
          onWidthChange: handleSidebarWidthChange,
          onClose: () => setSidebarOpen(false),
        }}
        sessions={{
          items: workspace.sessions,
          activeId: workspace.sessionId,
          disabled: chat.streaming,
          onSelect: (id) => {
            void workspace.openSession(id).catch((err) => {
              chat.appendError(err instanceof Error ? err.message : String(err));
            });
          },
          onCreate: () => {
            void workspace
              .startNewSession(workspace.config?.default_model || workspace.config?.model || undefined)
              .catch((err) => {
                chat.appendError(err instanceof Error ? err.message : String(err));
              });
          },
          onRename: workspace.renameSession,
          onDelete: (id) => void workspace.deleteSession(id),
        }}
        env={{
          workdir: workspace.config?.workdir || '',
          tools: workspace.config?.tools || [],
        }}
        theme={{
          mode: themeMode,
          onCycle: cycleTheme,
        }}
      />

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

        {workspace.initError && <div className="init-error-banner">{workspace.initError}</div>}

        {chat.items.length === 0 ? (
          <EmptyState>{renderComposer('centered')}</EmptyState>
        ) : (
          <>
            <ChatTimeline
              items={chat.items}
              runStatus={chat.runStatus}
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
