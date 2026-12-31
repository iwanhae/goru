import { useCallback, useRef, useState } from 'react';
import { fetchConfig, fetchSettings, updateModelContextWindow } from '../api/client';
import { errorMessage } from '../state/errors';
import { modelContextUpdate } from '../state/settings';
import { applyIfNewest } from '../state/workspace';
import type { Config, ContextWindowUpdate } from '../state/types';

interface ModelTarget {
  sessionId: string | null;
  model: string;
}

interface RequestSequence {
  next(): number;
  isCurrent(ticket: number): boolean;
  claimNewest(ticket: number): boolean;
}

interface ContextWindowSaveOptions {
  configRequests: RequestSequence;
  activeModelTarget: () => ModelTarget;
  applyContextWindow: (update: ContextWindowUpdate) => void;
  applyConfig: (config: Config) => void;
  onError: (message: string) => void;
}

function sameTarget(a: ModelTarget, b: ModelTarget): boolean {
  return a.sessionId === b.sessionId && a.model === b.model;
}

export function useContextWindowSave(options: ContextWindowSaveOptions) {
  const [savingCtxWindow, setSavingCtxWindow] = useState(false);
  const savingRef = useRef(false);
  const optionsRef = useRef(options);
  optionsRef.current = options;

  const saveContextWindow = useCallback(async (value: number) => {
    const current = optionsRef.current;
    const target = current.activeModelTarget();
    if (savingRef.current) return;
    if (!target.model) {
      current.onError('Select a model before setting the context window.');
      return;
    }
    if (!Number.isFinite(value) || value <= 0) return;
    savingRef.current = true;
    const ticket = current.configRequests.next();
    setSavingCtxWindow(true);
    try {
      const settings = await fetchSettings();
      const rounded = Math.round(value);
      const updated = await updateModelContextWindow(
        target.model,
        rounded,
        settings.revision,
      );
      if (sameTarget(target, current.activeModelTarget())) {
        current.applyContextWindow(modelContextUpdate(updated, target.model, rounded));
      }
      const nextConfig = await fetchConfig();
      await applyIfNewest(current.configRequests, ticket, nextConfig, (config) =>
        current.applyConfig(config),
      );
    } catch (err) {
      if (current.configRequests.isCurrent(ticket)) current.onError(errorMessage(err));
    } finally {
      savingRef.current = false;
      setSavingCtxWindow(false);
    }
  }, []);

  return { savingCtxWindow, saveContextWindow };
}
