import { ArrowLeft, Bot } from 'lucide-react';
import { SessionStatusBadge } from './SessionStatusBadge';
import { sessionStatus } from '../state/sessionTree';
import type { SessionSummary } from '../state/types';

interface SubagentHeaderProps {
  session: SessionSummary;
  onOpenParent: (id: string) => void;
  disabled?: boolean;
}

export function SubagentHeader({ session, onOpenParent, disabled = false }: SubagentHeaderProps) {
  const parentId = session.parent_id;
  const agent = session.agent || 'Subagent';
  const title = session.title || 'Subagent session';
  return (
    <header className="subagent-header">
      <div className="subagent-header-inner">
        <span className="subagent-agent-badge" title={`Agent: ${agent}`}>
          <Bot size={13} aria-hidden="true" />
          <span>{agent}</span>
        </span>
        <span className="subagent-header-title ellipsis" title={title}>
          {title}
        </span>
        <SessionStatusBadge status={sessionStatus(session)} showLabel />
        {parentId && (
          <button
            type="button"
            className="subagent-parent-btn"
            disabled={disabled}
            title="Open parent session"
            onClick={() => onOpenParent(parentId)}
          >
            <ArrowLeft size={13} aria-hidden="true" />
            <span>Parent session</span>
          </button>
        )}
      </div>
    </header>
  );
}
