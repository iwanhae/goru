import { useCallback, useEffect, useRef, useState } from 'react';
import { AlertTriangle, RefreshCw, X } from 'lucide-react';
import type { SettingsState } from '../state/settingsDrafts';
import type {
  DiscoveryError,
  ModelOption,
  SettingsSection,
} from '../state/types';
import { ConfirmDialog } from './ConfirmDialog';
import { SettingsAgent } from './SettingsAgent';
import { SettingsModels } from './SettingsModels';
import { SettingsProviders } from './SettingsProviders';
import { SettingsServer } from './SettingsServer';
import { SettingsTools } from './SettingsTools';

interface SettingsDialogProps {
  initialSection: SettingsSection;
  settings: SettingsState;
  canMutate: boolean;
  discoveryErrors: DiscoveryError[];
  modelOptions: ModelOption[];
  onClose: () => void;
}

const SECTIONS: Array<{ id: SettingsSection; label: string }> = [
  { id: 'providers', label: 'Providers' },
  { id: 'models', label: 'Models' },
  { id: 'agent', label: 'Agent' },
  { id: 'tools', label: 'Tools' },
  { id: 'server', label: 'Server' },
];

const EMPTY_DIRTY: Record<SettingsSection, boolean> = {
  providers: false,
  models: false,
  agent: false,
  tools: false,
  server: false,
};

type ConfirmKind = 'close' | 'reload';

