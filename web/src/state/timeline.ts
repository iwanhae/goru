import { deriveContextWindow } from './contextMetrics.ts';
import { restoreTimeline } from './restore.ts';
import {
  INTERRUPTED_TOOL_NOTE,
  activeThinkingItem,
  allocId,
  allocateCompactionId,
  assistantItem,
  closeThinkingItem,
  closeThinkingInItems,
  compactionItem,
  errorItem,
  failureText,
  hasCompactionEntry,
  toolItem,
  updateThinkingItem,
  updateToolItem,
  usageTotal,
} from './timelineItems.ts';
import type {
  AgentEvent,
  CompactionEntry,
  ReduceEventOptions,
  ReduceEventResult,
  RunStatus,
  StoredMessage,
  TimelineState,
} from './types.ts';

export { failureText } from './timelineItems.ts';

const LIVE_OUTPUT_TAIL_CHARS = 50 * 1024;

function unhandledEvent(event: never): never {
  throw new Error(`Unsupported agent event: ${JSON.stringify(event)}`);
}

function getToolItemId(map: Record<string, string>, callId: string): string | undefined {
  return Object.prototype.hasOwnProperty.call(map, callId) ? map[callId] : undefined;
}

function runStatusFor(
  prev: RunStatus | null,
  phase: RunStatus['phase'],
  now: number,
  defaultMaxSteps: number,
  toolName?: string,
): RunStatus {
  const status: RunStatus = {
    step: prev?.step ?? 1,
    maxSteps: prev?.maxSteps ?? defaultMaxSteps,
    phase,
    startedAt: prev?.startedAt ?? now,
  };
  return toolName === undefined ? status : { ...status, toolName };
}

export function createInitialTimelineState(): TimelineState {
  return {
    items: [],
    runStatus: null,
    activeThinkingId: null,
    activeAssistantId: null,
    toolItemIdByCallId: {},
    contextTokens: 0,
    nextSeq: 1,
  };
}

export function createTimelineFromSession(
  messages: StoredMessage[],
  compactions: CompactionEntry[] = [],
  now: number = Date.now(),
  running = false,
): TimelineState {
  const restored = restoreTimeline(messages, compactions, now, running);
  const toolItemIdByCallId: Record<string, string> = {};
  for (const item of restored.items) {
    if (item.kind === 'tool' && item.toolCallId && item.status === 'running') {
      toolItemIdByCallId[item.toolCallId] = item.id;
    }
  }
  return {
    ...createInitialTimelineState(),
    items: restored.items,
    toolItemIdByCallId,
    contextTokens: restored.contextTokens,
    nextSeq: restored.nextSeq,
  };
}

function appendCompactionEntry(
  state: TimelineState,
  entry: CompactionEntry,
): TimelineState {
  if (hasCompactionEntry(state.items, entry)) return state;
  const [id, nextSeq] = allocateCompactionId(state.nextSeq, entry);
  return {
    ...state,
    items: [...state.items, compactionItem(id, entry)],
    nextSeq,
  };
}

export function appendErrorMessage(state: TimelineState, text: string): TimelineState {
  const [id, nextSeq] = allocId(state.nextSeq, 'err');
  return { ...state, items: [...state.items, errorItem(id, text)], nextSeq };
}

export function setRunStatus(state: TimelineState, runStatus: RunStatus | null): TimelineState {
  return { ...state, runStatus };
}

export function finalizeStream(state: TimelineState, now: number = Date.now()): TimelineState {
  const { activeThinkingId, activeAssistantId } = state;
  const hasRunningTool = state.items.some((item) => item.kind === 'tool' && item.status === 'running');
  if (!activeThinkingId && !activeAssistantId && !hasRunningTool) return state;

  const items = state.items.map((item) => {
    if (item.kind === 'thinking' && item.id === activeThinkingId && item.active) {
      return closeThinkingItem(item, now);
    }
    if (item.kind === 'assistant' && item.id === activeAssistantId && item.streaming) {
      return { ...item, streaming: false };
    }
    if (item.kind === 'tool' && item.status === 'running') {
      return {
        ...item,
        status: 'error' as const,
        output: item.output ? `${item.output}\n${INTERRUPTED_TOOL_NOTE}` : INTERRUPTED_TOOL_NOTE,
      };
    }
    return item;
  });

  return { ...state, items, activeThinkingId: null, activeAssistantId: null };
}

