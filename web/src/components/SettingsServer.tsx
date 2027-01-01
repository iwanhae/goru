import {
  isNonLoopbackAddr,
  serverSavedMessage,
  serverUpdateBody,
} from '../state/settingsServer';
import type { SettingsActions } from '../state/settingsDrafts';
import type { SettingsSnapshot } from '../state/settingsTypes';
import { Field, Notice, TextInput } from './SettingsForm';
import { FormFooter } from './SettingsFooter';
import { useSettingsDrafts } from './SettingsDraftContext';
import { useSettingsForm } from './useSettingsForm';

interface SettingsServerProps {
  snapshot: SettingsSnapshot;
  actions: SettingsActions;
  pending: boolean;
  saving: boolean;
  stale: boolean;
  canMutate: boolean;
}

const FIELD_IDS = { addr: 'server-addr' };

export function SettingsServer({
  snapshot,
  actions,
  pending,
  saving,
  stale,
  canMutate,
}: SettingsServerProps) {
  const { state, dispatchDraft, dirty } = useSettingsDrafts();
  const { draft, feedback } = state.server;
  const dirtySection = dirty.server;
  const form = useSettingsForm({
    draft,
    feedback,
    dirty: dirtySection,
    saving,
    pending,
    stale,
    canMutate,
    revision: snapshot.revision,
    validate: serverUpdateBody,
    submit: (body, revision) => actions.saveServer(body, revision),
    fieldIds: () => FIELD_IDS,
    changeDraft: (next) => dispatchDraft({ type: 'updateServerDraft', draft: next }),
    changeFeedback: (next) => dispatchDraft({ type: 'setServerFeedback', feedback: next }),
    discard: () => dispatchDraft({ type: 'discardServerDraft' }),
  });

  const updateDraft = form.updateDraft;
  const errorFor = form.errorFor;
  const nonLoopback = draft.trim() !== '' && isNonLoopbackAddr(draft);

  return (
    <form className="settings-form" onSubmit={(event) => void form.handleSubmit(event)} noValidate>
      <fieldset className="settings-form-fieldset" disabled={pending}>
        <div className="settings-form-scroll">
          <div className="settings-form-grid">
            <h2 id="settings-heading-server" className="settings-section-title" tabIndex={-1}>
              Server
            </h2>
            {feedback.serverError && <Notice tone="danger">{feedback.serverError.message}</Notice>}
            {feedback.saved && <Notice tone="success">{serverSavedMessage(snapshot.server)}</Notice>}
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
        status={form.status}
        error={feedback.serverError?.message}
        dirty={dirtySection}
        pending={pending}
        canMutate={canMutate}
        stale={stale}
        saveLabel="Save changes"
        onDiscard={form.discardChanges}
      />
    </form>
  );
}
