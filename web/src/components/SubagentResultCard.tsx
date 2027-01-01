import { Bot, ChevronRight, CircleAlert } from 'lucide-react';
import { MarkdownView } from './MarkdownView';
import { subagentStatusIsError } from '../state/recordProjection';
import type { NotificationItem } from '../state/types';

interface SubagentResultCardProps {
  item: NotificationItem;
  onOpenChild?: (id: string) => void;
  disabled?: boolean;
}

export function SubagentResultCard({ item, onOpenChild, disabled = false }: SubagentResultCardProps) {
  const childId = item.childId;
  const agent = item.agent || 'Subagent';
  const title = item.title || 'Subagent result';
  const failed = item.isError || subagentStatusIsError(item.status);
  const body = item.text || (failed ? 'The subagent failed without output.' : 'The subagent returned no output.');
  const outcome =
    item.status === 'interrupted'
      ? 'interrupted'
      : item.status === 'canceled'
        ? 'canceled'
        : failed
          ? 'failed'
          : 'result';
  const badgeLabel =
    item.status === 'interrupted'
      ? 'Interrupted'
      : item.status === 'canceled'
        ? 'Canceled'
        : 'Failed';
  const showErrorBadge = failed || item.status === 'canceled';
  return (
    <article className={`subagent-card${showErrorBadge ? ' error' : ''}`} aria-label={`Subagent ${outcome} from ${agent}`}>
      <header className="subagent-card-head">
        <span className="subagent-agent-badge" title={`Agent: ${agent}`}>
          <Bot size={13} aria-hidden="true" />
          <span>{agent}</span>
        </span>
        <span className="subagent-card-title ellipsis" title={title}>
          {title}
        </span>
        {showErrorBadge && (
          <span className="subagent-card-failed">
            <CircleAlert size={13} aria-hidden="true" />
            <span>{badgeLabel}</span>
          </span>
        )}
        {onOpenChild && childId && (
          <button
            type="button"
            className="subagent-card-open"
            title="Open subagent session"
            disabled={disabled}
            onClick={() => onOpenChild(childId)}
          >
            <span>Open session</span>
            <ChevronRight size={13} aria-hidden="true" />
          </button>
        )}
      </header>
      <div className="subagent-card-body">
        <MarkdownView content={body} />
      </div>
    </article>
  );
}