export function reduceAgentEvent(
  state: TimelineState,
  event: AgentEvent,
  opts?: ReduceEventOptions,
): ReduceEventResult {
  const now = opts?.now ?? Date.now();
  const defaultMaxSteps = opts?.defaultMaxSteps ?? 0;

  switch (event.type) {
    case 'step_start': {
      const base = finalizeStream(state, now);
      const prev = base.runStatus;
      return {
        state: {
          ...base,
          runStatus: {
            step: event.step ?? (prev ? prev.step + 1 : 1),
            maxSteps: event.max_steps ?? prev?.maxSteps ?? defaultMaxSteps,
            phase: 'model',
            startedAt: prev?.startedAt ?? now,
          },
        },
      };
    }

    case 'reasoning_delta': {
      const chunk = event.text || '';
      if (!chunk) return { state };
      const existingId = state.activeThinkingId;
      if (!existingId) {
        const [id, nextSeq] = allocId(state.nextSeq, 'think');
        return {
          state: {
            ...state,
            items: [...state.items, activeThinkingItem(id, chunk, now)],
            activeThinkingId: id,
            nextSeq,
          },
        };
      }
      return {
        state: {
          ...state,
          items: updateThinkingItem(state.items, existingId, (item) => ({
            ...item,
            text: item.text + chunk,
          })),
        },
      };
    }

    case 'assistant_delta': {
      const chunk = event.text || '';
      if (!chunk) return { state };
      const closed = closeThinkingInItems(state.items, state.activeThinkingId, now);
      const existingId = state.activeAssistantId;
      if (!existingId) {
        const [id, nextSeq] = allocId(state.nextSeq, 'asst');
        return {
          state: {
            ...state,
            items: [...closed, assistantItem(id, chunk, true)],
            activeThinkingId: null,
            activeAssistantId: id,
            nextSeq,
          },
        };
      }
      return {
        state: {
          ...state,
          items: closed.map((item) =>
            item.kind === 'assistant' && item.id === existingId
              ? { ...item, text: item.text + chunk }
              : item,
          ),
          activeThinkingId: null,
        },
      };
    }

    case 'tool_call': {
      const base = finalizeStream(state, now);
      const [callId, seqAfterCall] = event.tool_call_id
        ? [event.tool_call_id, base.nextSeq]
        : allocId(base.nextSeq, 'call');
      const toolName = event.tool_name || 'tool';
      const existingId = getToolItemId(base.toolItemIdByCallId, callId);
      if (existingId) {
        return {
          state: {
            ...base,
            items: updateToolItem(base.items, existingId, (item) => ({
              ...item,
              toolName,
              arguments: event.arguments || item.arguments,
              status: 'running',
            })),
            runStatus: runStatusFor(base.runStatus, 'tool', now, defaultMaxSteps, toolName),
          },
        };
      }
      const [itemId, nextSeq] = allocId(seqAfterCall, 'tool');
      return {
        state: {
          ...base,
          items: [
            ...base.items,
            toolItem(itemId, {
              toolCallId: callId,
              toolName,
              arguments: event.arguments || '{}',
              output: '',
              status: 'running',
              startedAt: now,
            }),
          ],
          toolItemIdByCallId: { ...base.toolItemIdByCallId, [callId]: itemId },
          runStatus: runStatusFor(base.runStatus, 'tool', now, defaultMaxSteps, toolName),
          nextSeq,
        },
      };
    }

    case 'tool_output_delta': {
      const callId = event.tool_call_id;
      const chunk = event.output || '';
      if (!callId || !chunk) return { state };
      const itemId = getToolItemId(state.toolItemIdByCallId, callId);
      if (!itemId) return { state };
      return {
        state: {
          ...state,
          items: updateToolItem(state.items, itemId, (item) => {
            const combined = item.output + chunk;
            const output =
              combined.length > LIVE_OUTPUT_TAIL_CHARS
                ? combined.slice(combined.length - LIVE_OUTPUT_TAIL_CHARS)
                : combined;
            return { ...item, output };
          }),
        },
      };
    }

    case 'tool_result': {
      const callId = event.tool_call_id;
      if (!callId) return { state };
      const itemId = getToolItemId(state.toolItemIdByCallId, callId);
      if (!itemId) return { state };
      return {
        state: {
          ...state,
          items: updateToolItem(state.items, itemId, (item) => ({
            ...item,
            status: event.is_error ? 'error' : 'ok',
            output: event.output ?? '',
            durationMs: event.duration_ms,
          })),
        },
      };
    }

    case 'usage': {
      let contextTokens = state.contextTokens;
      if (typeof event.context_tokens === 'number' && event.context_tokens > 0) {
        contextTokens = event.context_tokens;
      } else {
        const total = usageTotal(event.usage);
        if (total > 0) contextTokens = total;
      }
      const reportedWindow = event.context_window;
      const contextWindowUpdate =
        typeof reportedWindow === 'number' && reportedWindow > 0
          ? deriveContextWindow({
              context_window: reportedWindow,
              context_window_default: event.context_window_default,
            })
          : undefined;
      const nextState = contextTokens === state.contextTokens ? state : { ...state, contextTokens };
      return contextWindowUpdate ? { state: nextState, contextWindowUpdate } : { state: nextState };
    }

    case 'compaction_start': {
      const base = finalizeStream(state, now);
      return {
        state: {
          ...base,
          runStatus: runStatusFor(base.runStatus, 'compact', now, defaultMaxSteps),
        },
      };
    }

    case 'compaction_end': {
      let next = event.compaction ? appendCompactionEntry(state, event.compaction) : state;
      if (event.compaction) next = { ...next, contextTokens: 0 };
      if (next.runStatus) {
        next = { ...next, runStatus: { ...next.runStatus, phase: 'model', toolName: undefined } };
      }
      return { state: next };
    }

    case 'error':
      return {
        state: appendErrorMessage(finalizeStream(state, now), failureText(event.error)),
      };

    case 'done':
      return { state: finalizeStream(state, now) };

    default:
      return unhandledEvent(event);
  }
}
