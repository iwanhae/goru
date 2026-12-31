import { useEffect, useRef, useState } from 'react';
import { AlertTriangle } from 'lucide-react';
import {
  apiKeySummary,
  oauthAccountSummary,
  providerDeleteBlocker,
  providerDeleteSessionWarning,
} from '../state/settings';
import type { DeleteBlocker, SettingsActions } from '../state/settingsDrafts';
import type {
  DiscoveryError,
  ProviderSettings,
  SettingsSection,
  SettingsSnapshot,
} from '../state/types';
import { ConfirmDialog, type ConfirmAction } from './ConfirmDialog';
import { Notice } from './SettingsForm';
import { SettingsProviderForm } from './SettingsProviderForm';

interface SettingsProvidersProps {
  snapshot: SettingsSnapshot;
  actions: SettingsActions;
  pending: boolean;
  saving: boolean;
  stale: boolean;
  canMutate: boolean;
  discoveryErrors: DiscoveryError[];
  onDirtyChange: (dirty: boolean) => void;
  onNavigate: (section: SettingsSection) => void;
}

type View = { kind: 'list' } | { kind: 'create' } | { kind: 'edit'; name: string };
type DeleteDialog =
  | { kind: 'blocker'; provider: ProviderSettings; blocker: DeleteBlocker }
  | { kind: 'confirm'; provider: ProviderSettings; warning: string | null };

interface Banner {
  message: string;
  hint?: string;
}

