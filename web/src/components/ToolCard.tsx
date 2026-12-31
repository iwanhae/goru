import { memo, useEffect, useMemo, useState } from 'react';
import { diffLines } from 'diff';
import {
  Bot,
  ChevronRight,
  Clock,
  Code2,
  Eye,
  FileDiff,
  FilePlus,
  FileText,
  List,
  Search,
  Send,
  Square,
  Terminal,
  Wrench,
} from 'lucide-react';
import { LoadingDots } from './LoadingDots';
import type { GlobalExpandState, ToolItem } from '../state/types';

interface ToolCardProps {
  item: ToolItem;
  globalExpand: GlobalExpandState;
}

function getToolIcon(toolName: string) {
  switch (toolName) {
    case 'read':
      return FileText;
    case 'write':
      return FilePlus;
    case 'edit':
      return FileDiff;
    case 'shell':
      return Terminal;
    case 'rg':
      return Search;
    case 'task_create':
      return Bot;
    case 'task_send':
      return Send;
    case 'task_stop':
      return Square;
    case 'task_list':
      return List;
    case 'task_inspect':
      return Eye;
    case 'task_wait':
      return Clock;
    default:
      return Wrench;
  }
}

function parseArgs(raw: string): Record<string, unknown> | null {
  try {
    const parsed = JSON.parse(raw);
    if (parsed && typeof parsed === 'object' && !Array.isArray(parsed)) {
      return parsed as Record<string, unknown>;
    }
    return null;
  } catch {
    return null;
  }
}

function prettyJSON(raw: string): string {
  try {
    return JSON.stringify(JSON.parse(raw), null, 2);
  } catch {
    return raw || '{}';
  }
}

function truncate(s: string, max: number): string {
  if (s.length <= max) return s;
  return s.slice(0, max - 1) + '…';
}

function formatSummary(toolName: string, args: Record<string, unknown> | null): string {
  if (!args) return toolName;
  switch (toolName) {
    case 'read': {
      const p = typeof args.path === 'string' ? args.path : '';
      const offset = typeof args.offset === 'number' ? args.offset : undefined;
      const limit = typeof args.limit === 'number' ? args.limit : undefined;
      if (offset !== undefined && limit !== undefined) {
        return `read ${p}:${offset}-${offset + limit - 1}`;
      }
      if (offset !== undefined) {
        return `read ${p}:${offset}+`;
      }
      return p ? `read ${p}` : 'read';
    }
    case 'write': {
      const p = typeof args.path === 'string' ? args.path : '';
      return p ? `write ${p}` : 'write';
    }
    case 'edit': {
      const p = typeof args.path === 'string' ? args.path : '';
      const all = args.replace_all === true ? ' (all)' : '';
      return p ? `edit ${p}${all}` : `edit${all}`;
    }
    case 'shell': {
      const cmd = typeof args.command === 'string' ? args.command.trim() : '';
      const firstLine = cmd.split(/\r?\n/)[0] || '';
      return firstLine ? `shell: ${truncate(firstLine, 72)}` : 'shell';
    }
    case 'rg': {
      const pattern = typeof args.pattern === 'string' ? args.pattern : '';
      const p = typeof args.path === 'string' && args.path.trim() ? ` in ${args.path}` : '';
      return pattern ? `rg "${truncate(pattern, 48)}"${p}` : `rg${p}`;
    }
    case 'task_create': {
      const description = typeof args.description === 'string' ? args.description.trim() : '';
      const agent = typeof args.subagent_type === 'string' ? args.subagent_type.trim() : '';
      const kind = agent ? `${agent}: ` : '';
      return description ? `task_create: ${kind}${truncate(description, 56)}` : `task_create: ${kind || 'subagent'}`;
    }
    case 'task_send': {
      const taskId = typeof args.task_id === 'string' ? args.task_id : '';
      const message = typeof args.message === 'string' ? args.message.trim().split(/\r?\n/)[0] || '' : '';
      const detail = message ? `: ${truncate(message, 48)}` : '';
      return taskId ? `task_send ${taskId}${detail}` : 'task_send';
    }
    case 'task_stop': {
      const taskId = typeof args.task_id === 'string' ? args.task_id : '';
      return taskId ? `task_stop ${taskId}` : 'task_stop';
    }
    case 'task_list':
      return 'task_list';
    case 'task_inspect': {
      const taskId = typeof args.task_id === 'string' ? args.task_id : '';
      return taskId ? `task_inspect ${taskId}` : 'task_inspect';
    }
    case 'task_wait': {
      const ids = Array.isArray(args.task_ids)
        ? args.task_ids.filter((id): id is string => typeof id === 'string' && id.trim() !== '')
        : [];
      const mode = typeof args.mode === 'string' && args.mode ? ` (${args.mode})` : '';
      return ids.length > 0 ? `task_wait ${truncate(ids.join(', '), 48)}${mode}` : `task_wait${mode}`;
    }
    default:
      return toolName;
  }
}

