import type {
  ClosedThinkingItem,
  CompactionEntry,
  CompactionItem,
  StoredMessage,
  StoredToolCall,
  TimelineItem,
  ToolItem,
  Usage,
} from './types.ts';

const TOOL_NEVER_RAN_NOTE = '[Interrupted before the tool ran]';
const SUBAGENT_RESULT_WRAPPER = /^\s*<subagent-result\b([^>]*)>([\s\S]*?)<\/subagent-result>\s*$/;
const SUBAGENT_RESULT_OPEN = /^\s*<subagent-result\b([^>]*)>/;
const TAG_ATTRIBUTE = /([a-zA-Z_][\w-]*)\s*=\s*(?:"([^"]*)"|'([^']*)')/g;
const ATTRIBUTE_ENTITIES: Record<string, string> = {
  '&quot;': '"',
  '&amp;': '&',
  '&lt;': '<',
  '&gt;': '>',
  '&apos;': "'",
  '&#39;': "'",
};

function decodeAttribute(value: string): string {
  return value.replace(/&(?:quot|amp|lt|gt|apos|#39);/g, (entity) => ATTRIBUTE_ENTITIES[entity] ?? entity);
}

function parseAttributes(raw: string): Record<string, string> {
  const attributes: Record<string, string> = {};
  for (const match of raw.matchAll(TAG_ATTRIBUTE)) {
    attributes[match[1]] = decodeAttribute(match[2] ?? match[3] ?? '');
  }
  return attributes;
}

function parseSubagentResult(content: string): { attributes: Record<string, string>; text: string } {
  const wrapper = SUBAGENT_RESULT_WRAPPER.exec(content);
  if (wrapper) {
    return { attributes: parseAttributes(wrapper[1]), text: wrapper[2].trim() };
  }
  const open = SUBAGENT_RESULT_OPEN.exec(content);
  if (!open) {
    return { attributes: {}, text: content.trim() };
  }
  const rest = content.slice(open[0].length).replace(/<\/subagent-result>\s*$/, '');
  return { attributes: parseAttributes(open[1]), text: rest.trim() };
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

function restoredThinkingBounds(
  stamps: (number | null)[],
  index: number,
  now: number,
): Pick<ClosedThinkingItem, 'startedAt' | 'endedAt'> {
  const endedAt = nearestStamp(stamps, index, 1);
  const startedAt = nearestStamp(stamps, index - 1, -1) ?? endedAt ?? now;
  return { startedAt, endedAt: endedAt ?? startedAt };
}

function toolResultsFollowing(messages: StoredMessage[], index: number): StoredMessage[] {
  const results: StoredMessage[] = [];
  for (let i = index + 1; i < messages.length && messages[i].role === 'tool'; i++) {
    results.push(messages[i]);
  }
  return results;
}

function recordedCallId(
  call: StoredToolCall,
  result: StoredMessage | undefined,
  heldIds: Set<string>,
): string {
  if (call.id) return call.id;
  const recorded = result?.tool_call_id;
  return recorded && !heldIds.has(recorded) ? recorded : '';
}

export function compactionEntryToItem(entry: CompactionEntry, id: string): CompactionItem {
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

export function usageTotal(u: Usage | undefined): number {
  if (!u) return 0;
  return u.total_tokens || (u.prompt_tokens || 0) + (u.completion_tokens || 0);
}

export function extractLatestUsageTokens(
  messages: StoredMessage[],
  compactions: CompactionEntry[] = [],
): number {
  let start = 0;
  const latest = compactions[compactions.length - 1];
  if (latest && typeof latest.at_message_index === 'number') {
    start = Math.max(0, Math.min(messages.length, latest.at_message_index));
  }
  for (let i = messages.length - 1; i >= start; i--) {
    const total = usageTotal(messages[i].usage);
    if (total > 0) return total;
  }
  return 0;
}

export function messagesToTimeline(
  messages: StoredMessage[],
  compactions: CompactionEntry[] = [],
  now: number = Date.now(),
): TimelineItem[] {
  let restoreSeq = 1;
  const makeRestoreId = (prefix: string): string => `${prefix}-r-${restoreSeq++}`;
  const items: TimelineItem[] = [];
  let toolByCallId = new Map<string, ToolItem>();
  const unansweredTools = new Set<ToolItem>();
  const cmpByIndex = new Map<number, CompactionEntry[]>();
  const stamps = messages.map(timestampOf);

  for (const cmp of compactions) {
    const idx = Math.max(0, Math.min(messages.length, cmp.at_message_index ?? messages.length));
    const list = cmpByIndex.get(idx);
    if (list) list.push(cmp);
    else cmpByIndex.set(idx, [cmp]);
  }

  const pushCompactionsAt = (idx: number) => {
    const list = cmpByIndex.get(idx);
    if (!list) return;
    for (const cmp of list) {
      items.push(compactionEntryToItem(cmp, makeRestoreId(`cmp-${cmp.id || 'x'}`)));
    }
  };

  for (let i = 0; i < messages.length; i++) {
    pushCompactionsAt(i);
    const msg = messages[i];
    const stampedAt = stamps[i] ?? now;
    if (msg.role !== 'tool') toolByCallId = new Map();

    if (msg.kind === 'subagent_result') {
      const parsed = parseSubagentResult(msg.content ?? '');
      items.push({
        id: makeRestoreId('notif'),
        kind: 'notification',
        text: parsed.text,
        childId: parsed.attributes.task_id || undefined,
        agent: parsed.attributes.agent || undefined,
        title: parsed.attributes.title || undefined,
        isError: msg.is_error === true,
      });
      continue;
    }

    if (msg.role === 'user') {
      items.push({ id: makeRestoreId('user'), kind: 'user', text: msg.content ?? '' });
      continue;
    }

    if (msg.role === 'assistant') {
      if (msg.reasoning) {
        items.push({
          id: makeRestoreId('think'),
          kind: 'thinking',
          text: msg.reasoning,
          active: false,
          ...restoredThinkingBounds(stamps, i, now),
        });
      }
      if (msg.content) {
        items.push({
          id: makeRestoreId('asst'),
          kind: 'assistant',
          text: msg.content,
          streaming: false,
        });
      }
      const results = toolResultsFollowing(messages, i);
      const calls = msg.tool_calls ?? [];
      const heldIds = new Set(calls.map((tc) => tc.id));
      for (const [position, tc] of calls.entries()) {
        const callId = recordedCallId(tc, results[position], heldIds);
        if (callId) heldIds.add(callId);
        const toolItem: ToolItem = {
          id: makeRestoreId('tool'),
          kind: 'tool',
          toolCallId: callId,
          toolName: tc.name,
          arguments: tc.arguments || '{}',
          output: '',
          status: 'ok',
          startedAt: stampedAt,
        };
        if (callId) toolByCallId.set(callId, toolItem);
        unansweredTools.add(toolItem);
        items.push(toolItem);
      }
      continue;
    }

    if (msg.role === 'tool') {
      const target = msg.tool_call_id ? toolByCallId.get(msg.tool_call_id) : undefined;
      if (target) {
        unansweredTools.delete(target);
        target.output = msg.content ?? '';
        target.status = msg.is_error ? 'error' : 'ok';
        if (typeof msg.duration_ms === 'number') target.durationMs = msg.duration_ms;
      } else {
        items.push({
          id: makeRestoreId('tool'),
          kind: 'tool',
          toolCallId: msg.tool_call_id || makeRestoreId('call'),
          toolName: msg.tool_name || 'tool',
          arguments: '{}',
          output: msg.content ?? '',
          status: msg.is_error ? 'error' : 'ok',
          durationMs: msg.duration_ms,
          startedAt: stampedAt,
        });
      }
    }
  }

  for (const tool of unansweredTools) {
    tool.status = 'error';
    tool.output = TOOL_NEVER_RAN_NOTE;
  }

  pushCompactionsAt(messages.length);
  return items;
}
