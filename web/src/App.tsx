import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { PanelLeft } from 'lucide-react';
import { ChatTimeline } from './components/ChatTimeline';
import { Composer } from './components/Composer';
import { EmptyState } from './components/EmptyState';
import { ErrorBanner } from './components/ErrorBanner';
import { SessionSidebar } from './components/SessionSidebar';
import { SettingsDialog } from './components/SettingsDialog';
import { SubagentHeader } from './components/SubagentHeader';
import { useAppHotkeys } from './hooks/useAppHotkeys';
import { useChatStream } from './hooks/useChatStream';
import { useProviderQuotas } from './hooks/useProviderQuotas';
import { useSessionActivity } from './hooks/useSessionActivity';
import { useSettingsDialog } from './hooks/useSettingsDialog';
import { useTheme } from './hooks/useTheme';
import { useWorkspace } from './hooks/useWorkspace';
import { errorMessage } from './state/errors';
import { readSidebarWidth, writeSidebarWidth } from './state/storage';
import { deriveContextWindow } from './state/contextMetrics';
import { isMobileViewport, mergeSessionSummary, reportedWorkspaceAlert, sessionListRefreshFailed, toggleGlobalExpand } from './state/workspace';
import type { GlobalExpandState, SessionDetail, WorkspaceAlert } from './state/types';

function runAndReport(action: Promise<unknown>, onError: (message: string) => void): void {
  void action.catch((err: unknown) => onError(errorMessage(err)));
}

