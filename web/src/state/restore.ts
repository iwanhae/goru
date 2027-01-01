import {
  TOOL_NEVER_RAN_NOTE,
  allocId,
  allocateCompactionId,
  assistantItem,
  closedThinkingItem,
  compactionItem,
  notificationItem,
  toolItem,
  usageTotal,
  userItem,
} from './timelineItems.ts';
import type {
  ClosedThinkingItem,
  CompactionEntry,
  StoredMessage,
  StoredToolCall,
  TimelineItem,
  ToolItem,
} from './types.ts';

interface RestoredTimeline {
  items: TimelineItem[];
  nextSeq: number;
  contextTokens: number;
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

function extractLatestUsageTokens(
  messages: StoredMessage[],
  compactions: CompactionEntry[],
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

export function restoreTimeline(
  messages: StoredMessage[],
  compactions: CompactionEntry[] = [],
  now: number = Date.now(),
  running = false,
): RestoredTimeline {
  let nextSeq = 1;
  const nextId = (prefix: string): string => {
    const [id, next] = allocId(nextSeq, prefix);
    nextSeq = next;
    return id;
  };
  const items: TimelineItem[] = [];
  let toolByCallId = new Map<string, ToolItem>();
  const unansweredTools = new Set<ToolItem>();
  const orphanedTools = new Set<ToolItem>();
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
      const [id, next] = allocateCompactionId(nextSeq, cmp);
      nextSeq = next;
      items.push(compactionItem(id, cmp));
    }
  };

  for (let i = 0; i < messages.length; i++) {
    pushCompactionsAt(i);
    const msg = messages[i];
    const stampedAt = stamps[i] ?? now;
    if (msg.role !== 'tool') {
      for (const tool of unansweredTools) orphanedTools.add(tool);
      unansweredTools.clear();
      toolByCallId = new Map();
    }

    if (msg.subagent_result) {
      items.push(notificationItem(nextId('notif'), msg.subagent_result));
      continue;
    }

    if (msg.role === 'user') {
      items.push(userItem(nextId('user'), msg.content ?? ''));
      continue;
    }

    if (msg.role === 'assistant') {
      if (msg.reasoning) {
        const bounds = restoredThinkingBounds(stamps, i, now);
        items.push(
          closedThinkingItem(nextId('think'), msg.reasoning, bounds.startedAt, bounds.endedAt),
        );
      }
      if (msg.content) {
        items.push(assistantItem(nextId('asst'), msg.content, false));
      }
      const results = toolResultsFollowing(messages, i);
      const calls = msg.tool_calls ?? [];
      const heldIds = new Set(calls.map((tc) => tc.id));
      for (const [position, tc] of calls.entries()) {
        const callId = recordedCallId(tc, results[position], heldIds);
        if (callId) heldIds.add(callId);
        const item = toolItem(nextId('tool'), {
          toolCallId: callId,
          toolName: tc.name,
          arguments: tc.arguments || '{}',
          status: 'ok',
          startedAt: stampedAt,
        });
        if (callId) toolByCallId.set(callId, item);
        unansweredTools.add(item);
        items.push(item);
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
        const id = nextId('tool');
        const callId = msg.tool_call_id || nextId('call');
        items.push(
          toolItem(id, {
            toolCallId: callId,
            toolName: msg.tool_name || 'tool',
            output: msg.content ?? '',
            status: msg.is_error ? 'error' : 'ok',
            durationMs: msg.duration_ms,
            startedAt: stampedAt,
          }),
        );
      }
    }
  }

  for (const tool of orphanedTools) {
    tool.status = 'error';
    tool.output = TOOL_NEVER_RAN_NOTE;
  }
  for (const tool of unansweredTools) {
    if (running) {
      tool.status = 'running';
    } else {
      tool.status = 'error';
      tool.output = TOOL_NEVER_RAN_NOTE;
    }
  }

  pushCompactionsAt(messages.length);
  return {
    items,
    nextSeq,
    contextTokens: extractLatestUsageTokens(messages, compactions),
  };
}
