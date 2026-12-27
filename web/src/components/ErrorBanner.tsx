import { AlertTriangle, X } from 'lucide-react';

interface ErrorBannerProps {
  message: string;
  onDismiss: () => void;
}

export function ErrorBanner({ message, onDismiss }: ErrorBannerProps) {
  return (
    <div className="alert error-banner" role="alert">
      <AlertTriangle size={14} className="error-banner-icon" />
      <span className="error-banner-text">{message}</span>
      <button
        type="button"
        className="icon-btn ghost-icon-btn sm error-banner-dismiss"
        onClick={onDismiss}
        title="Dismiss"
        aria-label="Dismiss error"
      >
        <X size={14} />
      </button>
    </div>
  );
}
