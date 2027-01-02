import type { ReactNode } from 'react';

interface EmptyStateProps {
  children: ReactNode;
}

export function EmptyState({ children }: EmptyStateProps) {
  return (
    <div className="empty-state">
      <h1 className="empty-greeting">What shall we work on?</h1>
      <div className="empty-composer-wrap">{children}</div>
    </div>
  );
}
