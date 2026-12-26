import { useEffect, useMemo, useState } from 'react';
import { diffLines } from 'diff';
import {
  ChevronRight,
  Code2,
  FileDiff,
  FilePlus,
  FileText,
  Search,
  Terminal,
  Wrench,
} from 'lucide-react';
import type { ToolItem } from '../types';

interface ToolCardProps {
  item: ToolItem;
  globalExpand: { version: number; open: boolean };
}

function getToolIcon(toolName: string) {
  switch (toolName) {
    case 'read':
      return FileText;
    case 'write':
      return FilePlus;
    case 'edit':
      return FileDiff;
    case 'bash':
      return Terminal;
    case 'rg':
      return Search;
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
    case 'bash': {
      const cmd = typeof args.command === 'string' ? args.command.trim() : '';
      const firstLine = cmd.split(/\r?\n/)[0] || '';
      return firstLine ? `bash: ${truncate(firstLine, 72)}` : 'bash';
    }
    case 'rg': {
      const pattern = typeof args.pattern === 'string' ? args.pattern : '';
      const p = typeof args.path === 'string' && args.path.trim() ? ` in ${args.path}` : '';
      return pattern ? `rg "${truncate(pattern, 48)}"${p}` : `rg${p}`;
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
    // Remove only the single trailing empty element produced by a final newline.
    if (rawLines.length > 0 && rawLines[rawLines.length - 1] === '') {
      rawLines.pop();
    }
    for (const line of rawLines) {
      lines.push({ kind, text: line });
    }
  }
  return lines;
}

export function ToolCard({ item, globalExpand }: ToolCardProps) {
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

  return (
    <details
      className={`tool-card${item.status === 'error' ? ' error' : ''}${item.status === 'running' ? ' running' : ''}`}
      open={open}
      onToggle={(e) => {
        setOpen((e.currentTarget as HTMLDetailsElement).open);
      }}
    >
      <summary>
        <span className="tool-title">
          <ChevronRight size={14} className="chevron" />
          <Icon size={14} className="tool-icon" />
          <span className="tool-summary-text">{summaryText}</span>
        </span>
        <span
          className={`tool-status ${item.status === 'ok' ? 'ok' : item.status === 'error' ? 'err' : 'running'}`}
        >
          {item.status === 'running' && (
            <span className="loading-dots" aria-hidden="true">
              <span />
              <span />
              <span />
            </span>
          )}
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
          <div className="diff-view" role="region" aria-label="Edit diff">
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
          <pre className="tool-code">{prettyJSON(item.arguments)}</pre>
        )}

        <div className="tool-section-header">
          <span className="tool-label">
            Output{item.status === 'running' && item.output ? ' (live)' : ''}
          </span>
        </div>
        <pre className="tool-code">
          {item.output
            ? item.output
            : item.status === 'running'
              ? 'Waiting for output...'
              : '(no output)'}
        </pre>
      </div>
    </details>
  );
}
