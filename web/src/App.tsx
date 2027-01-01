import { useCallback, useMemo, useRef, useState } from 'react';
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
import { useComposerFocus } from './hooks/useComposerFocus';
import { useProviderQuotas } from './hooks/useProviderQuotas';
import { useSessionActivity } from './hooks/useSessionActivity';
import { useSettingsDialog } from './hooks/useSettingsDialog';
import { useSettingsInvalidation } from './hooks/useSettingsInvalidation';
import { useTheme } from './hooks/useTheme';
import { useWorkspace } from './hooks/useWorkspace';
import { errorMessage } from './state/errors';
import { INITIAL_DETAIL_REVISION, type DetailRevision } from './state/detailFreshness';
import { readSidebarWidth, writeSidebarWidth } from './state/storage';
import {
  INITIAL_TOOL_EXPANSION,
  isMobileViewport,
  reportedWorkspaceAlert,
  sessionListRefreshFailed,
  sessionLock,
  setToolExpanded,
  toggleAllTools as toggleAllToolExpansion,
} from './state/workspace';
import type {
  ContextWindowUpdate,
  SessionDetail,
  ToolExpansionState,
  WorkspaceAlert,
} from './state/types';

function runAndReport(action: Promise<unknown>, onError: (message: string) => void): void {
  void action.catch((err: unknown) => onError(errorMessage(err)));
}

