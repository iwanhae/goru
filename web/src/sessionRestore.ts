import type { StoredMessage, TimelineItem, ToolItem } from './types';

let restoreSeq = 1;
function makeRestoreId(prefix: string): string {
  return `${prefix}-r-${restoreSeq++}`;
}

export function messagesToTimeline(messages: StoredMessage[]): TimelineItem[] {
  const items: TimelineItem[] = [];
  const toolByCallId = new Map<string, ToolItem>();

  for (const msg of messages) {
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

  return items;
}
