import { useCallback, useRef, useState } from 'react';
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
import { SnapshotGate } from '../state/settingsSnapshot';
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
  const snapshotRef = useRef<SettingsSnapshot | null>(null);
  const snapshotGateRef = useRef<SnapshotGate | null>(null);
  if (!snapshotGateRef.current) snapshotGateRef.current = new SnapshotGate();
  const onChangedRef = useRef(onChanged);
  onChangedRef.current = onChanged;

  const applySnapshot = useCallback((next: SettingsSnapshot, kind?: SettingsChangeKind): boolean => {
    return snapshotGateRef.current!.accept(next, kind, {
      setSnapshot: (snapshot) => {
        snapshotRef.current = snapshot;
        setSnapshot(snapshot);
      },
      clearStale: () => setStale(false),
      onChanged: (changeKind) => onChangedRef.current(changeKind),
    });
  }, []);

  const load = useCallback(async () => {
    const seq = loadSeqRef.current + 1;
    loadSeqRef.current = seq;
    setStatus('loading');
    setError(null);
    try {
      const next = await fetchSettings();
      if (seq !== loadSeqRef.current) return;
      if (applySnapshot(next)) setResetKey((key) => key + 1);
      setStatus('ready');
    } catch (err) {
      if (seq !== loadSeqRef.current) return;
      setError(errorMessage(err));
      setStatus('error');
    }
  }, [applySnapshot]);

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
        const applied = applySnapshot(next, kind);
        return { ok: true, snapshot: applied ? next : snapshotRef.current ?? next };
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
    [applySnapshot],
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
        const status = await pollProviderOAuthApi(name, loginId);
        if (status.status === 'complete') applySnapshot(status.snapshot, 'provider');
        return { ok: true, status };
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
