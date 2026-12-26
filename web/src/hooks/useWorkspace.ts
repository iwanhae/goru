import { useCallback, useEffect, useRef, useState } from 'react';
import {
  createSession,
  deleteSession as deleteSessionApi,
  fetchConfig,
  getSession,
  listSessions,
  patchSession,
  updateModelContextWindow,
} from '../api/client';
import {
  persistActiveSessionId,
  readHashSessionId,
  readLastSessionId,
} from '../state/storage';
import { DEFAULT_CONTEXT_WINDOW } from '../state/timeline';
import type {
  Config,
  ContextWindowUpdate,
  SessionDetail,
  SessionSummary,
} from '../state/types';

export interface UseWorkspaceCallbacks {
  onSessionLoaded: (detail: SessionDetail) => void;
  onSessionReset: () => void;
  onError: (message: string) => void;
  onMobileCloseSidebar: () => void;
}

export function useWorkspace(callbacks: UseWorkspaceCallbacks) {
  const [config, setConfig] = useState<Config | null>(null);
  const [initError, setInitError] = useState<string | null>(null);
  const [sessions, setSessions] = useState<SessionSummary[]>([]);
  const [sessionId, setSessionId] = useState<string | null>(null);
  const [sessionModel, setSessionModel] = useState<string>('');
  const [refreshingModels, setRefreshingModels] = useState<boolean>(false);
  const [contextWindow, setContextWindow] = useState<number>(DEFAULT_CONTEXT_WINDOW);
  const [contextWindowDefault, setContextWindowDefault] = useState<boolean>(true);
  const [savingCtxWindow, setSavingCtxWindow] = useState<boolean>(false);
  const [pending, setPending] = useState(1);
  const busy = pending > 0;

  const callbacksRef = useRef(callbacks);
  callbacksRef.current = callbacks;

  const sessionIdRef = useRef<string | null>(null);
  sessionIdRef.current = sessionId;

  const sessionModelRef = useRef<string>('');
  sessionModelRef.current = sessionModel;

  const configRef = useRef<Config | null>(null);
  configRef.current = config;

  const initializedRef = useRef(false);
  const openSessionRef = useRef<(id: string) => Promise<void>>(async () => undefined);
  const startNewSessionRef = useRef<(preferredModel?: string) => Promise<void>>(
    async () => undefined,
  );

  const beginWork = useCallback(() => setPending((count) => count + 1), []);
  const endWork = useCallback(() => setPending((count) => Math.max(0, count - 1)), []);

  const refreshSessions = useCallback(async () => {
    try {
      const list = await listSessions();
      setSessions(list);
      return list;
    } catch {
      return null;
    }
  }, []);

  const openSession = useCallback(
    async (id: string) => {
      beginWork();
      try {
        const detail = await getSession(id);
        sessionIdRef.current = detail.id;
        setSessionId(detail.id);
        setSessionModel(detail.model || '');
        persistActiveSessionId(detail.id);
        if (typeof detail.context_window === 'number' && detail.context_window > 0) {
          setContextWindow(detail.context_window);
          setContextWindowDefault(Boolean(detail.context_window_default));
        } else {
          setContextWindow(DEFAULT_CONTEXT_WINDOW);
          setContextWindowDefault(true);
        }
        setInitError(null);
        callbacksRef.current.onSessionLoaded(detail);
        if (window.innerWidth <= 720) {
          callbacksRef.current.onMobileCloseSidebar();
        }
      } finally {
        endWork();
      }
    },
    [beginWork, endWork],
  );

  const startNewSession = useCallback(
    async (preferredModel?: string) => {
      beginWork();
      try {
        const created = await createSession(preferredModel);
        sessionIdRef.current = created.id;
        setSessionId(created.id);
        const nextModel = created.model || preferredModel || '';
        setSessionModel(nextModel);
        persistActiveSessionId(created.id);
        const opt = configRef.current?.models?.find((m) => m.id === nextModel);
        setContextWindow(opt?.context_window || DEFAULT_CONTEXT_WINDOW);
        setContextWindowDefault(opt ? Boolean(opt.context_window_default) : true);
        setInitError(null);
        callbacksRef.current.onSessionReset();
        await refreshSessions();
        if (window.innerWidth <= 720) {
          callbacksRef.current.onMobileCloseSidebar();
        }
      } finally {
        endWork();
      }
    },
    [beginWork, endWork, refreshSessions],
  );

  const ensureSession = useCallback(async () => {
    if (sessionIdRef.current) {
      return sessionIdRef.current;
    }
    const created = await createSession(sessionModelRef.current || undefined);
    sessionIdRef.current = created.id;
    setSessionId(created.id);
    setSessionModel(created.model || sessionModelRef.current);
    persistActiveSessionId(created.id);
    return created.id;
  }, []);

  const renameSession = useCallback(
    async (id: string, title: string) => {
      try {
        await patchSession(id, { title });
        await refreshSessions();
      } catch (err) {
        const message = err instanceof Error ? err.message : String(err);
        callbacksRef.current.onError(message);
      }
    },
    [refreshSessions],
  );

  const deleteSession = useCallback(
    async (id: string) => {
      try {
        await deleteSessionApi(id);
        const list = (await refreshSessions()) ?? [];
        if (sessionIdRef.current === id) {
          if (list.length > 0) {
            await openSession(list[0].id);
          } else {
            await startNewSession();
          }
        }
      } catch (err) {
        const message = err instanceof Error ? err.message : String(err);
        callbacksRef.current.onError(message);
      }
    },
    [openSession, refreshSessions, startNewSession],
  );

  const refreshModels = useCallback(async () => {
    setRefreshingModels(true);
    try {
      const cfg = await fetchConfig(true);
      setConfig(cfg);
    } catch (err) {
      const message = err instanceof Error ? err.message : String(err);
      callbacksRef.current.onError(message);
    } finally {
      setRefreshingModels(false);
    }
  }, []);

  const changeModel = useCallback(
    async (nextModel: string) => {
      setSessionModel(nextModel);
      const opt = configRef.current?.models?.find((m) => m.id === nextModel);
      setContextWindow(opt?.context_window || DEFAULT_CONTEXT_WINDOW);
      setContextWindowDefault(opt ? Boolean(opt.context_window_default) : true);
      const sid = sessionIdRef.current;
      if (!sid) return;
      try {
        await patchSession(sid, { model: nextModel });
        await refreshSessions();
      } catch (err) {
        const message = err instanceof Error ? err.message : String(err);
        callbacksRef.current.onError(message);
      }
    },
    [refreshSessions],
  );

  const saveContextWindow = useCallback(
    async (value: number) => {
      const modelKey = sessionModel || config?.default_model;
      if (!modelKey || !Number.isFinite(value) || value <= 0) return;
      setSavingCtxWindow(true);
      try {
        const updated = await updateModelContextWindow(modelKey, Math.round(value));
        setContextWindow(updated.context_window);
        setContextWindowDefault(updated.context_window_default);
        const refreshed = await fetchConfig();
        setConfig(refreshed);
      } catch (err) {
        const message = err instanceof Error ? err.message : String(err);
        callbacksRef.current.onError(message);
      } finally {
        setSavingCtxWindow(false);
      }
    },
    [config?.default_model, sessionModel],
  );

  const applyContextWindow = useCallback((update: ContextWindowUpdate) => {
    setContextWindow(update.contextWindow);
    setContextWindowDefault(update.isDefault);
  }, []);

  openSessionRef.current = openSession;
  startNewSessionRef.current = startNewSession;

  useEffect(() => {
    if (initializedRef.current) return;
    initializedRef.current = true;
    void (async () => {
      let loadedCfg: Config | null = null;
      try {
        loadedCfg = await fetchConfig();
        setConfig(loadedCfg);
      } catch (err) {
        const message = err instanceof Error ? err.message : String(err);
        setInitError(message);
      }

      try {
        const list = await listSessions();
        setSessions(list);
        if (sessionIdRef.current) return;

        const hashId = readHashSessionId();
        const storedId = readLastSessionId();
        const preferred =
          (hashId && list.some((s) => s.id === hashId) ? hashId : null) ||
          (storedId && list.some((s) => s.id === storedId) ? storedId : null) ||
          (list.length > 0 ? list[0].id : null);

        if (preferred) {
          await openSessionRef.current(preferred);
        } else {
          await startNewSessionRef.current(loadedCfg?.default_model || undefined);
        }
      } catch (err) {
        const message = err instanceof Error ? err.message : String(err);
        setInitError(message);
      } finally {
        setPending((count) => Math.max(0, count - 1));
      }
    })();
  }, []);

  const activeModel = sessionModel || config?.default_model || '';
  const modelOptions = config?.models ?? [];

  return {
    config,
    initError,
    busy,
    sessions,
    sessionId,
    activeModel,
    modelOptions,
    discoveryErrors: config?.discovery_errors ?? [],
    refreshingModels,
    contextWindow,
    contextWindowDefault,
    savingCtxWindow,
    refreshSessions,
    openSession,
    startNewSession,
    ensureSession,
    renameSession,
    deleteSession,
    refreshModels,
    changeModel,
    saveContextWindow,
    applyContextWindow,
  };
}
