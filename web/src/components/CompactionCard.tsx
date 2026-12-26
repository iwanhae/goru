import { ChevronRight, Minimize2 } from 'lucide-react';
import { MarkdownView } from './MarkdownView';
import { formatTokensCompact } from '../state/timeline';
import type { CompactionItem } from '../state/types';

interface CompactionCardProps {
  item: CompactionItem;
}

export function CompactionCard({ item }: CompactionCardProps) {
  const tokenLabel =
    item.tokensBefore > 0 ? `${formatTokensCompact(item.tokensBefore)} tok before` : '';

  return (
    <details className="compaction-card">
      <summary>
        <div className="compaction-title">
          <ChevronRight size={14} className="chevron" />
          <Minimize2 size={13} />
          <span>Context compacted</span>
          <span className="compaction-badge">{item.trigger}</span>
        </div>
        {tokenLabel && <span className="compaction-tokens">{tokenLabel}</span>}
      </summary>
      <div className="compaction-body">
        <MarkdownView content={item.summary} />
        {((item.modifiedFiles && item.modifiedFiles.length > 0) ||
          (item.readFiles && item.readFiles.length > 0)) && (
          <div className="compaction-files">
            {item.modifiedFiles && item.modifiedFiles.length > 0 && (
              <div className="compaction-file-group">
                <span className="tool-label">Modified</span>
                <div className="compaction-chips">
                  {item.modifiedFiles.map((f) => (
                    <span key={f} className="file-chip">
                      {f}
                    </span>
                  ))}
                </div>
              </div>
            )}
            {item.readFiles && item.readFiles.length > 0 && (
              <div className="compaction-file-group">
                <span className="tool-label">Read</span>
                <div className="compaction-chips">
                  {item.readFiles.map((f) => (
                    <span key={f} className="file-chip">
                      {f}
                    </span>
                  ))}
                </div>
              </div>
            )}
          </div>
        )}
      </div>
    </details>
  );
}
