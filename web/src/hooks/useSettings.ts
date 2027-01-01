import { useCallback, useEffect, useReducer, useRef, useState } from 'react';
import {
  SettingsApiError,
  cancelProviderOAuth as cancelProviderOAuthApi,
  createModelAlias as createModelAliasApi,
  createProvider as createProviderApi,
  deleteModelAlias as deleteModelAliasApi,
  deleteProvider as deleteProviderApi,
  discoverProvider as discoverProviderApi,
  fetchSettings,
  pollProviderOAuth as pollProviderOAuthApi,
  selectProviderOAuthOrg as selectProviderOAuthOrgApi,
  signOutProviderOAuth as signOutProviderOAuthApi,
  startProviderOAuth as startProviderOAuthApi,
  testProvider as testProviderApi,
  updateAgentSettings as updateAgentSettingsApi,
  updateModelAlias as updateModelAliasApi,
  updateProvider as updateProviderApi,
  updateServerSettings as updateServerSettingsApi,
  updateToolsSettings as updateToolsSettingsApi,
} from '../api/client';
import { errorMessage } from '../state/errors';
import type {
  SettingsActions,
  SettingsDraftAction,
  SettingsState,
} from '../state/settingsDrafts';
import {
  drainAcceptedMutations,
  INITIAL_SETTINGS_STORE,
  settingsStoreReducer,
} from '../state/settingsStore';
import type {
  SettingsChangeKind,
  SettingsMutationFailure,
  SettingsMutationResult,
  SettingsSnapshot,
} from '../state/settingsTypes';

interface UseSettingsOptions {
  onChanged: (kind: SettingsChangeKind) => void;
}

function failureFromError(err: unknown): SettingsMutationFailure {
  if (err instanceof SettingsApiError) {
    return {
      code: err.code,
      message: err.message,
      field: err.field,
      usedBy: err.usedBy,
    };
  }
  return { message: errorMessage(err) };
}

export function useSettings({ onChanged }: UseSettingsOptions): SettingsState {
  const [store, dispatchStore] = useReducer(settingsStoreReducer, INITIAL_SETTINGS_STORE);
  const [status, setStatus] = useState<SettingsState['status']>('idle');
  const [error, setError] = useState<string | null>(null);
  const [pending, setPending] = useState(false);
  const [pendingKind, setPendingKind] = useState<SettingsChangeKind | null>(null);
  const pendingRef = useRef(false);
  const loadSeqRef = useRef(0);
  const notifiedMutationSeqRef = useRef(0);
  const onChangedRef = useRef(onChanged);
  onChangedRef.current = onChanged;

  useEffect(() => {
    const throughSeq = drainAcceptedMutations(
      store.acceptedMutations,
      notifiedMutationSeqRef.current,
      (kind) => onChangedRef.current(kind),
    );
    notifiedMutationSeqRef.current = throughSeq;
    if (store.acceptedMutations.some((mutation) => mutation.seq <= throughSeq)) {
      dispatchStore({ type: 'pruneAcceptedMutations', throughSeq });
    }
  }, [store.acceptedMutations, dispatchStore]);

  const load = useCallback(async () => {
    const seq = loadSeqRef.current + 1;
    loadSeqRef.current = seq;
    setStatus('loading');
    setError(null);
    try {
      const next = await fetchSettings();
      if (seq !== loadSeqRef.current) return;
      dispatchStore({ type: 'loadAccepted', snapshot: next });
      setStatus('ready');
    } catch (err) {
      if (seq !== loadSeqRef.current) return;
      setError(errorMessage(err));
      setStatus('error');
    }
  }, [dispatchStore]);

  const runMutation = useCallback(
    async (
      call: () => Promise<SettingsSnapshot>,
      kind: SettingsChangeKind,
    ): Promise<SettingsMutationResult> => {
      if (pendingRef.current) {
        return { ok: false, failure: { message: 'Another settings change is still saving.' } };
      }
      pendingRef.current = true;
      setPending(true);
      setPendingKind(kind);
      try {
        const next = await call();
        dispatchStore({ type: 'mutationAccepted', snapshot: next, kind });
        return { ok: true };
      } catch (err) {
        const failure = failureFromError(err);
        if (failure.code === 'revision_conflict') {
          dispatchStore({ type: 'revisionConflict' });
        }
        return { ok: false, failure };
      } finally {
        pendingRef.current = false;
        setPending(false);
        setPendingKind(null);
      }
    },
    [dispatchStore],
  );

  const dispatchDraft = useCallback((action: SettingsDraftAction) => {
    dispatchStore({ type: 'draft', action });
  }, [dispatchStore]);

  const actions: SettingsActions = {
    testProvider: async (body) => {
      try {
        return { ok: true, result: await testProviderApi(body) };
      } catch (err) {
        return { ok: false, failure: failureFromError(err) };
      }
    },
    discoverProvider: (name) => discoverProviderApi(name),
    createProvider: (body, baseRevision) =>
      runMutation(() => createProviderApi(body, baseRevision), 'provider'),
    updateProvider: (name, body, baseRevision) =>
      runMutation(() => updateProviderApi(name, body, baseRevision), 'provider'),
    deleteProvider: (name, baseRevision) =>
      runMutation(() => deleteProviderApi(name, baseRevision), 'provider'),
    startProviderOAuth: async (name) => {
      try {
        return { ok: true, login: await startProviderOAuthApi(name) };
      } catch (err) {
        return { ok: false, failure: failureFromError(err) };
      }
    },
    pollProviderOAuth: async (name, loginId) => {
      try {
        const nextStatus = await pollProviderOAuthApi(name, loginId);
        if (nextStatus.status === 'complete') {
          dispatchStore({
            type: 'mutationAccepted',
            snapshot: nextStatus.snapshot,
            kind: 'provider',
          });
        }
        return { ok: true, status: nextStatus };
      } catch (err) {
        return { ok: false, failure: failureFromError(err) };
      }
    },
    selectProviderOAuthOrg: (name, loginId, orgId) =>
      runMutation(() => selectProviderOAuthOrgApi(name, loginId, orgId), 'provider'),
    cancelProviderOAuth: async (name, loginId) => {
      try {
        await cancelProviderOAuthApi(name, loginId);
        return null;
      } catch (err) {
        return failureFromError(err);
      }
    },
    signOutProviderOAuth: (name, baseRevision) =>
      runMutation(() => signOutProviderOAuthApi(name, baseRevision), 'provider'),
    createModel: (body, baseRevision) =>
      runMutation(() => createModelAliasApi(body, baseRevision), 'model'),
    updateModel: (alias, body, baseRevision) =>
      runMutation(() => updateModelAliasApi(alias, body, baseRevision), 'model'),
    deleteModel: (alias, baseRevision) =>
      runMutation(() => deleteModelAliasApi(alias, baseRevision), 'model'),
    saveAgent: (body, baseRevision) =>
      runMutation(() => updateAgentSettingsApi(body, baseRevision), 'agent'),
    saveTools: (body, baseRevision) =>
      runMutation(() => updateToolsSettingsApi(body, baseRevision), 'tools'),
    saveServer: (body, baseRevision) =>
      runMutation(() => updateServerSettingsApi(body, baseRevision), 'server'),
  };

  return {
    snapshot: store.snapshot,
    status,
    error,
    stale: store.stale,
    pending,
    pendingKind,
    loadGeneration: store.loadGeneration,
    drafts: store.drafts,
    dispatchDraft,
    actions,
    load,
  };
}
