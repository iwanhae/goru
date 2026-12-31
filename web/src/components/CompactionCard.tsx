import { ChevronRight, Minimize2 } from 'lucide-react';
import { MarkdownView } from './MarkdownView';
import { formatTokensCompact } from '../state/contextMetrics';
import type { CompactionItem } from '../state/types';

interface CompactionCardProps {
  item: CompactionItem;
}

const FILE_GROUPS = [
  { label: 'Modified', files: 'modifiedFiles' },
  { label: 'Read', files: 'readFiles' },
] as const;

export function CompactionCard({ item }: CompactionCardProps) {
  const tokenLabel =
    item.tokensBefore > 0 ? `${formatTokensCompact(item.tokensBefore)} tok before` : '';
  const fileGroups = FILE_GROUPS.flatMap(({ label, files }) => {
    const paths = item[files];
    return paths && paths.length > 0 ? [{ label, paths }] : [];
  });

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
        {fileGroups.length > 0 && (
          <div className="compaction-files">
            {fileGroups.map(({ label, paths }) => (
              <div key={label} className="compaction-file-group">
                <span className="tool-label">{label}</span>
                <div className="compaction-chips">
                  {paths.map((path) => (
                    <span key={path} className="file-chip">
                      {path}
                    </span>
                  ))}
                </div>
              </div>
            ))}
          </div>
        )}
      </div>
    </details>
  );
}
