import { Check, Copy } from 'lucide-react';
import { useCopyFeedback } from './useCopyFeedback';

interface CopyButtonProps {
  text: string;
}

export function CopyButton({ text }: CopyButtonProps) {
  const { copied, copy } = useCopyFeedback();

  return (
    <button
      type="button"
      className="icon-btn ghost-icon-btn sm"
      onClick={() => void copy(text)}
      title={copied ? 'Copied' : 'Copy'}
      aria-label={copied ? 'Copied' : 'Copy message'}
    >
      {copied ? <Check size={14} /> : <Copy size={14} />}
    </button>
  );
}
