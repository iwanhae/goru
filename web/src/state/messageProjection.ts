import {
  TOOL_NEVER_RAN_NOTE,
  allocId,
  allocateCompactionId,
  assistantItem,
  closedThinkingItem,
  compactionItem,
  notificationItem,
  toolItem,
  updateThinkingItem,
  updateToolItem,
  usageTotal,
  userItem,
} from './timelineItems.ts';
import type {
  CompactionEntry,
  StoredMessage,
  TimelineItem,
  TimelineState,
} from './types.ts';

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

export interface PersistedMessageProjectionOptions {
  now?: number;
  compactions?: CompactionEntry[];
  finalizeTools?: boolean;
  running?: boolean;
  reconcileRenderedReasoning?: boolean;
  flushToolsOnNonTool?: boolean;
}

function timestampOf(msg: StoredMessage): number | null {
  if (!msg.ts) return null;
  const parsed = Date.parse(msg.ts);
  return Number.isFinite(parsed) ? parsed : null;
}

function nearestStamp(stamps: (number | null)[], from: number, step: 1 | -1): number | null {
  for (let j = from; j >= 0 && j < stamps.length; j += step) {
    const stamp = stamps[j];
    if (stamp !== null) return stamp;
  }
  return null;
}

function thinkingBounds(
  stamps: (number | null)[],
  index: number,
  now: number,
): { startedAt: number; endedAt: number } {
  const endedAt = nearestStamp(stamps, index, 1);
  const startedAt = nearestStamp(stamps, index - 1, -1) ?? endedAt ?? now;
  return { startedAt, endedAt: endedAt ?? startedAt };
}

interface RenderedReasoning {
  text: string;
  consumed: boolean;
}

interface ProjectionDraft {
  items: TimelineItem[];
  nextSeq: number;
  contextTokens: number;
  activeThinkingId: string | null;
  activeAssistantId: string | null;
  toolItemIdByCallId: Map<string, string>;
  pendingTools: Map<string, string>;
  renderedReasoning: RenderedReasoning[];
}

function alloc(draft: ProjectionDraft, prefix: string): string {
  const [id, next] = allocId(draft.nextSeq, prefix);
  draft.nextSeq = next;
  return id;
}

function flushStepTools(draft: ProjectionDraft): void {
  if (draft.pendingTools.size > 0) {
    const pendingIds = new Set(draft.pendingTools.values());
    draft.items = draft.items.map((item) =>
      item.kind === 'tool' && pendingIds.has(item.id)
        ? { ...item, status: 'error', output: TOOL_NEVER_RAN_NOTE }
        : item,
    );
    draft.pendingTools.clear();
  }
  draft.toolItemIdByCallId.clear();
}

function finishOpenTools(draft: ProjectionDraft, running: boolean): void {
  if (running || draft.pendingTools.size === 0) return;
  const pendingIds = new Set(draft.pendingTools.values());
  draft.items = draft.items.map((item) =>
    item.kind === 'tool' && pendingIds.has(item.id)
      ? { ...item, status: 'error', output: TOOL_NEVER_RAN_NOTE }
      : item,
  );
  draft.pendingTools.clear();
}

function projectAssistantMessage(
  draft: ProjectionDraft,
  msg: StoredMessage,
  stamps: (number | null)[],
  index: number,
  now: number,
): void {
  if (msg.usage) {
    const total = usageTotal(msg.usage);
    if (total > 0) draft.contextTokens = total;
  }
  if (msg.reasoning) {
    const bounds = thinkingBounds(stamps, index, now);
    if (draft.activeThinkingId) {
      const id = draft.activeThinkingId;
      draft.items = updateThinkingItem(draft.items, id, (item) =>
        closedThinkingItem(item.id, msg.reasoning ?? '', item.startedAt, bounds.endedAt),
      );
    } else {
      const rendered = draft.renderedReasoning.find(
        (entry) => !entry.consumed && entry.text === msg.reasoning,
      );
      if (rendered) {
        rendered.consumed = true;
      } else {
        draft.items = [
          ...draft.items,
          closedThinkingItem(alloc(draft, 'think'), msg.reasoning, bounds.startedAt, bounds.endedAt),
        ];
      }
    }
    draft.activeThinkingId = null;
  }
  if (msg.content) {
    const content = msg.content;
    if (draft.activeAssistantId) {
      const id = draft.activeAssistantId;
      draft.items = draft.items.map((item) =>
        item.kind === 'assistant' && item.id === id
          ? { ...item, text: content, streaming: false }
          : item,
      );
      draft.activeAssistantId = null;
    } else {
      draft.items = [...draft.items, assistantItem(alloc(draft, 'asst'), content, false)];
    }
  } else if (draft.activeAssistantId) {
    const id = draft.activeAssistantId;
    draft.items = draft.items.map((item) =>
      item.kind === 'assistant' && item.id === id ? { ...item, streaming: false } : item,
    );
    draft.activeAssistantId = null;
  }
  const startedAt = stamps[index] ?? now;
  for (const call of msg.tool_calls ?? []) {
    if (!call.id) continue;
    const existingId = draft.toolItemIdByCallId.get(call.id);
    if (existingId) {
      draft.items = updateToolItem(draft.items, existingId, (item) => ({
        ...item,
        toolName: call.name,
        arguments: call.arguments || item.arguments,
      }));
      const existing = draft.items.find(
        (item) => item.kind === 'tool' && item.id === existingId,
      );
      if (existing && existing.kind === 'tool' && existing.status === 'running') {
        draft.pendingTools.set(call.id, existingId);
      }
      continue;
    }
    const id = alloc(draft, 'tool');
    draft.toolItemIdByCallId.set(call.id, id);
    draft.pendingTools.set(call.id, id);
    draft.items = [
      ...draft.items,
      toolItem(id, {
        toolCallId: call.id,
        toolName: call.name,
        arguments: call.arguments || '{}',
        output: '',
        status: 'running',
        startedAt,
      }),
    ];
  }
}

