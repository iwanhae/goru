import type {
  ActiveThinkingItem,
  ClosedThinkingItem,
  CompactionEntry,
  CompactionItem,
  NotificationItem,
  SubagentResult,
  SubagentResultStatus,
  ThinkingItem,
  TimelineItem,
  ToolItem,
  Usage,
} from './types.ts';

export const INTERRUPTED_TOOL_NOTE = '[Stream ended before the tool reported a result]';
export const TOOL_NEVER_RAN_NOTE = '[Interrupted before the tool ran]';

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

function subagentResultIsError(result: SubagentResult): boolean {
  return subagentStatusIsError(result.status);
}

export function userItem(id: string, text: string): TimelineItem {
  return { id, kind: 'user', text };
}

export function notificationItem(id: string, result: SubagentResult): NotificationItem {
  return {
    id,
    kind: 'notification',
    text: result.content ?? '',
    childId: result.task_id || undefined,
    agent: result.agent || undefined,
    title: result.title || undefined,
    status: result.status,
    outputBytes: result.output_bytes,
    truncated: result.truncated === true,
    isError: subagentResultIsError(result),
  };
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

export function compactionItem(id: string, entry: CompactionEntry): CompactionItem {
  return {
    id,
    kind: 'compaction',
    trigger: entry.trigger || 'manual',
    tokensBefore: entry.tokens_before || 0,
    summary: entry.summary || '',
    readFiles: entry.read_files,
    modifiedFiles: entry.modified_files,
  };
}

export function hasCompactionEntry(items: TimelineItem[], entry: CompactionEntry): boolean {
  return (
    Boolean(entry.id) &&
    items.some((item) => item.kind === 'compaction' && item.id.startsWith(`cmp-${entry.id}-`))
  );
}

export function allocateCompactionId(
  nextSeq: number,
  entry: CompactionEntry,
): [string, number] {
  return allocId(nextSeq, `cmp-${entry.id || 'x'}`);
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