export function SettingsDialog({
  initialSection,
  settings,
  canMutate,
  discoveryErrors,
  modelOptions,
  onClose,
}: SettingsDialogProps) {
  const [active, setActive] = useState<SettingsSection>(initialSection);
  const [dirtyMap, setDirtyMap] = useState<Record<SettingsSection, boolean>>(EMPTY_DIRTY);
  const [confirm, setConfirm] = useState<ConfirmKind | null>(null);
  const dialogRef = useRef<HTMLDialogElement | null>(null);

  useEffect(() => {
    const dialog = dialogRef.current;
    const previous = document.activeElement instanceof HTMLElement ? document.activeElement : null;
    if (dialog && !dialog.open) dialog.showModal();
    return () => {
      if (dialog?.open) dialog.close();
      previous?.focus();
    };
  }, []);

  const markDirty = useCallback((section: SettingsSection, value: boolean) => {
    setDirtyMap((prev) =>
      prev[section] === value ? prev : { ...prev, [section]: value },
    );
  }, []);

  const anyDirty = Object.values(dirtyMap).some(Boolean);

  const requestClose = () => {
    if (settings.pending) return;
    if (anyDirty) {
      setConfirm('close');
      return;
    }
    onClose();
  };

  const reloadNow = () => {
    setDirtyMap(EMPTY_DIRTY);
    setConfirm(null);
    void settings.load();
  };

  const requestReload = () => {
    if (settings.pending) return;
    if (anyDirty) {
      setConfirm('reload');
      return;
    }
    reloadNow();
  };

  const ready = settings.status === 'ready' && settings.snapshot !== null;
  const snapshot = settings.snapshot;

  useEffect(() => {
    if (!ready) return;
    const heading = document.getElementById(`settings-heading-${active}`);
    if (heading instanceof HTMLElement) {
      heading.focus();
      return;
    }
    const section = document.querySelector<HTMLElement>('.settings-section:not([hidden])');
    section?.querySelector<HTMLElement>('button, input, select, textarea, [tabindex]')?.focus();
  }, [active, ready, settings.resetKey]);

  return (
    <>
      <dialog
        ref={dialogRef}
        className="settings-dialog"
        aria-labelledby="settings-dialog-title"
        onCancel={(event) => {
          event.preventDefault();
          requestClose();
        }}
        onClick={(event) => {
          if (event.target === event.currentTarget) requestClose();
        }}
      >
        <div className="settings-shell">
          <header className="settings-header">
            <h1 id="settings-dialog-title" className="settings-title">
              Settings
            </h1>
            <button
              type="button"
              className="icon-btn ghost-icon-btn"
              disabled={settings.pending}
              title="Close settings"
              aria-label="Close settings"
              onClick={requestClose}
            >
              <X size={16} />
            </button>
          </header>

          {!ready && settings.status !== 'error' && (
            <div className="settings-state" role="status">
              <RefreshCw size={18} className="spin" />
              <span>Loading settings…</span>
            </div>
          )}

          {settings.status === 'error' && (
            <div className="settings-state">
              <h2 className="settings-state-title">Couldn&apos;t load settings</h2>
              <div className="settings-state-error" role="alert">
                {settings.error}
              </div>
              <div className="settings-state-actions">
                <button
                  type="button"
                  className="settings-btn settings-btn-primary"
                  onClick={() => void settings.load()}
                >
                  Retry
                </button>
                <button
                  type="button"
                  className="settings-btn settings-btn-secondary"
                  onClick={onClose}
                >
                  Close
                </button>
              </div>
            </div>
          )}

          {ready && snapshot && (
            <div className="settings-body">
              <nav className="settings-nav" aria-label="Settings sections">
                {SECTIONS.map((section) => {
                  const current = active === section.id;
                  const showRestart =
                    section.id === 'server' && snapshot.server.restart_required;
                  return (
                    <button
                      key={section.id}
                      type="button"
                      className={`settings-tab${current ? ' active' : ''}`}
                      aria-current={current ? 'page' : undefined}
                      disabled={settings.pending}
                      onClick={() => setActive(section.id)}
                    >
                      <span className="settings-tab-label">{section.label}</span>
                      {showRestart && (
                        <span className="settings-tab-warning">
                          <AlertTriangle size={13} aria-hidden="true" />
                          <span className="settings-sr-only">Restart required</span>
                        </span>
                      )}
                      {dirtyMap[section.id] && (
                        <>
                          <span className="settings-tab-dot" aria-hidden="true" />
                          <span className="settings-sr-only">Unsaved changes</span>
                        </>
                      )}
                    </button>
                  );
                })}
              </nav>

              <div className="settings-content">
                {settings.stale && (
                  <div className="settings-stale">
                    <div className="settings-stale-banner">
                      <AlertTriangle
                        size={14}
                        className="settings-notice-icon"
                        aria-hidden="true"
                      />
                      <span className="settings-stale-text" role="status">
                        Settings changed on disk or in another tab. Reload to continue.
                      </span>
                      <button
                        type="button"
                        className="settings-btn settings-btn-secondary"
                        disabled={settings.pending}
                        onClick={requestReload}
                      >
                        Reload settings
                      </button>
                    </div>
                  </div>
                )}
                {!canMutate && (
                  <div className="settings-stream-notice" role="status">
                    Settings can&apos;t be changed while a response is streaming.
                  </div>
                )}

                <div
                  className="settings-section"
                  hidden={active !== 'providers'}
                  key={`providers-${settings.resetKey}`}
                >
                  <SettingsProviders
                    snapshot={snapshot}
                    actions={settings.actions}
                    pending={settings.pending}
                    saving={settings.pendingKind === 'provider'}
                    stale={settings.stale}
                    canMutate={canMutate}
                    discoveryErrors={discoveryErrors}
                    onDirtyChange={(dirty) => markDirty('providers', dirty)}
                    onNavigate={setActive}
                  />
                </div>
                <div
                  className="settings-section"
                  hidden={active !== 'models'}
                  key={`models-${settings.resetKey}`}
                >
                  <SettingsModels
                    snapshot={snapshot}
                    actions={settings.actions}
                    pending={settings.pending}
                    saving={settings.pendingKind === 'model'}
                    stale={settings.stale}
                    canMutate={canMutate}
                    onDirtyChange={(dirty) => markDirty('models', dirty)}
                    onNavigate={setActive}
                  />
                </div>
                <div
                  className="settings-section"
                  hidden={active !== 'agent'}
                  key={`agent-${settings.resetKey}`}
                >
                  <SettingsAgent
                    snapshot={snapshot}
                    modelOptions={modelOptions}
                    actions={settings.actions}
                    pending={settings.pending}
                    saving={settings.pendingKind === 'agent'}
                    stale={settings.stale}
                    canMutate={canMutate}
                    onDirtyChange={(dirty) => markDirty('agent', dirty)}
                  />
                </div>
                <div
                  className="settings-section"
                  hidden={active !== 'tools'}
                  key={`tools-${settings.resetKey}`}
                >
                  <SettingsTools
                    snapshot={snapshot}
                    actions={settings.actions}
                    pending={settings.pending}
                    saving={settings.pendingKind === 'tools'}
                    stale={settings.stale}
                    canMutate={canMutate}
                    onDirtyChange={(dirty) => markDirty('tools', dirty)}
                  />
                </div>
                <div
                  className="settings-section"
                  hidden={active !== 'server'}
                  key={`server-${settings.resetKey}`}
                >
                  <SettingsServer
                    snapshot={snapshot}
                    actions={settings.actions}
                    pending={settings.pending}
                    saving={settings.pendingKind === 'server'}
                    stale={settings.stale}
                    canMutate={canMutate}
                    onDirtyChange={(dirty) => markDirty('server', dirty)}
                  />
                </div>
              </div>
            </div>
          )}
        </div>
      </dialog>

      {confirm === 'close' && (
        <ConfirmDialog
          title="Discard unsaved changes?"
          message="You have unsaved changes. Closing settings will discard them."
          pending={settings.pending}
          actions={[
            { label: 'Keep editing', variant: 'secondary', onClick: () => setConfirm(null) },
            {
              label: 'Discard changes',
              variant: 'danger',
              onClick: () => {
                setConfirm(null);
                onClose();
              },
            },
          ]}
          onClose={() => setConfirm(null)}
        />
      )}
      {confirm === 'reload' && (
        <ConfirmDialog
          title="Discard unsaved changes?"
          message="Reloading settings discards unsaved changes in every section."
          pending={settings.pending}
          actions={[
            { label: 'Cancel', variant: 'secondary', onClick: () => setConfirm(null) },
            { label: 'Reload settings', variant: 'primary', onClick: reloadNow },
          ]}
          onClose={() => setConfirm(null)}
        />
      )}
    </>
  );
}
