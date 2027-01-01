import type {
  ContextWindowUpdate,
  SessionDetail,
  SessionEvent,
  TimelineState,
  TurnView,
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
  startChat(sessionId: string, message: string): Promise<TurnView>;
  startCompact(sessionId: string, instructions?: string): Promise<TurnView>;
  cancelSession(sessionId: string): Promise<boolean>;
  subscribeSession(
    sessionId: string,
    onEvent: (event: SessionEvent) => void,
    onError?: (error: Error) => void,
  ): () => void;
  commit(state: TimelineState): void;
  setStreaming(streaming: boolean): void;
  onSnapshotDetail?: (detail: SessionDetail) => void;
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
