import {
  isNonLoopbackAddr,
  serverSavedMessage,
  serverUpdateBody,
} from '../state/settingsServer';
import { Field, Notice, TextInput } from './SettingsForm';
import { SettingsFormFrame } from './SettingsFormChrome';
import { useSettingsContext } from './SettingsContext';
import { useSettingsForm } from './useSettingsForm';

const FIELD_IDS = { addr: 'server-addr' };

export function SettingsServer() {
  const { snapshot, state, dispatchDraft, actions } = useSettingsContext();
  const { draft, feedback } = state.server;
  const form = useSettingsForm({
    section: 'server',
    draft,
    feedback,
    validate: serverUpdateBody,
    submit: (body, revision) => actions.saveServer(body, revision),
    fieldIds: () => FIELD_IDS,
    changeDraft: (next) => dispatchDraft({ type: 'updateServerDraft', draft: next }),
    changeFeedback: (update) => dispatchDraft({ type: 'updateServerFeedback', update }),
    discard: () => dispatchDraft({ type: 'discardServerDraft' }),
  });

  const updateDraft = form.updateDraft;
  const errorFor = form.errorFor;
  const nonLoopback = draft.trim() !== '' && isNonLoopbackAddr(draft);

  return (
    <SettingsFormFrame
      pending={form.pending}
      onSubmit={form.handleSubmit}
      footer={form.footerProps}
    >
      <h2 id="settings-heading-server" className="settings-section-title" tabIndex={-1}>
        Server
      </h2>
      {feedback.serverError && <Notice tone="danger">{feedback.serverError.message}</Notice>}
      {feedback.saved && <Notice tone="success">{serverSavedMessage(snapshot.server)}</Notice>}
      {snapshot.server.restart_required && (
        <Notice tone="warning">
          Saved address {snapshot.server.addr} takes effect after restarting goru. This server is
          still listening on {snapshot.server.active_addr}.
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
    </SettingsFormFrame>
  );
}
