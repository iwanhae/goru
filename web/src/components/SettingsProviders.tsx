import { AlertTriangle } from 'lucide-react';
import { apiKeySummary, deleteSessionWarning, providerDeleteBlocker } from '../state/settingsDelete';
import { oauthAccountSummary } from '../state/settingsOAuth';
import type { SettingsActions } from '../state/settingsDrafts';
import type {
  ProviderSettings,
  SettingsSection,
  SettingsSnapshot,
} from '../state/settingsTypes';
import type { DiscoveryError } from '../state/types';
import { SettingsProviderForm } from './SettingsProviderForm';
import {
  SettingsDeleteDialog,
  SettingsResourceBanner,
} from './SettingsResourceSurface';
import { useSettingsDrafts } from './SettingsDraftContext';
import { useSettingsResourceList } from './useSettingsResourceList';

interface SettingsProvidersProps {
  snapshot: SettingsSnapshot;
  actions: SettingsActions;
  pending: boolean;
  saving: boolean;
  stale: boolean;
  canMutate: boolean;
  discoveryErrors: DiscoveryError[];
  onNavigate: (section: SettingsSection) => void;
}

export function SettingsProviders({
  snapshot,
  actions,
  pending,
  saving,
  stale,
  canMutate,
  discoveryErrors,
  onNavigate,
}: SettingsProvidersProps) {
  const { state, dispatchDraft } = useSettingsDrafts();
  const editor = state.providers;
  const editing =
    editor?.target ? snapshot.providers.find((item) => item.name === editor.target) ?? null : null;
  const formOpen = Boolean(editor && (editor.target === null || editing));
  const resource = useSettingsResourceList<ProviderSettings>({
    revision: snapshot.revision,
    pending,
    stale,
    editorOpen: formOpen,
    noun: 'provider',
    fallbackMessage: 'This removes the provider from your settings.',
    getKey: (provider) => provider.name,
    blockerFor: (provider) => providerDeleteBlocker(provider, snapshot.providers),
    warningFor: (provider) => deleteSessionWarning(provider.session_count, 'provider'),
    deleteResource: (provider, revision) => actions.deleteProvider(provider.name, revision),
    onNavigate,
  });

  if (formOpen && editor) {
    return (
      <SettingsProviderForm
        provider={editor.target === null ? null : editing}
        editor={editor}
        snapshot={snapshot}
        actions={actions}
        pending={pending}
        saving={saving}
        stale={stale}
        canMutate={canMutate}
        onCancel={() => dispatchDraft({ type: 'closeProviderEditor' })}
        onSaved={({ name, autoDiscover, authMethod, needsOAuthSignIn }) => {
          if (authMethod === 'oauth' && needsOAuthSignIn) {
            resource.showBanner({
              message: `Provider "${name}" saved. Edit it and sign in with your OpenCode account before model discovery works.`,
            });
          } else {
            resource.showBanner({
              message: `Provider "${name}" saved. Refreshing models…`,
              hint: autoDiscover
                ? undefined
                : 'Auto-discover is off. Add model aliases in Models to use this provider.',
            });
          }
          dispatchDraft({ type: 'closeProviderEditor' });
        }}
      />
    );
  }

  const startCreate = () => {
    resource.clearBanner();
    dispatchDraft({ type: 'openProviderEditor', target: null });
  };

  return (
    <div className="settings-panel">
      <div className="settings-list-scroll">
        <div className="settings-view-header">
          <h2
            ref={resource.headingRef}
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
              onClick={startCreate}
            >
              Add provider
            </button>
          )}
        </div>

        <SettingsResourceBanner banner={resource.banner} />

        {snapshot.providers.length === 0 ? (
          <div className="settings-empty">
            <p className="settings-empty-text">No providers configured.</p>
            <button
              type="button"
              className="settings-btn settings-btn-primary"
              disabled={pending || stale}
              onClick={startCreate}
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
                      resource.clearBanner();
                      dispatchDraft({ type: 'openProviderEditor', target: provider.name });
                    }}
                  >
                    Edit
                  </button>
                  <button
                    type="button"
                    className="settings-btn settings-btn-ghost settings-btn-danger-text"
                    disabled={pending || stale || !canMutate}
                    onClick={() => resource.askDelete(provider)}
                  >
                    Delete
                  </button>
                </div>
              </div>
            );
          })
        )}
      </div>

      <SettingsDeleteDialog
        dialog={resource.deleteDialog}
        actions={resource.deleteActions()}
        pending={resource.deletePending}
        error={resource.deleteError}
        onClose={resource.closeDelete}
      />
    </div>
  );
}
