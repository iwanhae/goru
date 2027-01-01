import { deleteSessionWarning, modelDeleteBlocker } from '../state/settingsDelete';
import type { SettingsActions } from '../state/settingsDrafts';
import type {
  ModelAliasSettings,
  SettingsSection,
  SettingsSnapshot,
} from '../state/settingsTypes';
import { SettingsModelForm } from './SettingsModelForm';
import {
  SettingsDeleteDialog,
  SettingsResourceBanner,
} from './SettingsResourceSurface';
import { useSettingsDrafts } from './SettingsDraftContext';
import { useSettingsResourceList } from './useSettingsResourceList';

interface SettingsModelsProps {
  snapshot: SettingsSnapshot;
  actions: SettingsActions;
  pending: boolean;
  saving: boolean;
  stale: boolean;
  canMutate: boolean;
  onNavigate: (section: SettingsSection) => void;
}

function contextLabel(value: number): string {
  return value === 0 ? 'Auto' : value.toLocaleString('en-US');
}

export function SettingsModels({
  snapshot,
  actions,
  pending,
  saving,
  stale,
  canMutate,
  onNavigate,
}: SettingsModelsProps) {
  const { state, dispatchDraft } = useSettingsDrafts();
  const editor = state.models;
  const editing =
    editor?.target ? snapshot.models.find((item) => item.alias === editor.target) ?? null : null;
  const formOpen = Boolean(editor && (editor.target === null || editing));
  const resource = useSettingsResourceList<ModelAliasSettings>({
    revision: snapshot.revision,
    pending,
    stale,
    editorOpen: formOpen,
    noun: 'model alias',
    fallbackMessage: 'This removes the model alias from your settings.',
    getKey: (model) => model.alias,
    blockerFor: (model) => modelDeleteBlocker(model),
    warningFor: (model) => deleteSessionWarning(model.session_count, 'model'),
    deleteResource: (model, revision) => actions.deleteModel(model.alias, revision),
    onNavigate,
  });

  if (formOpen && editor) {
    return (
      <SettingsModelForm
        model={editor.target === null ? null : editing}
        editor={editor}
        snapshot={snapshot}
        actions={actions}
        pending={pending}
        saving={saving}
        stale={stale}
        canMutate={canMutate}
        onCancel={() => dispatchDraft({ type: 'closeModelEditor' })}
        onSaved={(alias) => {
          resource.showBanner({ message: `Model alias "${alias}" saved.` });
          dispatchDraft({ type: 'closeModelEditor' });
        }}
      />
    );
  }

  const startCreate = () => {
    resource.clearBanner();
    dispatchDraft({ type: 'openModelEditor', target: null });
  };

  const hasProviders = snapshot.providers.length > 0;

  return (
    <div className="settings-panel">
      <div className="settings-list-scroll">
        <div className="settings-view-header">
          <h2
            ref={resource.headingRef}
            id="settings-heading-models"
            className="settings-section-title"
            tabIndex={-1}
          >
            Models
          </h2>
          {snapshot.models.length > 0 && hasProviders && (
            <button
              type="button"
              className="settings-btn settings-btn-primary"
              disabled={pending || stale}
              onClick={startCreate}
            >
              Add model alias
            </button>
          )}
        </div>

        <SettingsResourceBanner banner={resource.banner} />

        {!hasProviders ? (
          <div className="settings-empty">
            <p className="settings-empty-text">Add a provider before creating a model alias.</p>
            <button
              type="button"
              className="settings-btn settings-btn-primary"
              onClick={() => onNavigate('providers')}
            >
              Go to Providers
            </button>
          </div>
        ) : snapshot.models.length === 0 ? (
          <div className="settings-empty">
            <p className="settings-empty-text">No model aliases yet.</p>
            <button
              type="button"
              className="settings-btn settings-btn-primary"
              disabled={pending || stale}
              onClick={startCreate}
            >
              Add model alias
            </button>
          </div>
        ) : (
          snapshot.models.map((model) => {
            const isDefault = model.referenced_by.includes('agent.default_model');
            const isCompaction = model.referenced_by.includes('agent.compaction.model');
            return (
              <div className="settings-row" key={model.alias}>
                <div className="settings-row-main">
                  <div className="settings-row-title">
                    <span className="settings-row-name">{model.alias}</span>
                    {model.name && model.name !== model.alias && (
                      <span className="settings-row-display">{model.name}</span>
                    )}
                    {isDefault && <span className="tag settings-tag highlight">Default</span>}
                    {isCompaction && <span className="tag settings-tag highlight">Compaction</span>}
                  </div>
                  <div className="settings-row-meta">
                    <span className="settings-mono">
                      {model.provider} / {model.model}
                    </span>
                    <span>Context: {contextLabel(model.context_window)}</span>
                  </div>
                </div>
                <div className="settings-row-actions">
                  <button
                    type="button"
                    className="settings-btn settings-btn-ghost"
                    disabled={pending || stale}
                    onClick={() => {
                      resource.clearBanner();
                      dispatchDraft({ type: 'openModelEditor', target: model.alias });
                    }}
                  >
                    Edit
                  </button>
                  <button
                    type="button"
                    className="settings-btn settings-btn-ghost settings-btn-danger-text"
                    disabled={pending || stale || !canMutate}
                    onClick={() => resource.askDelete(model)}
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
