import { DEFAULT_CONTEXT_WINDOW } from './timeline.ts';
import type { ContextWindowUpdate, GlobalExpandState, WorkspaceAlert } from './types.ts';

export const MOBILE_BREAKPOINT_PX = 720;

export function isMobileViewport(width: number): boolean {
  return width <= MOBILE_BREAKPOINT_PX;
}

export function toggleGlobalExpand(state: GlobalExpandState): GlobalExpandState {
  return { version: state.version + 1, open: !state.open };
}

export interface RequestSequence {
  next(): number;
  isCurrent(ticket: number): boolean;
}

export function createRequestSequence(): RequestSequence {
  let latest = 0;
  return {
    next: () => {
      latest += 1;
      return latest;
    },
    isCurrent: (ticket) => ticket === latest,
  };
}

export interface ContextWindowSource {
  context_window?: number;
  context_window_default?: boolean;
}

export function deriveContextWindow(
  source: ContextWindowSource | null | undefined,
): ContextWindowUpdate {
  if (source && typeof source.context_window === 'number' && source.context_window > 0) {
    return {
      contextWindow: source.context_window,
      isDefault: Boolean(source.context_window_default),
    };
  }
  return { contextWindow: DEFAULT_CONTEXT_WINDOW, isDefault: true };
}

export interface SessionModelTarget {
  sessionId: string | null;
  model: string;
}

export function isSameSessionModel(a: SessionModelTarget, b: SessionModelTarget): boolean {
  return a.sessionId === b.sessionId && a.model === b.model;
}

export function reportedWorkspaceAlert(
  current: WorkspaceAlert | null,
  message: string,
): WorkspaceAlert {
  return { id: (current?.id ?? 0) + 1, message };
}

export interface ModelPick {
  sessionId: string;
  model: string;
  ticket: number;
}

export interface ModelPickQueue {
  enqueue(sessionId: string, model: string): void;
}

export function createModelPickQueue(
  persist: (pick: ModelPick) => Promise<unknown>,
  onFailed: (pick: ModelPick, reason: unknown) => void,
): ModelPickQueue {
  let chain: Promise<void> = Promise.resolve();
  let ticket = 0;
  const latest = new Map<string, number>();
  const isLatest = (pick: ModelPick) => latest.get(pick.sessionId) === pick.ticket;
  return {
    enqueue(sessionId, model) {
      ticket += 1;
      const pick: ModelPick = { sessionId, model, ticket };
      latest.set(sessionId, ticket);
      chain = chain.then(async () => {
        if (!isLatest(pick)) return;
        try {
          await persist(pick);
        } catch (err) {
          if (isLatest(pick)) onFailed(pick, err);
        }
      });
    },
  };
}
