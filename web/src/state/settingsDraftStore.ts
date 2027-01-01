import { agentDraftFromSettings, isAgentDraftDirty } from './settingsAgent.ts';
import { emptyFormFeedback } from './settingsForm.ts';
import {
  emptyModelAliasDraft,
  isModelAliasDraftDirty,
  modelAliasDraftFromAlias,
} from './settingsModels.ts';
import {
  emptyProviderDraft,
  isProviderDraftDirty,
  providerDraftFromProvider,
} from './settingsProviders.ts';
import { isServerDraftDirty, serverDraftFromSettings } from './settingsServer.ts';
import { isToolsDraftDirty, toolsDraftFromSettings } from './settingsTools.ts';
import type {
  FormFeedback,
  FormFeedbackUpdate,
  FormState,
  ModelEditorState,
  ProviderEditorState,
  SettingsDraftAction,
  SettingsDraftState,
} from './settingsDrafts.ts';
import type {
  ModelAliasSettings,
  ProviderSettings,
  SettingsChangeKind,
  SettingsSection,
  SettingsSnapshot,
} from './settingsTypes.ts';

function formState<TDraft>(draft: TDraft): FormState<TDraft> {
  return { draft, feedback: emptyFormFeedback() };
}

function providerBaseline(
  snapshot: SettingsSnapshot,
  target: string | null,
): ProviderSettings | null {
  if (target === null) return null;
  return snapshot.providers.find((item) => item.name === target) ?? null;
}

function modelBaseline(
  snapshot: SettingsSnapshot,
  target: string | null,
): ModelAliasSettings | null {
  if (target === null) return null;
  return snapshot.models.find((item) => item.alias === target) ?? null;
}

function defaultProviderName(snapshot: SettingsSnapshot): string {
  return snapshot.providers[0]?.name ?? '';
}

function providerEditor(
  snapshot: SettingsSnapshot,
  target: string | null,
  feedback: FormFeedback = emptyFormFeedback(),
): ProviderEditorState | null {
  if (target === null) {
    return { target, draft: emptyProviderDraft(), feedback };
  }
  const provider = providerBaseline(snapshot, target);
  if (!provider) return null;
  return { target, draft: providerDraftFromProvider(provider), feedback };
}

function modelEditor(
  snapshot: SettingsSnapshot,
  target: string | null,
  feedback: FormFeedback = emptyFormFeedback(),
): ModelEditorState | null {
  if (target === null) {
    return {
      target,
      draft: emptyModelAliasDraft(defaultProviderName(snapshot)),
      feedback,
    };
  }
  const model = modelBaseline(snapshot, target);
  if (!model) return null;
  return { target, draft: modelAliasDraftFromAlias(model), feedback };
}

function resolveFeedbackUpdate(
  current: FormFeedback,
  update: FormFeedbackUpdate,
): FormFeedback {
  return typeof update === 'function' ? update(current) : update;
}

export function createSettingsDrafts(snapshot: SettingsSnapshot): SettingsDraftState {
  return {
    providers: null,
    models: null,
    agent: formState(agentDraftFromSettings(snapshot.agent)),
    tools: formState(toolsDraftFromSettings(snapshot.tools)),
    server: formState(serverDraftFromSettings(snapshot.server)),
  };
}

export function syncDraftsForMutation(
  state: SettingsDraftState,
  previousSnapshot: SettingsSnapshot,
  snapshot: SettingsSnapshot,
  kind: SettingsChangeKind,
): SettingsDraftState {
  switch (kind) {
    case 'provider': {
      const editor = state.providers;
      if (!editor) return state;
      const previous = providerBaseline(previousSnapshot, editor.target);
      if (isProviderDraftDirty(editor.draft, previous)) return state;
      return {
        ...state,
        providers: providerEditor(snapshot, editor.target, editor.feedback),
      };
    }
    case 'model': {
      const editor = state.models;
      if (!editor) return state;
      const previous = modelBaseline(previousSnapshot, editor.target);
      if (
        isModelAliasDraftDirty(
          editor.draft,
          previous,
          defaultProviderName(previousSnapshot),
        )
      ) {
        return state;
      }
      return {
        ...state,
        models: modelEditor(snapshot, editor.target, editor.feedback),
      };
    }
    case 'agent':
      return {
        ...state,
        agent: {
          draft: agentDraftFromSettings(snapshot.agent),
          feedback: state.agent.feedback,
        },
      };
    case 'tools':
      return {
        ...state,
        tools: {
          draft: toolsDraftFromSettings(snapshot.tools),
          feedback: state.tools.feedback,
        },
      };
    case 'server':
      return {
        ...state,
        server: {
          draft: serverDraftFromSettings(snapshot.server),
          feedback: state.server.feedback,
        },
      };
  }
}