export default function App() {
  const [sidebarOpen, setSidebarOpen] = useState<boolean>(() => !isMobileViewport(window.innerWidth));
  const [sidebarWidth, setSidebarWidth] = useState<number>(readSidebarWidth);
  const [input, setInput] = useState('');
  const [globalExpand, setGlobalExpand] = useState<GlobalExpandState>({ version: 0, open: false });
  const [resetScrollKey, setResetScrollKey] = useState(0);
  const [workspaceAlert, setWorkspaceAlert] = useState<WorkspaceAlert | null>(null);
  const [activeDetail, setActiveDetail] = useState<SessionDetail | null>(null);

  const textareaRef = useRef<HTMLTextAreaElement | null>(null);
  const composerFocusRef = useRef(true);
  const focusTimerRef = useRef<number | undefined>(undefined);
  const mountedRef = useRef(true);

  const { themeMode, cycleTheme } = useTheme();
  const { state: providerQuotas, refresh: refreshProviderQuotas } = useProviderQuotas();
  const chat = useChatStream();
  const { streaming, items, runStatus, contextTokens } = chat;

  const showWorkspaceAlert = useCallback(
    (message: string) => setWorkspaceAlert((current) => reportedWorkspaceAlert(current, message)),
    [],
  );
  const dismissWorkspaceAlert = useCallback(() => {
    setWorkspaceAlert(null);
    textareaRef.current?.focus();
  }, []);

  const resetConversationView = () => {
    composerFocusRef.current = true;
    setGlobalExpand({ version: 0, open: false });
    setResetScrollKey((k) => k + 1);
  };

  const workspace = useWorkspace({
    onSessionLoaded: (detail: SessionDetail) => {
      setActiveDetail(detail);
      chat.loadSession(detail);
      resetConversationView();
    },
    onSessionReset: () => {
      setActiveDetail(null);
      chat.reset();
      resetConversationView();
    },
    onWorkspaceError: showWorkspaceAlert,
    onMobileCloseSidebar: () => setSidebarOpen(false),
  });
  const {
    config,
    sessions,
    sessionId,
    activeModel,
    modelOptions,
    sessionShell,
    shellLabel,
    shellOptions,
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
    changeShell,
    saveContextWindow,
    refreshSessions,
    openSession,
    startNewSession,
    renameSession,
    deleteSession,
  } = workspace;

  const locked = streaming || busy;
  const listedSummary = sessions.find((session) => session.id === sessionId);
  const loadedDetail = activeDetail && activeDetail.id === sessionId ? activeDetail : null;
  const activeSummary = mergeSessionSummary(listedSummary, loadedDetail);
  const subagentNotice = activeSummary?.parent_id
    ? 'Subagent session; resume via send from the parent.'
    : undefined;

  useSessionActivity({
    sessions,
    activeId: sessionId,
    streaming,
    refreshSessions,
    onActiveDetail: (detail) => {
      setActiveDetail(detail);
      chat.syncSession(detail);
      applyContextWindow(deriveContextWindow(detail));
    },
  });

  const openSessionById = useCallback(
    (id: string) => {
      if (locked) return;
      runAndReport(openSession(id), showWorkspaceAlert);
    },
    [locked, openSession, showWorkspaceAlert],
  );

  const {
    open: settingsOpen,
    section: settingsSection,
    settings,
    openSettings,
    closeSettings,
  } = useSettingsDialog({
    onChanged: (kind) => {
      if (kind === 'provider') {
        void workspace.refreshConfig({ refreshModels: true });
        void refreshProviderQuotas(true);
      } else if (kind === 'model') {
        void workspace.refreshConfig({ refreshModels: true });
      } else if (kind === 'agent') {
        void workspace.refreshConfig({ refreshModels: false });
      }
    },
  });

  useEffect(() => {
    if (locked || !composerFocusRef.current) return;
    composerFocusRef.current = false;
    textareaRef.current?.focus();
  }, [locked, resetScrollKey]);

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
      window.clearTimeout(focusTimerRef.current);
    };
  }, []);

  const finishTurn = useCallback(async () => {
    void refreshProviderQuotas(true);
    const refresh = await refreshSessions();
    if (!refresh.ok) {
      showWorkspaceAlert(
        sessionListRefreshFailed('updated', 'the updated session', refresh.reason),
      );
    }
    if (!mountedRef.current) return;
    window.clearTimeout(focusTimerRef.current);
    focusTimerRef.current = window.setTimeout(() => {
      focusTimerRef.current = undefined;
      const target = textareaRef.current;
      if (!target) return;
      const active = document.activeElement;
      if (
        active &&
        active !== document.body &&
        active !== document.documentElement &&
        active !== target
      ) {
        return;
      }
      target.focus();
    }, 0);
  }, [refreshProviderQuotas, refreshSessions, showWorkspaceAlert]);

  const handleSidebarWidthChange = useCallback((w: number) => {
    setSidebarWidth(w);
    writeSidebarWidth(w);
  }, []);

  const toggleAllTools = useCallback(() => setGlobalExpand(toggleGlobalExpand), []);

  useAppHotkeys({
    streaming,
    sessionId,
    cancel: chat.cancel,
    settingsOpen,
    onToggleTools: () => setGlobalExpand(toggleGlobalExpand),
    onToggleSidebar: () => setSidebarOpen((prev) => !prev),
  });

  const sendContext = () => ({
    sessionId,
    maxSteps: config?.max_steps ?? 0,
    ensureSession,
    onBeforeSend: () => setResetScrollKey((k) => k + 1),
    onContextWindow: applyContextWindow,
    onComplete: finishTurn,
  });

  const handleSubmit = () => {
    if (locked) return;
    const text = input.trim();
    if (!text) return;
    setInput('');
    if (textareaRef.current) {
      textareaRef.current.style.height = 'auto';
    }
    void chat.send(text, sendContext());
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
        onSelect: openSessionById,
        onCreate: () =>
          runAndReport(startNewSession(config?.default_model || undefined), showWorkspaceAlert),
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
      onOpenSettings: () => openSettings('providers'),
    }),
    [
      config,
      cycleTheme,
      deleteSession,
      handleSidebarWidthChange,
      locked,
      openSessionById,
      openSettings,
      renameSession,
      sessionId,
      sessions,
      showWorkspaceAlert,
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
        quota: {
          state: providerQuotas,
          onOpen: () => void refreshProviderQuotas(false),
          onRefresh: () => void refreshProviderQuotas(true),
        },
      }}
      shell={{
        options: shellOptions,
        value: sessionShell,
        label: shellLabel,
        disabled: !sessionId,
        onChange: changeShell,
      }}
      context={{
        tokens: contextTokens,
        window: contextWindow,
        isDefault: contextWindowDefault,
        saving: savingCtxWindow,
        canCompact: Boolean(sessionId) && items.length > 0,
        onSaveWindow: (val) => void saveContextWindow(val),
        onCompact: () => void chat.send('/compact', sendContext()),
      }}
      tools={{
        hasToolItems,
        expanded: globalExpand.open,
        onToggleAll: toggleAllTools,
      }}
      streaming={streaming}
      disabled={busy}
      runStatus={runStatus}
      notice={subagentNotice}
      onOpenSettings={() => openSettings('providers')}
    />
  );

  return (
    <div className="app">
      <SessionSidebar {...sidebarProps} />
      {settingsOpen && (
        <SettingsDialog
          initialSection={settingsSection}
          settings={settings}
          canMutate={!streaming}
          discoveryErrors={discoveryErrors}
          modelOptions={modelOptions}
          onClose={closeSettings}
        />
      )}

      <div className="main-column">
        {!sidebarOpen && (
          <button
            type="button"
            className="icon-btn ghost-icon-btn sidebar-reopen-btn"
            onClick={() => setSidebarOpen(true)}
            title="Show sidebar (Ctrl+B)"
            aria-label="Show sidebar"
          >
            <PanelLeft size={18} />
          </button>
        )}

        {initError && (
          <div className="alert init-error-banner" role="alert">
            {initError}
          </div>
        )}

        {workspaceAlert && (
          <ErrorBanner
            key={workspaceAlert.id}
            message={workspaceAlert.message}
            onDismiss={dismissWorkspaceAlert}
          />
        )}

        {activeSummary?.parent_id && (
          <SubagentHeader
            session={activeSummary}
            onOpenParent={openSessionById}
            disabled={locked}
          />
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
              onOpenSession={openSessionById}
              openSessionDisabled={locked}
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
