import type {
  ActiveThinkingItem,
  ClosedThinkingItem,
  CompactionItem,
  CompactionRecord,
  NotificationItem,
  SubagentResultRecord,
  SubagentResultStatus,
  ThinkingItem,
  TimelineItem,
  TimelineState,
  ToolItem,
  Usage,
} from './types.ts';

export const INTERRUPTED_TOOL_NOTE = '[Stream ended before the tool reported a result]';
export const TOOL_NEVER_RAN_NOTE = '[Interrupted before the tool ran]';

export function createInitialTimelineState(): TimelineState {
  return {
    items: [],
    runStatus: null,
    activeThinkingId: null,
    activeAssistantId: null,
    toolItemIdByCallId: {},
    contextTokens: 0,
    nextSeq: 1,
    status: 'idle',
    queuedInputs: [],
  };
}

export function allocId(nextSeq: number, prefix: string): [string, number] {
  return [`${prefix}-${nextSeq}`, nextSeq + 1];
}

export function usageTotal(usage: Usage | undefined): number {
  if (!usage) return 0;
  return usage.total_tokens || (usage.prompt_tokens || 0) + (usage.completion_tokens || 0);
}

export function failureText(error: string | undefined): string {
  return error || 'Unknown error';
}

export function subagentStatusIsError(status: SubagentResultStatus | undefined): boolean {
  return status === 'failed' || status === 'interrupted';
}

export function userItem(id: string, text: string): TimelineItem {
  return { id, kind: 'user', text };
}

export function notificationItem(
  id: string,
  result: Omit<SubagentResultRecord, 'kind' | 'ts'>,
): NotificationItem {
  return {
    id,
    kind: 'notification',
    text: result.content ?? '',
    childId: result.child || undefined,
    agent: result.agent || undefined,
    title: result.title || undefined,
    status: result.status,
    outputBytes: result.bytes,
    isError: subagentStatusIsError(result.status),
  };
}

export function noticeItem(
  id: string,
  variant: 'canceled' | 'compact_request',
  text: string,
): TimelineItem {
  return { id, kind: 'notice', variant, text };
}

export function assistantItem(id: string, text: string, streaming: boolean): TimelineItem {
  return { id, kind: 'assistant', text, streaming };
}

export function activeThinkingItem(
  id: string,
  text: string,
  startedAt: number,
): ActiveThinkingItem {
  return { id, kind: 'thinking', text, active: true, startedAt };
}

export function closedThinkingItem(
  id: string,
  text: string,
  startedAt: number,
  endedAt: number,
): ClosedThinkingItem {
  return { id, kind: 'thinking', text, active: false, startedAt, endedAt };
}

export function errorItem(id: string, text: string): TimelineItem {
  return { id, kind: 'error', text };
}

export function compactionItem(id: string, record: CompactionRecord): CompactionItem {
  return {
    id,
    kind: 'compaction',
    trigger: record.trigger || 'manual',
    tokensBefore: record.tokens_before || 0,
    summary: record.summary || '',
    readFiles: record.read_files,
    modifiedFiles: record.modified_files,
  };
}

interface ToolItemFields {
  toolCallId: string;
  toolName: string;
  arguments?: string;
  output?: string;
  status: ToolItem['status'];
  durationMs?: number;
  startedAt: number;
}

export function toolItem(id: string, fields: ToolItemFields): ToolItem {
  const item: ToolItem = {
    id,
    kind: 'tool',
    toolCallId: fields.toolCallId,
    toolName: fields.toolName,
    arguments: fields.arguments ?? '{}',
    output: fields.output ?? '',
    status: fields.status,
    startedAt: fields.startedAt,
  };
  if (fields.durationMs !== undefined) item.durationMs = fields.durationMs;
  return item;
}

export function closeThinkingItem(item: ActiveThinkingItem, endedAt: number): ClosedThinkingItem {
  return { ...item, active: false, endedAt };
}

export function closeThinkingInItems(
  items: TimelineItem[],
  thinkingId: string | null,
  now: number,
): TimelineItem[] {
  if (!thinkingId) return items;
  return items.map((item) =>
    item.kind === 'thinking' && item.id === thinkingId && item.active
      ? closeThinkingItem(item, now)
      : item,
  );
}

export function updateToolItem(
  items: TimelineItem[],
  itemId: string,
  updater: (item: ToolItem) => ToolItem,
): TimelineItem[] {
  return items.map((item) => (item.kind === 'tool' && item.id === itemId ? updater(item) : item));
}

export function updateThinkingItem(
  items: TimelineItem[],
  thinkingId: string,
  updater: (item: ThinkingItem) => TimelineItem,
): TimelineItem[] {
  return items.map((item) =>
    item.kind === 'thinking' && item.id === thinkingId ? updater(item) : item,
  );
}
