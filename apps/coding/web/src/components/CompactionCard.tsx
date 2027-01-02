import { ChevronRight, Minimize2 } from 'lucide-react';
import { MarkdownView } from './MarkdownView';
import { formatTokensCompact } from '../state/contextMetrics';
import type { CompactionItem } from '../state/types';

interface CompactionCardProps {
  item: CompactionItem;
}

export function CompactionCard({ item }: CompactionCardProps) {
  const tokenLabel =
    item.tokensBefore > 0 ? `${formatTokensCompact(item.tokensBefore)} tok before` : '';

  return (
    <details className="detail-card compaction-card">
      <summary>
        <div className="compaction-title">
          <ChevronRight size={14} className="chevron" />
          <Minimize2 size={13} />
          <span>Context compacted</span>
          <span className="tag compaction-badge">{item.trigger}</span>
        </div>
        {tokenLabel && <span className="compaction-tokens">{tokenLabel}</span>}
      </summary>
      <div className="compaction-body">
        <MarkdownView content={item.summary} />
      </div>
    </details>
  );
}
