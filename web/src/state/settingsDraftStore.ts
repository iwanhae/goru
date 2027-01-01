import {
  agentDraftFromSettings,
  isAgentDraftDirty,
} from './settingsAgent.ts';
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
import {
  isServerDraftDirty,
  serverDraftFromSettings,
} from './settingsServer.ts';
import {
  isToolsDraftDirty,
  toolsDraftFromSettings,
} from './settingsTools.ts';
import type {
  FormFeedback,
  FormState,
  ModelEditorState,
  ProviderEditorState,
  SettingsDraftAction,
  SettingsDraftState,
} from './settingsDrafts.ts';
import type {
  SettingsChangeKind,
  SettingsSection,
  SettingsSnapshot,
} from './settingsTypes.ts';

function formState<TDraft>(draft: TDraft): FormState<TDraft> {
  return { draft, feedback: emptyFormFeedback() };
}

function providerEditor(
  snapshot: SettingsSnapshot,
  target: string | null,
  feedback: FormFeedback = emptyFormFeedback(),
): ProviderEditorState | null {
  if (target === null) {
    return { target, draft: emptyProviderDraft(), feedback };
  }
  const provider = snapshot.providers.find((item) => item.name === target);
  if (!provider) return null;
  return { target, draft: providerDraftFromProvider(provider), feedback };
}

function modelEditor(
  snapshot: SettingsSnapshot,
  target: string | null,
  feedback: FormFeedback = emptyFormFeedback(),
): ModelEditorState | null {
  const defaultProvider = snapshot.providers[0]?.name ?? '';
  if (target === null) {
    return { target, draft: emptyModelAliasDraft(defaultProvider), feedback };
  }
  const model = snapshot.models.find((item) => item.alias === target);
  if (!model) return null;
  return { target, draft: modelAliasDraftFromAlias(model), feedback };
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
      const previous =
        editor.target === null
          ? null
          : previousSnapshot.providers.find((item) => item.name === editor.target) ?? null;
      if (isProviderDraftDirty(editor.draft, previous)) return state;
      return {
        ...state,
        providers: providerEditor(snapshot, editor.target, editor.feedback),
      };
    }
    case 'model': {
      const editor = state.models;
      if (!editor) return state;
      const previous =
        editor.target === null
          ? null
          : previousSnapshot.models.find((item) => item.alias === editor.target) ?? null;
      const previousDefaultProvider = previousSnapshot.providers[0]?.name ?? '';
      if (isModelAliasDraftDirty(editor.draft, previous, previousDefaultProvider)) return state;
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
    case 'setProviderFeedback':
      if (!state.providers) return state;
      return {
        ...state,
        providers: { ...state.providers, feedback: action.feedback },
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
    case 'setModelFeedback':
      if (!state.models) return state;
      return {
        ...state,
        models: { ...state.models, feedback: action.feedback },
      };
    case 'updateAgentDraft':
      return {
        ...state,
        agent: { draft: action.draft, feedback: emptyFormFeedback() },
      };
    case 'discardAgentDraft':
      return { ...state, agent: formState(agentDraftFromSettings(snapshot.agent)) };
    case 'setAgentFeedback':
      return { ...state, agent: { ...state.agent, feedback: action.feedback } };
    case 'updateToolsDraft':
      return {
        ...state,
        tools: { draft: action.draft, feedback: emptyFormFeedback() },
      };
    case 'discardToolsDraft':
      return { ...state, tools: formState(toolsDraftFromSettings(snapshot.tools)) };
    case 'setToolsFeedback':
      return { ...state, tools: { ...state.tools, feedback: action.feedback } };
    case 'updateServerDraft':
      return {
        ...state,
        server: { draft: action.draft, feedback: emptyFormFeedback() },
      };
    case 'discardServerDraft':
      return { ...state, server: formState(serverDraftFromSettings(snapshot.server)) };
    case 'setServerFeedback':
      return { ...state, server: { ...state.server, feedback: action.feedback } };
  }
}

export function settingsDirtySections(
  drafts: SettingsDraftState,
  snapshot: SettingsSnapshot,
): Record<SettingsSection, boolean> {
  const providerTarget = drafts.providers?.target ?? null;
  const provider =
    providerTarget === null
      ? null
      : snapshot.providers.find((item) => item.name === providerTarget) ?? null;
  const modelTarget = drafts.models?.target ?? null;
  const model =
    modelTarget === null
      ? null
      : snapshot.models.find((item) => item.alias === modelTarget) ?? null;
  const defaultProvider = snapshot.providers[0]?.name ?? '';
  return {
    providers: drafts.providers
      ? isProviderDraftDirty(drafts.providers.draft, provider)
      : false,
    models: drafts.models
      ? isModelAliasDraftDirty(drafts.models.draft, model, defaultProvider)
      : false,
    agent: isAgentDraftDirty(drafts.agent.draft, snapshot.agent),
    tools: isToolsDraftDirty(drafts.tools.draft, snapshot.tools),
    server: isServerDraftDirty(drafts.server.draft, snapshot.server),
  };
}

