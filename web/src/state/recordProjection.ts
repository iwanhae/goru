import type {
  RunStatus,
  StoredMessage,
  SubagentResult,
  SubagentResultStatus,
  TimelineItem,
  TimelineState,
  TurnView,
} from './types.ts';

export function subagentStatusIsError(status: SubagentResultStatus | undefined): boolean {
  return status === 'failed' || status === 'interrupted';
}

export function subagentResultIsError(res: SubagentResult): boolean {
  return subagentStatusIsError(res.status);
}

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
      const res = msg.subagent_result;
      appended.push({
        id: `notif-${nextSeq++}`,
        kind: 'notification',
        text: res.content ?? '',
        childId: res.task_id || undefined,
        agent: res.agent || undefined,
        title: res.title || undefined,
        status: res.status,
        outputBytes: res.output_bytes,
        truncated: res.truncated === true,
        isError: subagentResultIsError(res),
      });
      continue;
    }
    if (msg.role === 'user') {
      appended.push({ id: `user-${nextSeq++}`, kind: 'user', text: msg.content ?? '' });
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
  const alloc = (prefix: string): string => `${prefix}-${nextSeq++}`;
  for (const msg of messages) {
    if (msg.role === 'assistant') {
      if (msg.usage) {
        const total =
          msg.usage.total_tokens ||
          (msg.usage.prompt_tokens || 0) + (msg.usage.completion_tokens || 0);
        if (total > 0) contextTokens = total;
      }
      if (msg.reasoning) {
        if (activeThinkingId) {
          const id = activeThinkingId;
          items = items.map((it) =>
            it.kind === 'thinking' && it.id === id
              ? { ...it, text: msg.reasoning ?? it.text, active: false, endedAt: now }
              : it,
          );
        } else if (!items.some((it) => it.kind === 'thinking' && !it.active && it.text === msg.reasoning)) {
          const id = alloc('think');
          items = [
            ...items,
            { id, kind: 'thinking', text: msg.reasoning, active: false, startedAt: now, endedAt: now },
          ];
        }
        activeThinkingId = null;
      }
      if (msg.content) {
        const content = msg.content;
        if (activeAssistantId) {
          const id = activeAssistantId;
          items = items.map((it) =>
            it.kind === 'assistant' && it.id === id ? { ...it, text: content, streaming: false } : it,
          );
          activeAssistantId = null;
        } else {
          const id = alloc('asst');
          items = [...items, { id, kind: 'assistant', text: content, streaming: false }];
        }
      } else if (activeAssistantId) {
        const id = activeAssistantId;
        items = items.map((it) =>
          it.kind === 'assistant' && it.id === id ? { ...it, streaming: false } : it,
        );
        activeAssistantId = null;
      }
      for (const call of msg.tool_calls ?? []) {
        if (!call.id) continue;
        const existingId = toolMap[call.id];
        if (existingId) {
          items = items.map((it) =>
            it.kind === 'tool' && it.id === existingId
              ? { ...it, toolName: call.name, arguments: call.arguments || it.arguments }
              : it,
          );
          continue;
        }
        const id = alloc('tool');
        toolMap[call.id] = id;
        items = [
          ...items,
          {
            id,
            kind: 'tool',
            toolCallId: call.id,
            toolName: call.name,
            arguments: call.arguments || '{}',
            output: '',
            status: 'running',
            startedAt: now,
          },
        ];
      }
      continue;
    }
    if (msg.role !== 'tool') continue;
    const callId = msg.tool_call_id || '';
    const existingId = callId ? toolMap[callId] : undefined;
    if (existingId) {
      items = items.map((it) =>
        it.kind === 'tool' && it.id === existingId
          ? {
              ...it,
              output: msg.content ?? '',
              status: msg.is_error ? 'error' : 'ok',
              durationMs: typeof msg.duration_ms === 'number' ? msg.duration_ms : it.durationMs,
            }
          : it,
      );
      continue;
    }
    const id = alloc('tool');
    if (callId) toolMap[callId] = id;
    items = [
      ...items,
      {
        id,
        kind: 'tool',
        toolCallId: callId || alloc('call'),
        toolName: msg.tool_name || 'tool',
        arguments: '{}',
        output: msg.content ?? '',
        status: msg.is_error ? 'error' : 'ok',
        durationMs: msg.duration_ms,
        startedAt: now,
      },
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
