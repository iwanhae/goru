import { useEffect, useRef, type RefObject } from 'react';

interface PopoverDismissOptions {
  open: boolean;
  anchorRef: RefObject<HTMLElement | null>;
  triggerRef: RefObject<HTMLButtonElement | null>;
  onOpenChange: (open: boolean) => void;
}

export function usePopoverDismiss({
  open,
  anchorRef,
  triggerRef,
  onOpenChange,
}: PopoverDismissOptions): () => void {
  const onOpenChangeRef = useRef(onOpenChange);
  onOpenChangeRef.current = onOpenChange;

  useEffect(() => {
    if (!open) return;

    const handleMouseDown = (e: MouseEvent) => {
      const target = e.target as Node;
      if (anchorRef.current && !anchorRef.current.contains(target)) {
        onOpenChangeRef.current(false);
      }
    };

    const handleKeyDown = (e: globalThis.KeyboardEvent) => {
      if (e.key !== 'Escape') return;
      e.stopPropagation();
      triggerRef.current?.focus();
      onOpenChangeRef.current(false);
    };

    document.addEventListener('mousedown', handleMouseDown);
    document.addEventListener('keydown', handleKeyDown, true);
    return () => {
      document.removeEventListener('mousedown', handleMouseDown);
      document.removeEventListener('keydown', handleKeyDown, true);
    };
  }, [open, anchorRef, triggerRef]);

  return () => {
    triggerRef.current?.focus();
    onOpenChangeRef.current(false);
  };
}
