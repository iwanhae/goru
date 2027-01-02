import {
  TOOL_NEVER_RAN_NOTE,
  allocId,
  assistantItem,
  closedThinkingItem,
  compactionItem,
  errorItem,
  noticeItem,
  notificationItem,
  toolItem,
  updateThinkingItem,
  updateToolItem,
  usageTotal,
  userItem,
} from './timelineItems.ts';
import type {
  ModelRecord,
  Record,
  TimelineItem,
  TimelineState,
  ToolRecord,
} from './types.ts';

export interface RecordProjectionOptions {
  now?: number;
  running?: boolean;
  finalizeTools?: boolean;
  reconcileRenderedReasoning?: boolean;
}

function timestampOf(record: Record): number | null {
  if (!record.ts) return null;
  const parsed = Date.parse(record.ts);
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

function projectModelRecord(
  draft: ProjectionDraft,
  record: ModelRecord,
  stamps: (number | null)[],
  index: number,
  now: number,
): void {
  if (record.usage) {
    const total = usageTotal(record.usage);
    if (total > 0) draft.contextTokens = total;
  }
  if (record.reasoning) {
    const bounds = thinkingBounds(stamps, index, now);
    if (draft.activeThinkingId) {
      const id = draft.activeThinkingId;
      draft.items = updateThinkingItem(draft.items, id, (item) =>
        closedThinkingItem(item.id, record.reasoning ?? '', item.startedAt, bounds.endedAt),
      );
    } else {
      const rendered = draft.renderedReasoning.find(
        (entry) => !entry.consumed && entry.text === record.reasoning,
      );
      if (rendered) {
        rendered.consumed = true;
      } else {
        draft.items = [
          ...draft.items,
          closedThinkingItem(alloc(draft, 'think'), record.reasoning, bounds.startedAt, bounds.endedAt),
        ];
      }
    }
    draft.activeThinkingId = null;
  }
  if (record.text) {
    const content = record.text;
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
  for (const call of record.tool_calls ?? []) {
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

function projectToolRecord(draft: ProjectionDraft, record: ToolRecord, stamp: number): void {
  const callId = record.call_id || '';
  const existingId = callId ? draft.toolItemIdByCallId.get(callId) : undefined;
  if (existingId) {
    draft.items = updateToolItem(draft.items, existingId, (item) => ({
      ...item,
      toolName: record.name || item.toolName,
      output: record.content ?? '',
      status: record.is_error ? 'error' : 'ok',
      durationMs:
        typeof record.duration_ms === 'number' ? record.duration_ms : item.durationMs,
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
      toolName: record.name || 'tool',
      output: record.content ?? '',
      status: record.is_error ? 'error' : 'ok',
      durationMs: record.duration_ms,
      startedAt: stamp,
    }),
  ];
}

function collectRenderedReasoning(state: TimelineState): RenderedReasoning[] {
  let boundary = -1;
  for (let index = 0; index < state.items.length; index++) {
    const item = state.items[index];
    if (
      item.kind === 'user' ||
      item.kind === 'notification' ||
      item.kind === 'tool' ||
      item.kind === 'compaction' ||
      item.kind === 'error' ||
      item.kind === 'notice'
    ) {
      boundary = index;
    }
  }
  const rendered: RenderedReasoning[] = [];
  for (let index = boundary + 1; index < state.items.length; index++) {
    const item = state.items[index];
    if (item.kind === 'thinking' && !item.active) {
      rendered.push({ text: item.text, consumed: false });
    }
  }
  return rendered;
}

export function projectRecords(
  state: TimelineState,
  records: Record[],
  options: RecordProjectionOptions = {},
): TimelineState {
  const now = options.now ?? Date.now();
  const stamps = records.map(timestampOf);
  const draft: ProjectionDraft = {
    items: [...state.items],
    nextSeq: state.nextSeq,
    contextTokens: state.contextTokens,
    activeThinkingId: state.activeThinkingId,
    activeAssistantId: state.activeAssistantId,
    toolItemIdByCallId: new Map(Object.entries(state.toolItemIdByCallId)),
    pendingTools: new Map(),
    renderedReasoning: options.reconcileRenderedReasoning
      ? collectRenderedReasoning(state)
      : [],
  };
  for (const item of draft.items) {
    if (item.kind === 'tool' && item.status === 'running' && item.toolCallId) {
      draft.pendingTools.set(item.toolCallId, item.id);
      if (!draft.toolItemIdByCallId.has(item.toolCallId)) {
        draft.toolItemIdByCallId.set(item.toolCallId, item.id);
      }
    }
  }
  for (let index = 0; index < records.length; index++) {
    const record = records[index];
    if (record.kind !== 'tool' && record.kind !== 'meta') flushStepTools(draft);
    switch (record.kind) {
      case 'meta':
        break;
      case 'user':
        draft.items = [...draft.items, userItem(alloc(draft, 'user'), record.text ?? '')];
        break;
      case 'model':
        projectModelRecord(draft, record, stamps, index, now);
        break;
      case 'tool':
        projectToolRecord(draft, record, stamps[index] ?? now);
        break;
      case 'compaction':
        draft.items = [...draft.items, compactionItem(alloc(draft, 'cmp'), record)];
        draft.contextTokens = 0;
        break;
      case 'system':
        projectSystemRecord(draft, record);
        break;
    }
  }
  if (options.finalizeTools) finishOpenTools(draft, options.running === true);
  const toolItemIdByCallId: { [key: string]: string } = {};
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

function projectSystemRecord(
  draft: ProjectionDraft,
  record: Extract<Record, { kind: 'system' }>,
): void {
  switch (record.variant) {
    case 'compact_request': {
      const instructions = record.instructions ?? '';
      if (instructions.trim().length > 0) {
        draft.items = [
          ...draft.items,
          noticeItem(alloc(draft, 'notice'), 'compact_request', instructions),
        ];
      }
      break;
    }
    case 'subagent_result':
      draft.items = [
        ...draft.items,
        notificationItem(alloc(draft, 'notif'), record),
      ];
      break;
    case 'error':
    case 'interrupted':
      draft.items = [
        ...draft.items,
        errorItem(
          alloc(draft, 'err'),
          record.message || (record.variant === 'interrupted' ? 'Interrupted' : 'Unknown error'),
        ),
      ];
      break;
    case 'note':
    case 'canceled':
      draft.items = [
        ...draft.items,
        noticeItem(alloc(draft, 'notice'), record.variant === 'note' ? 'compact_request' : 'canceled', record.message ?? ''),
      ];
      break;
  }
}

export function applyRecords(
  state: TimelineState,
  records: Record[],
  now: number = Date.now(),
): TimelineState {
  if (records.length === 0) return state;
  return projectRecords(state, records, {
    now,
    reconcileRenderedReasoning: true,
  });
}
