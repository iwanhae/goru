import { useState, type FormEvent } from 'react';
import {
  isNonLoopbackAddr,
  isServerDraftDirty,
  serverDraftFromSettings,
  serverUpdateBody,
} from '../state/settings';
import type { FieldErrors, SettingsActions } from '../state/settingsDrafts';
import type { SettingsMutationFailure, SettingsSnapshot } from '../state/types';
import {
  Field,
  Notice,
  TextInput,
} from './SettingsForm';
import { FormFooter, focusFirstInvalidField, type FormStatus } from './SettingsFooter';
import { useDirtyReporter } from './useDirtyReporter';

interface SettingsServerProps {
  snapshot: SettingsSnapshot;
  actions: SettingsActions;
  pending: boolean;
  saving: boolean;
  stale: boolean;
  canMutate: boolean;
  onDirtyChange: (dirty: boolean) => void;
}

const FIELD_IDS = { addr: 'server-addr' };

export function SettingsServer({
  snapshot,
  actions,
  pending,
  saving,
  stale,
  canMutate,
  onDirtyChange,
}: SettingsServerProps) {
  const [draft, setDraft] = useState(() => serverDraftFromSettings(snapshot.server));
  const [fieldErrors, setFieldErrors] = useState<FieldErrors>({});
  const [serverError, setServerError] = useState<SettingsMutationFailure | null>(null);
  const [saved, setSaved] = useState(false);
  const [banner, setBanner] = useState<string | null>(null);
  const dirty = isServerDraftDirty(draft, snapshot.server);
  useDirtyReporter(dirty, onDirtyChange);

  const errorFor = (field: string) =>
    fieldErrors[field] ?? (serverError?.field === field ? serverError.message : undefined);

  const updateDraft = (next: string) => {
    setDraft(next);
    setFieldErrors({});
    setServerError(null);
    setSaved(false);
    setBanner(null);
  };

  const discardChanges = () => {
    setDraft(serverDraftFromSettings(snapshot.server));
    setFieldErrors({});
    setServerError(null);
    setSaved(false);
    setBanner(null);
  };

  const handleSubmit = async (event: FormEvent) => {
    event.preventDefault();
    if (pending || stale || !canMutate) return;
    setFieldErrors({});
    setServerError(null);
    setSaved(false);
    setBanner(null);
    const result = serverUpdateBody(draft, snapshot.revision);
    if (!result.ok) {
      setFieldErrors(result.errors);
      focusFirstInvalidField(result.errors, FIELD_IDS);
      return;
    }
    const outcome = await actions.saveServer(result.body);
    if (!outcome.ok) {
      setServerError(outcome.failure);
      return;
    }
    const nextServer = outcome.snapshot.server;
    setDraft(serverDraftFromSettings(nextServer));
    setSaved(true);
    setBanner(
      nextServer.restart_required
        ? `Saved. Restart goru to listen on ${nextServer.addr}. This server is still listening on ${nextServer.active_addr}.`
        : 'Saved.',
    );
  };

  const status: FormStatus = saving
    ? 'saving'
    : serverError
      ? 'error'
      : dirty
        ? 'dirty'
        : saved
          ? 'saved'
          : 'idle';

  const nonLoopback = draft.trim() !== '' && isNonLoopbackAddr(draft);

  return (
    <form className="settings-form" onSubmit={(event) => void handleSubmit(event)} noValidate>
      <fieldset className="settings-form-fieldset" disabled={pending}>
        <div className="settings-form-scroll">
          <div className="settings-form-grid">
            <h2 id="settings-heading-server" className="settings-section-title" tabIndex={-1}>
              Server
            </h2>
            {serverError && <Notice tone="danger">{serverError.message}</Notice>}
          {banner && <Notice tone="success">{banner}</Notice>}
          {snapshot.server.restart_required && (
            <Notice tone="warning">
              Saved address {snapshot.server.addr} takes effect after restarting goru. This
              server is still listening on {snapshot.server.active_addr}.
            </Notice>
          )}
          <div className="settings-readonly">
            Current process listening on{' '}
            <span className="settings-mono">{snapshot.server.active_addr}</span>
          </div>
          <Field
            label="Listen address"
            htmlFor="server-addr"
            help="Use host:port, for example 127.0.0.1:8080 or [::1]:8080."
            error={errorFor('addr')}
          >
            <TextInput
              id="server-addr"
              value={draft}
              mono
              invalid={Boolean(errorFor('addr'))}
              onChange={updateDraft}
            />
          </Field>
            {nonLoopback && (
              <Notice tone="warning">
                Binding to a non-loopback address exposes goru to your network. goru has no
                authentication.
              </Notice>
            )}
          </div>
        </div>
      </fieldset>
      <FormFooter
        status={status}
        error={serverError?.message}
        dirty={dirty}
        pending={pending}
        canMutate={canMutate}
        stale={stale}
        saveLabel="Save changes"
        onDiscard={discardChanges}
      />
    </form>
  );
}