interface DiffLine {
  kind: 'add' | 'del' | 'ctx';
  text: string;
}

function buildDiffLines(oldText: string, newText: string): DiffLine[] {
  const parts = diffLines(oldText, newText);
  const lines: DiffLine[] = [];
  for (const part of parts) {
    const kind: DiffLine['kind'] = part.added ? 'add' : part.removed ? 'del' : 'ctx';
    const rawLines = part.value.split('\n');
    if (rawLines.length > 0 && rawLines[rawLines.length - 1] === '') {
      rawLines.pop();
    }
    for (const line of rawLines) {
      lines.push({ kind, text: line });
    }
  }
  return lines;
}

export const ToolCard = memo(function ToolCard({ item, globalExpand }: ToolCardProps) {
  const [open, setOpen] = useState(false);
  const [showRawArgs, setShowRawArgs] = useState(false);

  useEffect(() => {
    if (globalExpand.version > 0) {
      setOpen(globalExpand.open);
    }
  }, [globalExpand.version, globalExpand.open]);

  useEffect(() => {
    if (item.status === 'error') {
      setOpen(true);
    }
  }, [item.status]);

  const parsedArgs = useMemo(() => parseArgs(item.arguments), [item.arguments]);
  const summaryText = useMemo(
    () => formatSummary(item.toolName, parsedArgs),
    [item.toolName, parsedArgs],
  );

  const editDiff = useMemo(() => {
    if (item.toolName !== 'edit' || !parsedArgs) return null;
    if (typeof parsedArgs.old_text !== 'string' || typeof parsedArgs.new_text !== 'string') {
      return null;
    }
    return buildDiffLines(parsedArgs.old_text, parsedArgs.new_text);
  }, [item.toolName, parsedArgs]);

  const statusText = useMemo(() => {
    if (item.status === 'running') return 'Running';
    const ms = typeof item.durationMs === 'number' ? ` · ${item.durationMs}ms` : '';
    return (item.status === 'error' ? 'Error' : 'Done') + ms;
  }, [item.status, item.durationMs]);

  const Icon = getToolIcon(item.toolName);
  const statusModifier = item.status === 'ok' ? '' : ` ${item.status}`;

  return (
    <details
      className={`detail-card tool-card${statusModifier}`}
      open={open}
      onToggle={(e) => {
        setOpen((e.currentTarget as HTMLDetailsElement).open);
      }}
    >
      <summary>
        <span className="tool-title">
          <ChevronRight size={14} className="chevron" />
          <Icon size={14} className="tool-icon" />
          <span className="ellipsis">{summaryText}</span>
        </span>
        <span
          className={`tool-status ${item.status === 'ok' ? 'ok' : item.status === 'error' ? 'err' : 'running'}`}
        >
          {item.status === 'running' && <LoadingDots />}
          <span>{statusText}</span>
        </span>
      </summary>
      <div className="tool-body">
        <div className="tool-section-header">
          <span className="tool-label">{editDiff && !showRawArgs ? 'Diff' : 'Arguments'}</span>
          {editDiff && (
            <button
              type="button"
              className="mini-toggle"
              onClick={() => setShowRawArgs((v) => !v)}
            >
              {showRawArgs ? <FileDiff size={12} /> : <Code2 size={12} />}
              <span>{showRawArgs ? 'Show Diff' : 'Show JSON'}</span>
            </button>
          )}
        </div>

        {editDiff && !showRawArgs ? (
          <div className="code-panel" role="region" aria-label="Edit diff">
            {editDiff.map((line, i) => (
              <div key={i} className={`diff-line ${line.kind}`}>
                <span className="diff-marker">
                  {line.kind === 'add' ? '+' : line.kind === 'del' ? '-' : ' '}
                </span>
                <span className="diff-text">{line.text || ' '}</span>
              </div>
            ))}
          </div>
        ) : (
          <pre className="code-panel tool-code">{prettyJSON(item.arguments)}</pre>
        )}

        <div className="tool-section-header">
          <span className="tool-label">
            Output{item.status === 'running' && item.output ? ' (live)' : ''}
          </span>
        </div>
        <pre className="code-panel tool-code">
          {item.output
            ? item.output
            : item.status === 'running'
              ? 'Waiting for output...'
              : '(no output)'}
        </pre>
      </div>
    </details>
  );
});
