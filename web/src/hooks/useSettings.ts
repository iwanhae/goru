import { useCallback, useRef, useState } from 'react';
import {
  SettingsApiError,
  createModelAlias as createModelAliasApi,
  createProvider as createProviderApi,
  deleteModelAlias as deleteModelAliasApi,
  deleteProvider as deleteProviderApi,
  discoverProvider as discoverProviderApi,
  fetchSettings,
  testProvider as testProviderApi,
  updateAgentSettings as updateAgentSettingsApi,
  updateModelAlias as updateModelAliasApi,
  updateProvider as updateProviderApi,
  updateServerSettings as updateServerSettingsApi,
  updateToolsSettings as updateToolsSettingsApi,
} from '../api/client';
import { errorMessage } from '../state/errors';
import type { SettingsActions, SettingsState } from '../state/settingsDrafts';
import type {
  SettingsChangeKind,
  SettingsMutationFailure,
  SettingsMutationResult,
  SettingsSnapshot,
} from '../state/types';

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
  const [snapshot, setSnapshot] = useState<SettingsSnapshot | null>(null);
  const [status, setStatus] = useState<SettingsState['status']>('idle');
  const [error, setError] = useState<string | null>(null);
  const [stale, setStale] = useState(false);
  const [pending, setPending] = useState(false);
  const [pendingKind, setPendingKind] = useState<SettingsChangeKind | null>(null);
  const [resetKey, setResetKey] = useState(0);
  const pendingRef = useRef(false);
  const loadSeqRef = useRef(0);
  const onChangedRef = useRef(onChanged);
  onChangedRef.current = onChanged;

  const load = useCallback(async () => {
    const seq = loadSeqRef.current + 1;
    loadSeqRef.current = seq;
    setStatus('loading');
    setError(null);
    try {
      const next = await fetchSettings();
      if (seq !== loadSeqRef.current) return;
      setSnapshot(next);
      setStale(false);
      setResetKey((key) => key + 1);
      setStatus('ready');
    } catch (err) {
      if (seq !== loadSeqRef.current) return;
      setError(errorMessage(err));
      setStatus('error');
    }
  }, []);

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
        setSnapshot(next);
        onChangedRef.current(kind);
        return { ok: true, snapshot: next };
      } catch (err) {
        const failure = failureFromError(err);
        if (failure.code === 'revision_conflict') setStale(true);
        return { ok: false, failure };
      } finally {
        pendingRef.current = false;
        setPending(false);
        setPendingKind(null);
      }
    },
    [],
  );

  const actions: SettingsActions = {
    testProvider: async (body) => {
      try {
        return { ok: true, result: await testProviderApi(body) };
      } catch (err) {
        return { ok: false, failure: failureFromError(err) };
      }
    },
    discoverProvider: (name) => discoverProviderApi(name),
    createProvider: (body) => runMutation(() => createProviderApi(body), 'provider'),
    updateProvider: (name, body) =>
      runMutation(() => updateProviderApi(name, body), 'provider'),
    deleteProvider: (name, baseRevision) =>
      runMutation(() => deleteProviderApi(name, baseRevision), 'provider'),
    createModel: (body) => runMutation(() => createModelAliasApi(body), 'model'),
    updateModel: (alias, body) =>
      runMutation(() => updateModelAliasApi(alias, body), 'model'),
    deleteModel: (alias, baseRevision) =>
      runMutation(() => deleteModelAliasApi(alias, baseRevision), 'model'),
    saveAgent: (body) => runMutation(() => updateAgentSettingsApi(body), 'agent'),
    saveTools: (body) => runMutation(() => updateToolsSettingsApi(body), 'tools'),
    saveServer: (body) => runMutation(() => updateServerSettingsApi(body), 'server'),
  };

  return {
    snapshot,
    status,
    error,
    stale,
    pending,
    pendingKind,
    resetKey,
    actions,
    load,
  };
}
