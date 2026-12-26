import type { ComponentProps } from 'react';
import { Composer } from './Composer';

type EmptyStateProps = Omit<ComponentProps<typeof Composer>, 'variant'>;

export function EmptyState(props: EmptyStateProps) {
  return (
    <div className="empty-state">
      <h1 className="empty-greeting">What shall we work on?</h1>
      <div className="empty-composer-wrap">
        <Composer {...props} variant="centered" />
      </div>
    </div>
  );
}