export function reduceSettingsDrafts(
  state: SettingsDraftState,
  snapshot: SettingsSnapshot,
  action: SettingsDraftAction,
): SettingsDraftState {
  switch (action.type) {
    case 'openProviderEditor':
      return {
        ...state,
        providers: providerEditor(snapshot, action.target) ?? state.providers,
      };
    case 'closeProviderEditor':
      return state.providers === null ? state : { ...state, providers: null };
    case 'updateProviderDraft':
      if (!state.providers) return state;
      return {
        ...state,
        providers: {
          ...state.providers,
          draft: action.draft,
          feedback: emptyFormFeedback(),
        },
      };
    case 'discardProviderDraft':
      if (!state.providers) return state;
      return {
        ...state,
        providers: providerEditor(snapshot, state.providers.target) ?? state.providers,
      };
    case 'updateProviderFeedback':
      if (!state.providers) return state;
      return {
        ...state,
        providers: {
          ...state.providers,
          feedback: resolveFeedbackUpdate(state.providers.feedback, action.update),
        },
      };
    case 'openModelEditor':
      return {
        ...state,
        models: modelEditor(snapshot, action.target) ?? state.models,
      };
    case 'closeModelEditor':
      return state.models === null ? state : { ...state, models: null };
    case 'updateModelDraft':
      if (!state.models) return state;
      return {
        ...state,
        models: {
          ...state.models,
          draft: action.draft,
          feedback: emptyFormFeedback(),
        },
      };
    case 'discardModelDraft':
      if (!state.models) return state;
      return {
        ...state,
        models: modelEditor(snapshot, state.models.target) ?? state.models,
      };
    case 'updateModelFeedback':
      if (!state.models) return state;
      return {
        ...state,
        models: {
          ...state.models,
          feedback: resolveFeedbackUpdate(state.models.feedback, action.update),
        },
      };
    case 'updateAgentDraft':
      return {
        ...state,
        agent: { draft: action.draft, feedback: emptyFormFeedback() },
      };
    case 'discardAgentDraft':
      return { ...state, agent: formState(agentDraftFromSettings(snapshot.agent)) };
    case 'updateAgentFeedback':
      return {
        ...state,
        agent: {
          ...state.agent,
          feedback: resolveFeedbackUpdate(state.agent.feedback, action.update),
        },
      };
    case 'updateToolsDraft':
      return {
        ...state,
        tools: { draft: action.draft, feedback: emptyFormFeedback() },
      };
    case 'discardToolsDraft':
      return { ...state, tools: formState(toolsDraftFromSettings(snapshot.tools)) };
    case 'updateToolsFeedback':
      return {
        ...state,
        tools: {
          ...state.tools,
          feedback: resolveFeedbackUpdate(state.tools.feedback, action.update),
        },
      };
    case 'updateServerDraft':
      return {
        ...state,
        server: { draft: action.draft, feedback: emptyFormFeedback() },
      };
    case 'discardServerDraft':
      return { ...state, server: formState(serverDraftFromSettings(snapshot.server)) };
    case 'updateServerFeedback':
      return {
        ...state,
        server: {
          ...state.server,
          feedback: resolveFeedbackUpdate(state.server.feedback, action.update),
        },
      };
  }
}

export function settingsDirtySections(
  drafts: SettingsDraftState,
  snapshot: SettingsSnapshot,
): Record<SettingsSection, boolean> {
  const provider =
    drafts.providers === null
      ? null
      : providerBaseline(snapshot, drafts.providers.target);
  const model =
    drafts.models === null ? null : modelBaseline(snapshot, drafts.models.target);
  return {
    providers: drafts.providers
      ? isProviderDraftDirty(drafts.providers.draft, provider)
      : false,
    models: drafts.models
      ? isModelAliasDraftDirty(
          drafts.models.draft,
          model,
          defaultProviderName(snapshot),
        )
      : false,
    agent: isAgentDraftDirty(drafts.agent.draft, snapshot.agent),
    tools: isToolsDraftDirty(drafts.tools.draft, snapshot.tools),
    server: isServerDraftDirty(drafts.server.draft, snapshot.server),
  };
}

const EMPTY_SETTINGS_DIRTY: Record<SettingsSection, boolean> = {
  providers: false,
  models: false,
  agent: false,
  tools: false,
  server: false,
};

export function settingsDialogDirty(
  ready: boolean,
  drafts: SettingsDraftState | null,
  snapshot: SettingsSnapshot | null,
): Record<SettingsSection, boolean> {
  if (!ready || !drafts || !snapshot) return EMPTY_SETTINGS_DIRTY;
  return settingsDirtySections(drafts, snapshot);
}