function projectToolMessage(
  draft: ProjectionDraft,
  msg: StoredMessage,
  stamp: number,
): void {
  const callId = msg.tool_call_id || '';
  const existingId = callId ? draft.toolItemIdByCallId.get(callId) : undefined;
  if (existingId) {
    draft.items = updateToolItem(draft.items, existingId, (item) => ({
      ...item,
      output: msg.content ?? '',
      status: msg.is_error ? 'error' : 'ok',
      durationMs: typeof msg.duration_ms === 'number' ? msg.duration_ms : item.durationMs,
    }));
    draft.pendingTools.delete(callId);
    return;
  }
  const id = alloc(draft, 'tool');
  const toolCallId = callId || alloc(draft, 'call');
  draft.items = [
    ...draft.items,
    toolItem(id, {
      toolCallId,
      toolName: msg.tool_name || 'tool',
      output: msg.content ?? '',
      status: msg.is_error ? 'error' : 'ok',
      durationMs: msg.duration_ms,
      startedAt: stamp,
    }),
  ];
}

export function projectPersistedMessages(
  state: TimelineState,
  messages: StoredMessage[],
  options: PersistedMessageProjectionOptions = {},
): TimelineState {
  const now = options.now ?? Date.now();
  const stamps = messages.map(timestampOf);
  const renderedReasoning: RenderedReasoning[] = [];
  if (options.reconcileRenderedReasoning) {
    let boundary = -1;
    for (let index = 0; index < state.items.length; index++) {
      const item = state.items[index];
      if (
        item.kind === 'user' ||
        item.kind === 'notification' ||
        item.kind === 'tool' ||
        item.kind === 'compaction' ||
        item.kind === 'error'
      ) {
        boundary = index;
      }
    }
    for (let index = boundary + 1; index < state.items.length; index++) {
      const item = state.items[index];
      if (item.kind === 'thinking' && !item.active) {
        renderedReasoning.push({ text: item.text, consumed: false });
      }
    }
  }
  const draft: ProjectionDraft = {
    items: [...state.items],
    nextSeq: state.nextSeq,
    contextTokens: state.contextTokens,
    activeThinkingId: state.activeThinkingId,
    activeAssistantId: state.activeAssistantId,
    toolItemIdByCallId: new Map(Object.entries(state.toolItemIdByCallId)),
    pendingTools: new Map(),
    renderedReasoning,
  };
  for (const item of draft.items) {
    if (item.kind === 'tool' && item.status === 'running' && item.toolCallId) {
      draft.pendingTools.set(item.toolCallId, item.id);
      if (!draft.toolItemIdByCallId.has(item.toolCallId)) {
        draft.toolItemIdByCallId.set(item.toolCallId, item.id);
      }
    }
  }
  const compactions = options.compactions;
  const compactionsByIndex = new Map<number, CompactionEntry[]>();
  if (compactions) {
    for (const cmp of compactions) {
      const index = Math.max(
        0,
        Math.min(messages.length, cmp.at_message_index ?? messages.length),
      );
      const list = compactionsByIndex.get(index);
      if (list) list.push(cmp);
      else compactionsByIndex.set(index, [cmp]);
    }
  }
  const pushCompactionsAt = (index: number) => {
    const list = compactionsByIndex.get(index);
    if (!list) return;
    for (const cmp of list) {
      const [id, next] = allocateCompactionId(draft.nextSeq, cmp);
      draft.nextSeq = next;
      draft.items = [...draft.items, compactionItem(id, cmp)];
      draft.contextTokens = 0;
    }
  };

  for (let i = 0; i < messages.length; i++) {
    pushCompactionsAt(i);
    const msg = messages[i];
    if (msg.role !== 'tool' && options.flushToolsOnNonTool !== false) flushStepTools(draft);
    if (msg.subagent_result) {
      draft.items = [
        ...draft.items,
        notificationItem(alloc(draft, 'notif'), msg.subagent_result),
      ];
      continue;
    }
    if (msg.role === 'user') {
      draft.items = [...draft.items, userItem(alloc(draft, 'user'), msg.content ?? '')];
      continue;
    }
    if (msg.role === 'assistant') {
      projectAssistantMessage(draft, msg, stamps, i, now);
      continue;
    }
    if (msg.role === 'tool') {
      projectToolMessage(draft, msg, stamps[i] ?? now);
    }
  }
  if (compactions) pushCompactionsAt(messages.length);
  if (options.finalizeTools) finishOpenTools(draft, options.running === true);

  const toolItemIdByCallId: Record<string, string> = {};
  for (const item of draft.items) {
    if (item.kind === 'tool' && item.status === 'running' && item.toolCallId) {
      toolItemIdByCallId[item.toolCallId] = item.id;
    }
  }
  return {
    ...state,
    items: draft.items,
    activeThinkingId: draft.activeThinkingId,
    activeAssistantId: draft.activeAssistantId,
    toolItemIdByCallId,
    contextTokens: draft.contextTokens,
    nextSeq: draft.nextSeq,
  };
}
