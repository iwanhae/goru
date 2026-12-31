import { useEffect, useRef, useState } from 'react';
import {
  modelDeleteBlocker,
  modelDeleteSessionWarning,
} from '../state/settings';
import type { DeleteBlocker, SettingsActions } from '../state/settingsDrafts';
import type {
  ModelAliasSettings,
  SettingsSection,
  SettingsSnapshot,
} from '../state/types';
import { ConfirmDialog, type ConfirmAction } from './ConfirmDialog';
import { Notice } from './SettingsForm';
import { SettingsModelForm } from './SettingsModelForm';

interface SettingsModelsProps {
  snapshot: SettingsSnapshot;
  actions: SettingsActions;
  pending: boolean;
  saving: boolean;
  stale: boolean;
  canMutate: boolean;
  onDirtyChange: (dirty: boolean) => void;
  onNavigate: (section: SettingsSection) => void;
}

type View = { kind: 'list' } | { kind: 'create' } | { kind: 'edit'; alias: string };
type DeleteDialog =
  | { kind: 'blocker'; model: ModelAliasSettings; blocker: DeleteBlocker }
  | { kind: 'confirm'; model: ModelAliasSettings; warning: string | null };

interface Banner {
  message: string;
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
  onDirtyChange,
  onNavigate,
}: SettingsModelsProps) {
  const [view, setView] = useState<View>({ kind: 'list' });
  const [banner, setBanner] = useState<Banner | null>(null);
  const [deleteDialog, setDeleteDialog] = useState<DeleteDialog | null>(null);
  const [deleting, setDeleting] = useState(false);
  const [deleteError, setDeleteError] = useState<string | null>(null);
  const [focusListTick, setFocusListTick] = useState(0);
  const headingRef = useRef<HTMLHeadingElement | null>(null);
  const prevViewRef = useRef(view.kind);
  const editing =
    view.kind === 'edit' ? snapshot.models.find((item) => item.alias === view.alias) ?? null : null;

  useEffect(() => {
    const previousKind = prevViewRef.current;
    prevViewRef.current = view.kind;
    if (view.kind === 'list' && (previousKind !== 'list' || focusListTick > 0)) {
      headingRef.current?.focus();
    }
  }, [view.kind, focusListTick]);

  if (view.kind === 'create' || (view.kind === 'edit' && editing)) {
    return (
      <SettingsModelForm
        key={view.kind === 'edit' ? `edit-${view.alias}` : 'create'}
        model={view.kind === 'edit' ? editing : null}
        snapshot={snapshot}
        actions={actions}
        pending={pending}
        saving={saving}
        stale={stale}
        canMutate={canMutate}
        onCancel={() => setView({ kind: 'list' })}
        onDirtyChange={onDirtyChange}
        onSaved={(alias) => {
          setBanner({ message: `Model alias "${alias}" saved.` });
          setView({ kind: 'list' });
        }}
      />
    );
  }

  const askDelete = (model: ModelAliasSettings) => {
    setDeleteError(null);
    const blocker = modelDeleteBlocker(model);
    if (blocker) {
      setDeleteDialog({ kind: 'blocker', model, blocker });
      return;
    }
    setDeleteDialog({
      kind: 'confirm',
      model,
      warning: modelDeleteSessionWarning(model),
    });
  };

  const confirmDelete = async (model: ModelAliasSettings) => {
    if (deleting || pending || stale) return;
    setDeleting(true);
    setDeleteError(null);
    const outcome = await actions.deleteModel(model.alias, snapshot.revision);
    setDeleting(false);
    if (outcome.ok) {
      setDeleteDialog(null);
      setBanner({ message: `Model alias "${model.alias}" deleted.` });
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

  const deleteActions = (): ConfirmAction[] => {
    if (!deleteDialog) return [];
    if (deleteDialog.kind === 'blocker') {
      const actionsList: ConfirmAction[] = deleteDialog.blocker.actions.map((action) =>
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
      actionsList.push({
        label: 'Close',
        variant: 'primary',
        onClick: () => setDeleteDialog(null),
      });
      return actionsList;
    }
    const target = deleteDialog.model;
    return [
      { label: 'Cancel', variant: 'secondary', onClick: () => setDeleteDialog(null) },
      {
        label: 'Delete model alias',
        variant: 'danger',
        disabled: stale,
        onClick: () => void confirmDelete(target),
      },
    ];
  };

  const startCreate = () => {
    setBanner(null);
    setView({ kind: 'create' });
  };

  const hasProviders = snapshot.providers.length > 0;

  return (
    <div className="settings-panel">
      <div className="settings-list-scroll">
        <div className="settings-view-header">
          <h2
            ref={headingRef}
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

        {banner && (
          <div className="settings-banner-stack">
            <Notice tone="success">{banner.message}</Notice>
          </div>
        )}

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
                      setBanner(null);
                      setView({ kind: 'edit', alias: model.alias });
                    }}
                  >
                    Edit
                  </button>
                  <button
                    type="button"
                    className="settings-btn settings-btn-ghost settings-btn-danger-text"
                    disabled={pending || stale || !canMutate}
                    onClick={() => askDelete(model)}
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
              : `Delete model alias "${deleteDialog.model.alias}"?`
          }
          message={
            deleteDialog.kind === 'blocker'
              ? deleteDialog.blocker.message
              : deleteDialog.warning ?? 'This removes the model alias from your settings.'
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