export default function App() {
  const [sidebarOpen, setSidebarOpen] = useState<boolean>(() => !isMobileViewport(window.innerWidth));
  const [sidebarWidth, setSidebarWidth] = useState<number>(readSidebarWidth);
  const [input, setInput] = useState('');
  const [toolExpansion, setToolExpansion] = useState<ToolExpansionState>(INITIAL_TOOL_EXPANSION);
  const [workspaceAlert, setWorkspaceAlert] = useState<WorkspaceAlert | null>(null);

  const textareaRef = useRef<HTMLTextAreaElement | null>(null);
  const snapshotDetailRef = useRef<(detail: SessionDetail, revision: DetailRevision) => void>(
    () => undefined,
  );
  const captureRevisionRef = useRef<(sessionId: string | null) => DetailRevision>(() => ({
    ...INITIAL_DETAIL_REVISION,
  }));
  const usageContextRef = useRef<(sessionId: string, update: ContextWindowUpdate) => void>(
    () => undefined,
  );
  const resetConversationRef = useRef<() => void>(() => undefined);

  const { themeMode, cycleTheme } = useTheme();
  const { state: providerQuotas, refresh: refreshProviderQuotas } = useProviderQuotas();
  const chat = useChatStream({
    captureDetailRevision: (sessionId) => captureRevisionRef.current(sessionId),
    onSnapshotDetail: (detail, revision) => snapshotDetailRef.current(detail, revision),
    onContextWindow: (sessionId, update) => usageContextRef.current(sessionId, update),
  });
  const { streaming, items, runStatus, contextTokens, queuedInputs } = chat;

  const showWorkspaceAlert = useCallback(
    (message: string) => setWorkspaceAlert((current) => reportedWorkspaceAlert(current, message)),
    [],
  );

  const workspace = useWorkspace({
    onSessionLoaded: (detail) => {
      chat.loadSession(detail);
      resetConversationRef.current();
    },
    onSessionReset: () => {
      chat.reset();
      resetConversationRef.current();
    },
    onSessionSynced: (detail) => chat.syncSession(detail),
    onWorkspaceError: showWorkspaceAlert,
    onMobileCloseSidebar: () => setSidebarOpen(false),
  });
  snapshotDetailRef.current = (detail, revision) =>
    workspace.applyActiveDetail(detail, 'snapshot', revision);
  captureRevisionRef.current = (sessionId) => workspace.captureDetailRevision(sessionId);
  usageContextRef.current = (sessionId, update) =>
    workspace.applyUsageContextWindow(update, sessionId);
  const {
    config,
    sessions,
    sessionId,
    activeDetail,
    activeSummary,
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
    refreshModels,
    changeModel,
    changeShell,
    saveContextWindow,
    refreshSessions,
    openSession,
    startNewSession,
    renameSession,
    deleteSession,
    applyActiveDetail,
    applyUsageContextWindow,
    captureDetailRevision,
  } = workspace;

  const readOnly = Boolean(activeSummary?.parent_id);
  const interaction = sessionLock(streaming, busy, readOnly);

  const onSettingsChanged = useSettingsInvalidation({
    refreshConfig: workspace.refreshConfig,
    refreshQuotas: refreshProviderQuotas,
  });

  const {
    open: settingsOpen,
    section: settingsSection,
    settings,
    openSettings,
    closeSettings,
  } = useSettingsDialog({ onChanged: onSettingsChanged });

  const { scrollResetKey, resetScroll, requestFocus, finishTurnFocus } = useComposerFocus({
    locked: interaction.chatLocked,
    dialogOpen: settingsOpen,
    textareaRef,
  });
  resetConversationRef.current = () => {
    setToolExpansion(INITIAL_TOOL_EXPANSION);
    resetScroll();
    requestFocus();
  };

  useSessionActivity({
    sessions,
    activeId: sessionId,
    activeDetail,
    streaming,
    refreshSessions,
    captureDetailRevision,
    onActiveDetail: (detail, revision) => applyActiveDetail(detail, 'poll', revision),
  });

  const openSessionById = useCallback(
    (id: string) => {
      if (interaction.sessionActionsLocked) return;
      runAndReport(openSession(id), showWorkspaceAlert);
    },
    [interaction.sessionActionsLocked, openSession, showWorkspaceAlert],
  );

  const finishTurn = useCallback(async () => {
    void refreshProviderQuotas(true);
    const refresh = await refreshSessions();
    if (!refresh.ok) {
      showWorkspaceAlert(
        sessionListRefreshFailed('updated', 'the updated session', refresh.reason),
      );
    }
    finishTurnFocus();
  }, [finishTurnFocus, refreshProviderQuotas, refreshSessions, showWorkspaceAlert]);

  const handleSidebarWidthChange = useCallback((width: number) => {
    setSidebarWidth(width);
    writeSidebarWidth(width);
  }, []);

  const toggleAllTools = useCallback(() => setToolExpansion(toggleAllToolExpansion), []);
  const handleToolOpenChange = useCallback((id: string, open: boolean) => {
    setToolExpansion((current) => setToolExpanded(current, id, open));
  }, []);

  useAppHotkeys({
    streaming,
    sessionId,
    cancel: chat.cancel,
    settingsOpen,
    onToggleTools: toggleAllTools,
    onToggleSidebar: () => setSidebarOpen((prev) => !prev),
  });

  const sendContext = () => ({
    sessionId,
    maxSteps: config?.max_steps ?? 0,
    ensureSession,
    onBeforeSend: resetScroll,
    onContextWindow: applyUsageContextWindow,
    onComplete: finishTurn,
  });

  const handleSubmit = () => {
    if (interaction.chatLocked) return;
    const text = input.trim();
    if (!text) return;
    setInput('');
    if (textareaRef.current) {
      textareaRef.current.style.height = 'auto';
    }
    void chat.send(text, sendContext());
  };

  const hasToolItems = items.some((item) => item.kind === 'tool');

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
        disabled: interaction.sessionActionsLocked,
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
      interaction.sessionActionsLocked,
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
        onSaveWindow: (value) => void saveContextWindow(value),
        onCompact: () => void chat.send('/compact', sendContext()),
      }}
      tools={{
        hasToolItems,
        expanded: toolExpansion.baselineOpen,
        onToggleAll: toggleAllTools,
      }}
      streaming={streaming}
      locked={interaction.chatLocked}
      readOnly={readOnly}
      runStatus={runStatus}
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
          canMutate={interaction.settingsMutable}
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
            onDismiss={() => {
              setWorkspaceAlert(null);
              requestFocus();
            }}
          />
        )}

        {activeSummary?.parent_id && (
          <SubagentHeader
            session={activeSummary}
            onOpenParent={openSessionById}
            disabled={interaction.sessionActionsLocked}
          />
        )}

        {items.length === 0 && queuedInputs.length === 0 ? (
          <EmptyState>{renderComposer('centered')}</EmptyState>
        ) : (
          <>
            <ChatTimeline
              key={sessionId ?? 'new'}
              items={items}
              queuedInputs={queuedInputs}
              runStatus={runStatus}
              toolExpansion={toolExpansion}
              resetScrollKey={scrollResetKey}
              onOpenSession={openSessionById}
              openSessionDisabled={interaction.sessionActionsLocked}
              onToolOpenChange={handleToolOpenChange}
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
