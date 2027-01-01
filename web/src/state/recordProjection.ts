import {
  appendErrorMessage,
  createTimelineFromSession,
  setRunStatus,
} from './timeline.ts';
import {
  allocId,
  assistantItem,
  closedThinkingItem,
  notificationItem,
  toolItem,
  updateThinkingItem,
  updateToolItem,
  usageTotal,
  userItem,
} from './timelineItems.ts';
import type {
  RunStatus,
  SessionDetail,
  StoredMessage,
  TimelineItem,
  TimelineState,
  TurnView,
} from './types.ts';

export function runStatusFromTurn(
  turn: TurnView | undefined,
  now: number = Date.now(),
  defaultMaxSteps: number = 0,
): RunStatus | null {
  if (!turn || (turn.state !== 'running' && turn.state !== 'queued')) return null;
  const startedAt = turn.started_at ? Date.parse(turn.started_at) : NaN;
  const inFlight = turn.in_flight?.tool;
  const phase: RunStatus['phase'] =
    turn.kind === 'compact' ? 'compact' : inFlight ? 'tool' : 'model';
  const status: RunStatus = {
    step: turn.step && turn.step > 0 ? turn.step : 1,
    maxSteps: turn.max_steps && turn.max_steps > 0 ? turn.max_steps : defaultMaxSteps,
    phase,
    startedAt: Number.isFinite(startedAt) ? startedAt : now,
  };
  return inFlight ? { ...status, toolName: inFlight } : status;
}

export function appendTurnInputs(
  state: TimelineState,
  messages: StoredMessage[],
): TimelineState {
  if (messages.length === 0) return state;
  let nextSeq = state.nextSeq;
  const appended: TimelineItem[] = [];
  for (const msg of messages) {
    if (msg.subagent_result) {
      const [id, next] = allocId(nextSeq, 'notif');
      nextSeq = next;
      appended.push(notificationItem(id, msg.subagent_result));
      continue;
    }
    if (msg.role === 'user') {
      const [id, next] = allocId(nextSeq, 'user');
      nextSeq = next;
      appended.push(userItem(id, msg.content ?? ''));
    }
  }
  if (appended.length === 0) return state;
  return { ...state, items: [...state.items, ...appended], nextSeq };
}

export function applyRecordMessages(
  state: TimelineState,
  messages: StoredMessage[],
  now: number = Date.now(),
): TimelineState {
  if (messages.length === 0) return state;
  let items = state.items;
  let activeThinkingId = state.activeThinkingId;
  let activeAssistantId = state.activeAssistantId;
  const toolMap = { ...state.toolItemIdByCallId };
  let nextSeq = state.nextSeq;
  let contextTokens = state.contextTokens;
  const alloc = (prefix: string): string => {
    const [id, next] = allocId(nextSeq, prefix);
    nextSeq = next;
    return id;
  };
  for (const msg of messages) {
    if (msg.role === 'assistant') {
      if (msg.usage) {
        const total = usageTotal(msg.usage);
        if (total > 0) contextTokens = total;
      }
      if (msg.reasoning) {
        const reasoning = msg.reasoning;
        if (activeThinkingId) {
          const id = activeThinkingId;
          items = updateThinkingItem(items, id, (item) =>
            closedThinkingItem(item.id, reasoning, item.startedAt, now),
          );
        } else if (
          !items.some(
            (item) => item.kind === 'thinking' && !item.active && item.text === reasoning,
          )
        ) {
          items = [...items, closedThinkingItem(alloc('think'), reasoning, now, now)];
        }
        activeThinkingId = null;
      }
      if (msg.content) {
        const content = msg.content;
        if (activeAssistantId) {
          const id = activeAssistantId;
          items = items.map((item) =>
            item.kind === 'assistant' && item.id === id
              ? { ...item, text: content, streaming: false }
              : item,
          );
          activeAssistantId = null;
        } else {
          items = [...items, assistantItem(alloc('asst'), content, false)];
        }
      } else if (activeAssistantId) {
        const id = activeAssistantId;
        items = items.map((item) =>
          item.kind === 'assistant' && item.id === id ? { ...item, streaming: false } : item,
        );
        activeAssistantId = null;
      }
      for (const call of msg.tool_calls ?? []) {
        if (!call.id) continue;
        const existingId = toolMap[call.id];
        if (existingId) {
          items = updateToolItem(items, existingId, (item) => ({
            ...item,
            toolName: call.name,
            arguments: call.arguments || item.arguments,
          }));
          continue;
        }
        const id = alloc('tool');
        toolMap[call.id] = id;
        items = [
          ...items,
          toolItem(id, {
            toolCallId: call.id,
            toolName: call.name,
            arguments: call.arguments || '{}',
            output: '',
            status: 'running',
            startedAt: now,
          }),
        ];
      }
      continue;
    }
    if (msg.role !== 'tool') continue;
    const callId = msg.tool_call_id || '';
    const existingId = callId ? toolMap[callId] : undefined;
    if (existingId) {
      items = updateToolItem(items, existingId, (item) => ({
        ...item,
        output: msg.content ?? '',
        status: msg.is_error ? 'error' : 'ok',
        durationMs: typeof msg.duration_ms === 'number' ? msg.duration_ms : item.durationMs,
      }));
      continue;
    }
    const id = alloc('tool');
    if (callId) toolMap[callId] = id;
    items = [
      ...items,
      toolItem(id, {
        toolCallId: callId || alloc('call'),
        toolName: msg.tool_name || 'tool',
        output: msg.content ?? '',
        status: msg.is_error ? 'error' : 'ok',
        durationMs: msg.duration_ms,
        startedAt: now,
      }),
    ];
  }
  return {
    ...state,
    items,
    activeThinkingId,
    activeAssistantId,
    toolItemIdByCallId: toolMap,
    contextTokens,
    nextSeq,
  };
}

interface DetailTimeline {
  state: TimelineState;
  active: TurnView | undefined;
  queued: TurnView[];
}

export function timelineFromDetail(
  detail: SessionDetail,
  now: number,
  maxSteps: number = 0,
): DetailTimeline {
  const active = detail.active_turn;
  const queued = detail.queued_turns ?? [];
  let state = createTimelineFromSession(
    detail.messages || [],
    detail.compactions || [],
    now,
    Boolean(active) || queued.length > 0,
  );
  state = setRunStatus(state, runStatusFromTurn(active ?? queued[0], now, maxSteps));
  const last = detail.last_turn;
  if (last && (last.state === 'failed' || last.state === 'interrupted') && last.error) {
    state = appendErrorMessage(state, last.error);
  }
  return { state, active, queued };
}
