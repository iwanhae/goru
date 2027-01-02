import type { DetailRevision } from './detailFreshness.ts';
import type {
  AcceptedInput,
  ContextWindowUpdate,
  SessionDetail,
  SessionEvent,
  TimelineState,
} from './types.ts';

export interface SendChatContext {
  sessionId: string | null;
  maxSteps: number;
  ensureSession: () => Promise<string>;
  onBeforeSend?: () => void;
  onContextWindow: (update: ContextWindowUpdate) => void;
  onComplete: () => Promise<void>;
}

export interface StreamControllerDeps {
  startChat(sessionId: string, message: string): Promise<AcceptedInput>;
  startCompact(sessionId: string, instructions?: string): Promise<AcceptedInput>;
  cancelSession(sessionId: string): Promise<boolean>;
  subscribeSession(
    sessionId: string,
    onEvent: (event: SessionEvent) => void,
    onError?: (error: Error) => void,
  ): () => void;
  commit(state: TimelineState): void;
  captureDetailRevision?: (sessionId: string | null) => DetailRevision;
  onSnapshotDetail?: (detail: SessionDetail, revision: DetailRevision) => void;
  onContextWindow?: (sessionId: string, update: ContextWindowUpdate) => void;
  now?(): number;
}

export interface StreamController {
  send(text: string, ctx: SendChatContext): Promise<void>;
  compact(instructions: string | undefined, ctx: SendChatContext): Promise<void>;
  cancel(sessionId: string | null): Promise<void>;
  loadSession(detail: SessionDetail): void;
  syncSession(detail: SessionDetail): void;
  reset(): void;
  dispose(): void;
}
