import {
  compactionEntryToItem,
  extractLatestUsageTokens,
  messagesToTimeline,
  usageTotal,
} from './restore.ts';
import type {
  ActiveThinkingItem,
  AgentEvent,
  ClosedThinkingItem,
  CompactionEntry,
  ReduceEventOptions,
  ReduceEventResult,
  RunStatus,
  StoredMessage,
  TimelineItem,
  TimelineState,
  ToolItem,
} from './types.ts';
import { deriveContextWindow } from './contextMetrics.ts';

const LIVE_OUTPUT_TAIL_CHARS = 50 * 1024;
const INTERRUPTED_TOOL_NOTE = '[Stream ended before the tool reported a result]';

function allocId(nextSeq: number, prefix: string): [string, number] {
  return [`${prefix}-${nextSeq}`, nextSeq + 1];
}

function unhandledEvent(event: never): never {
  throw new Error(`Unsupported agent event: ${JSON.stringify(event)}`);
}

function getToolItemId(map: Record<string, string>, callId: string): string | undefined {
  return Object.prototype.hasOwnProperty.call(map, callId) ? map[callId] : undefined;
}

function closeThinking(item: ActiveThinkingItem, endedAt: number): ClosedThinkingItem {
  return { ...item, active: false, endedAt };
}

function closeThinkingInItems(
  items: TimelineItem[],
  thinkingId: string | null,
  now: number,
): TimelineItem[] {
  if (!thinkingId) return items;
  return items.map((it) =>
    it.kind === 'thinking' && it.id === thinkingId && it.active ? closeThinking(it, now) : it,
  );
}

function updateToolItem(
  items: TimelineItem[],
  itemId: string,
  updater: (item: ToolItem) => ToolItem,
): TimelineItem[] {
  return items.map((it) => (it.kind === 'tool' && it.id === itemId ? updater(it) : it));
}

export function runStatusFor(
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
  const items = messagesToTimeline(messages, compactions, now, running);
  const toolItemIdByCallId: Record<string, string> = {};
  for (const item of items) {
    if (item.kind === 'tool' && item.toolCallId && item.status === 'running') {
      toolItemIdByCallId[item.toolCallId] = item.id;
    }
  }
  return {
    ...createInitialTimelineState(),
    items,
    toolItemIdByCallId,
    contextTokens: extractLatestUsageTokens(messages, compactions),
  };
}

export function appendUserMessage(
  state: TimelineState,
  text: string,
  maxSteps: number,
  now: number = Date.now(),
): TimelineState {
  const [id, nextSeq] = allocId(state.nextSeq, 'user');
  return {
    ...state,
    items: [...state.items, { id, kind: 'user', text }],
    runStatus: { step: 1, maxSteps, phase: 'model', startedAt: now },
    nextSeq,
  };
}

function appendCompactionEntry(
  state: TimelineState,
  entry: CompactionEntry,
): TimelineState {
  if (
    entry.id &&
    state.items.some(
      (it) => it.kind === 'compaction' && it.id.startsWith(`cmp-${entry.id}-`),
    )
  ) {
    return state;
  }
  const [id, nextSeq] = allocId(state.nextSeq, `cmp-${entry.id || 'x'}`);
  return {
    ...state,
    items: [...state.items, compactionEntryToItem(entry, id)],
    nextSeq,
  };
}

export function applyManualCompaction(state: TimelineState, entry: CompactionEntry): TimelineState {
  return { ...appendCompactionEntry(state, entry), contextTokens: 0 };
}

export function appendErrorMessage(state: TimelineState, text: string): TimelineState {
  const [id, nextSeq] = allocId(state.nextSeq, 'err');
  return { ...state, items: [...state.items, { id, kind: 'error', text }], nextSeq };
}

export function failureText(error: string | undefined): string {
  return error || 'Unknown error';
}

export function setRunStatus(state: TimelineState, runStatus: RunStatus | null): TimelineState {
  return { ...state, runStatus };
}

export function finalizeStream(state: TimelineState, now: number = Date.now()): TimelineState {
  const { activeThinkingId, activeAssistantId } = state;
  const hasRunningTool = state.items.some((it) => it.kind === 'tool' && it.status === 'running');
  if (!activeThinkingId && !activeAssistantId && !hasRunningTool) return state;

  const items = state.items.map((it) => {
    if (it.kind === 'thinking' && it.id === activeThinkingId && it.active) {
      return closeThinking(it, now);
    }
    if (it.kind === 'assistant' && it.id === activeAssistantId && it.streaming) {
      return { ...it, streaming: false };
    }
    if (it.kind === 'tool' && it.status === 'running') {
      return {
        ...it,
        status: 'error' as const,
        output: it.output ? `${it.output}\n${INTERRUPTED_TOOL_NOTE}` : INTERRUPTED_TOOL_NOTE,
      };
    }
    return it;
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
            items: [
              ...state.items,
              { id, kind: 'thinking', text: chunk, active: true, startedAt: now },
            ],
            activeThinkingId: id,
            nextSeq,
          },
        };
      }
      return {
        state: {
          ...state,
          items: state.items.map((it) =>
            it.kind === 'thinking' && it.id === existingId ? { ...it, text: it.text + chunk } : it,
          ),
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
            items: [...closed, { id, kind: 'assistant', text: chunk, streaming: true }],
            activeThinkingId: null,
            activeAssistantId: id,
            nextSeq,
          },
        };
      }
      return {
        state: {
          ...state,
          items: closed.map((it) =>
            it.kind === 'assistant' && it.id === existingId ? { ...it, text: it.text + chunk } : it,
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
            items: updateToolItem(base.items, existingId, (it) => ({
              ...it,
              toolName,
              arguments: event.arguments || it.arguments,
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
            {
              id: itemId,
              kind: 'tool',
              toolCallId: callId,
              toolName,
              arguments: event.arguments || '{}',
              output: '',
              status: 'running',
              startedAt: now,
            },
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
          items: updateToolItem(state.items, itemId, (it) => {
            const combined = it.output + chunk;
            const capped =
              combined.length > LIVE_OUTPUT_TAIL_CHARS
                ? combined.slice(combined.length - LIVE_OUTPUT_TAIL_CHARS)
                : combined;
            return { ...it, output: capped };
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
          items: updateToolItem(state.items, itemId, (it) => ({
            ...it,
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
