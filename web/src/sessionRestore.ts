import type { CompactionEntry, StoredMessage, TimelineItem, ToolItem } from './types';

let restoreSeq = 1;
function makeRestoreId(prefix: string): string {
  return `${prefix}-r-${restoreSeq++}`;
}

export function compactionEntryToItem(entry: CompactionEntry): TimelineItem {
  return {
    id: makeRestoreId(`cmp-${entry.id || 'x'}`),
    kind: 'compaction',
    trigger: entry.trigger || 'manual',
    tokensBefore: entry.tokens_before || 0,
    summary: entry.summary || '',
    readFiles: entry.read_files,
    modifiedFiles: entry.modified_files,
  };
}

export function extractLatestUsageTokens(messages: StoredMessage[]): number {
  for (let i = messages.length - 1; i >= 0; i--) {
    const u = messages[i].usage;
    if (!u) continue;
    const total = u.total_tokens || (u.prompt_tokens || 0) + (u.completion_tokens || 0);
    if (total > 0) return total;
  }
  return 0;
}

export function messagesToTimeline(
  messages: StoredMessage[],
  compactions: CompactionEntry[] = [],
): TimelineItem[] {
  const items: TimelineItem[] = [];
  const toolByCallId = new Map<string, ToolItem>();

  const cmpByIndex = new Map<number, CompactionEntry[]>();
  for (const cmp of compactions) {
    const idx = Math.max(0, Math.min(messages.length, cmp.at_message_index ?? messages.length));
    const list = cmpByIndex.get(idx);
    if (list) {
      list.push(cmp);
    } else {
      cmpByIndex.set(idx, [cmp]);
    }
  }

  const pushCompactionsAt = (idx: number) => {
    const list = cmpByIndex.get(idx);
    if (!list) return;
    for (const cmp of list) {
      items.push(compactionEntryToItem(cmp));
    }
  };

  for (let i = 0; i < messages.length; i++) {
    pushCompactionsAt(i);
    const msg = messages[i];
    const ts = msg.ts ? Date.parse(msg.ts) : Date.now();
    const startedAt = Number.isFinite(ts) ? ts : Date.now();

    if (msg.role === 'user') {
      items.push({
        id: makeRestoreId('user'),
        kind: 'user',
        text: msg.content ?? '',
      });
      continue;
    }

    if (msg.role === 'assistant') {
      if (msg.reasoning) {
        items.push({
          id: makeRestoreId('think'),
          kind: 'thinking',
          text: msg.reasoning,
          active: false,
          startedAt,
          endedAt: startedAt,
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
      if (msg.tool_calls && msg.tool_calls.length > 0) {
        for (const tc of msg.tool_calls) {
          const toolItem: ToolItem = {
            id: makeRestoreId('tool'),
            kind: 'tool',
            toolCallId: tc.id,
            toolName: tc.name,
            arguments: tc.arguments || '{}',
            output: '',
            status: 'ok',
            startedAt,
          };
          toolByCallId.set(tc.id, toolItem);
          items.push(toolItem);
        }
      }
      continue;
    }

    if (msg.role === 'tool') {
      const target = msg.tool_call_id ? toolByCallId.get(msg.tool_call_id) : undefined;
      if (target) {
        target.output = msg.content ?? '';
        target.status = msg.is_error ? 'error' : 'ok';
        if (typeof msg.duration_ms === 'number') {
          target.durationMs = msg.duration_ms;
        }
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
          startedAt,
        });
      }
    }
  }

  pushCompactionsAt(messages.length);
  return items;
}