export function SettingsProviders({
  snapshot,
  actions,
  pending,
  saving,
  stale,
  canMutate,
  discoveryErrors,
  onDirtyChange,
  onNavigate,
}: SettingsProvidersProps) {
  const [view, setView] = useState<View>({ kind: 'list' });
  const [banner, setBanner] = useState<Banner | null>(null);
  const [deleteDialog, setDeleteDialog] = useState<DeleteDialog | null>(null);
  const [deleting, setDeleting] = useState(false);
  const [deleteError, setDeleteError] = useState<string | null>(null);
  const [focusListTick, setFocusListTick] = useState(0);
  const headingRef = useRef<HTMLHeadingElement | null>(null);
  const prevViewRef = useRef(view.kind);
  const editing =
    view.kind === 'edit' ? snapshot.providers.find((item) => item.name === view.name) ?? null : null;

  useEffect(() => {
    const previousKind = prevViewRef.current;
    prevViewRef.current = view.kind;
    if (view.kind === 'list' && (previousKind !== 'list' || focusListTick > 0)) {
      headingRef.current?.focus();
    }
  }, [view.kind, focusListTick]);

  if (view.kind === 'create' || (view.kind === 'edit' && editing)) {
    return (
      <SettingsProviderForm
        key={view.kind === 'edit' ? `edit-${view.name}` : 'create'}
        provider={view.kind === 'edit' ? editing : null}
        snapshot={snapshot}
        actions={actions}
        pending={pending}
        saving={saving}
        stale={stale}
        canMutate={canMutate}
        onCancel={() => setView({ kind: 'list' })}
        onDirtyChange={onDirtyChange}
        onSaved={({ name, autoDiscover, authMethod, needsOAuthSignIn }) => {
          if (authMethod === 'oauth' && needsOAuthSignIn) {
            setBanner({
              message: `Provider "${name}" saved. Edit it and sign in with your OpenCode account before model discovery works.`,
            });
          } else {
            setBanner({
              message: `Provider "${name}" saved. Refreshing models…`,
              hint: autoDiscover
                ? undefined
                : 'Auto-discover is off. Add model aliases in Models to use this provider.',
            });
          }
          setView({ kind: 'list' });
        }}
      />
    );
  }

  const askDelete = (provider: ProviderSettings) => {
    setDeleteError(null);
    const blocker = providerDeleteBlocker(provider, snapshot.providers);
    if (blocker) {
      setDeleteDialog({ kind: 'blocker', provider, blocker });
      return;
    }
    setDeleteDialog({
      kind: 'confirm',
      provider,
      warning: providerDeleteSessionWarning(provider),
    });
  };

  const deleteActions = (): ConfirmAction[] => {
    if (!deleteDialog) return [];
    if (deleteDialog.kind === 'blocker') {
      const actions: ConfirmAction[] = deleteDialog.blocker.actions.map((action) =>
        action === 'models'
          ? {
              label: 'Open Models',
              variant: 'secondary',
              onClick: () => {
                setDeleteDialog(null);
                onNavigate('models');
              },
            }
          : {
              label: 'Open Agent settings',
              variant: 'secondary',
              onClick: () => {
                setDeleteDialog(null);
                onNavigate('agent');
              },
            },
      );
      actions.push({
        label: 'Close',
        variant: 'primary',
        onClick: () => setDeleteDialog(null),
      });
      return actions;
    }
    const provider = deleteDialog.provider;
    return [
      { label: 'Cancel', variant: 'secondary', onClick: () => setDeleteDialog(null) },
      {
        label: 'Delete provider',
        variant: 'danger',
        disabled: stale,
        onClick: () => void confirmDelete(provider),
      },
    ];
  };

  const confirmDelete = async (provider: ProviderSettings) => {
    if (deleting || pending || stale) return;
    setDeleting(true);
    setDeleteError(null);
    const outcome = await actions.deleteProvider(provider.name, snapshot.revision);
    setDeleting(false);
    if (outcome.ok) {
      setDeleteDialog(null);
      setBanner({ message: `Provider "${provider.name}" deleted.` });
      setFocusListTick((tick) => tick + 1);
      return;
    }
    if (outcome.failure.code === 'revision_conflict') {
      setDeleteDialog(null);
      setDeleteError(null);
      return;
    }
    setDeleteError(outcome.failure.message);
  };

  return (
    <div className="settings-panel">
      <div className="settings-list-scroll">
        <div className="settings-view-header">
          <h2
            ref={headingRef}
            id="settings-heading-providers"
            className="settings-section-title"
            tabIndex={-1}
          >
            Providers
          </h2>
          {snapshot.providers.length > 0 && (
            <button
              type="button"
              className="settings-btn settings-btn-primary"
              disabled={pending || stale}
              onClick={() => {
                setBanner(null);
                setView({ kind: 'create' });
              }}
            >
              Add provider
            </button>
          )}
        </div>

        {banner && (
          <div className="settings-banner-stack">
            <Notice tone="success">{banner.message}</Notice>
            {banner.hint && <Notice tone="info">{banner.hint}</Notice>}
          </div>
        )}

        {snapshot.providers.length === 0 ? (
          <div className="settings-empty">
            <p className="settings-empty-text">No providers configured.</p>
            <button
              type="button"
              className="settings-btn settings-btn-primary"
              disabled={pending || stale}
              onClick={() => {
                setBanner(null);
                setView({ kind: 'create' });
              }}
            >
              Add provider
            </button>
          </div>
        ) : (
          snapshot.providers.map((provider) => {
            const key = apiKeySummary(provider.api_key);
            const isOAuth = provider.auth_method === 'oauth';
            const summary = isOAuth ? oauthAccountSummary(provider.oauth) : key.text;
            const errors = discoveryErrors
              .filter((item) => item.provider === provider.name)
              .map((item) => item.error);
            return (
              <div className="settings-row" key={provider.name}>
                <div className="settings-row-main">
                  <div className="settings-row-title">
                    <span className="settings-row-name">{provider.name}</span>
                    <span className="tag settings-tag">{provider.type}</span>
                    <span className="tag settings-tag">
                      Auto-discover {provider.auto_discover ? 'on' : 'off'}
                    </span>
                  </div>
                  <div className="settings-row-meta">
                    {provider.base_url && (
                      <span className="settings-mono">{provider.base_url}</span>
                    )}
                    <span>{summary}</span>
                    <span>
                      {provider.model_aliases.length} model{' '}
                      {provider.model_aliases.length === 1 ? 'alias' : 'aliases'}
                    </span>
                  </div>
                  {!isOAuth && key.warning && (
                    <div className="settings-row-warning">
                      <AlertTriangle size={12} />
                      <span>{key.warning}</span>
                    </div>
                  )}
                  {errors.length > 0 && (
                    <div className="settings-row-warning">
                      <AlertTriangle size={12} />
                      <span>{errors.join('; ')}</span>
                    </div>
                  )}
                </div>
                <div className="settings-row-actions">
                  <button
                    type="button"
                    className="settings-btn settings-btn-ghost"
                    disabled={pending || stale}
                    onClick={() => {
                      setBanner(null);
                      setView({ kind: 'edit', name: provider.name });
                    }}
                  >
                    Edit
                  </button>
                  <button
                    type="button"
                    className="settings-btn settings-btn-ghost settings-btn-danger-text"
                    disabled={pending || stale || !canMutate}
                    onClick={() => askDelete(provider)}
                  >
                    Delete
                  </button>
                </div>
              </div>
            );
          })
        )}
      </div>

      {deleteDialog && (
        <ConfirmDialog
          title={
            deleteDialog.kind === 'blocker'
              ? deleteDialog.blocker.title
              : `Delete provider "${deleteDialog.provider.name}"?`
          }
          message={
            deleteDialog.kind === 'blocker'
              ? deleteDialog.blocker.message
              : deleteDialog.warning ?? 'This removes the provider from your settings.'
          }
          actions={deleteActions()}
          pending={deleteDialog.kind === 'confirm' ? deleting || pending : pending}
          error={deleteDialog.kind === 'confirm' ? deleteError : null}
          onClose={() => {
            setDeleteDialog(null);
            setDeleteError(null);
          }}
        />
      )}
    </div>
  );
}
