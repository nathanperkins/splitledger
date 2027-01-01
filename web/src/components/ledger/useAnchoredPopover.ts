import {
  useCallback,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
  type CSSProperties,
} from 'react';

const VIEWPORT_MARGIN = 8;

interface UseAnchoredPopoverOptions {
  open: boolean;
  onClose: () => void;
  panelWidth: number;
  estimatedPanelHeight: number;
  repositionKey?: string;
  onEscape?: (event: KeyboardEvent) => boolean;
}

export function useAnchoredPopover({
  open,
  onClose,
  panelWidth,
  estimatedPanelHeight,
  repositionKey = '',
  onEscape,
}: UseAnchoredPopoverOptions) {
  const triggerRef = useRef<HTMLButtonElement>(null);
  const panelRef = useRef<HTMLDivElement>(null);
  const onEscapeRef = useRef(onEscape);

  useLayoutEffect(() => {
    onEscapeRef.current = onEscape;
  }, [onEscape]);

  const [panelStyle, setPanelStyle] = useState<CSSProperties | undefined>(undefined);

  const closePopover = useCallback(
    (restoreFocus: boolean) => {
      onClose();
      if (restoreFocus) {
        triggerRef.current?.focus();
      }
    },
    [onClose],
  );

  const updatePosition = useCallback(() => {
    const anchor = triggerRef.current;
    if (!anchor) {
      return;
    }
    const rect = anchor.getBoundingClientRect();
    const vw = window.innerWidth;
    const vh = window.innerHeight;
    const clampedWidth = Math.min(panelWidth, Math.max(240, vw - VIEWPORT_MARGIN * 2));
    const measuredHeight = panelRef.current?.offsetHeight || estimatedPanelHeight;

    let left = rect.left;
    if (left + clampedWidth > vw - VIEWPORT_MARGIN) {
      left = rect.right - clampedWidth;
    }
    left = Math.max(VIEWPORT_MARGIN, Math.min(left, vw - clampedWidth - VIEWPORT_MARGIN));

    const availableHeight = Math.max(0, vh - VIEWPORT_MARGIN * 2);
    const availableBelow = vh - (rect.bottom + 6) - VIEWPORT_MARGIN;
    const availableAbove = rect.top - 6 - VIEWPORT_MARGIN;
    const preferBelow = availableBelow >= measuredHeight || availableBelow >= availableAbove;

    let top: number;
    let maxHeight: number;
    if (preferBelow && availableBelow >= 200) {
      top = Math.max(VIEWPORT_MARGIN, rect.bottom + 6);
      maxHeight = Math.min(availableHeight, availableBelow);
    } else if (!preferBelow && availableAbove >= 200) {
      maxHeight = Math.min(availableHeight, availableAbove);
      const effectiveHeight = Math.min(measuredHeight, maxHeight);
      top = Math.max(VIEWPORT_MARGIN, rect.top - 6 - effectiveHeight);
    } else {
      maxHeight = Math.max(160, availableHeight);
      const effectiveHeight = Math.min(measuredHeight, maxHeight);
      top = Math.max(
        VIEWPORT_MARGIN,
        Math.min(rect.bottom + 6, vh - effectiveHeight - VIEWPORT_MARGIN),
      );
    }

    const nextStyle: CSSProperties = {
      position: 'fixed',
      top: `${Math.round(top)}px`,
      left: `${Math.round(left)}px`,
      inlineSize: `${Math.round(clampedWidth)}px`,
      maxBlockSize: `${Math.round(maxHeight)}px`,
    };
    setPanelStyle((prev) =>
      prev &&
      prev.top === nextStyle.top &&
      prev.left === nextStyle.left &&
      prev.inlineSize === nextStyle.inlineSize &&
      prev.maxBlockSize === nextStyle.maxBlockSize
        ? prev
        : nextStyle,
    );
  }, [panelWidth, estimatedPanelHeight]);

  useLayoutEffect(() => {
    if (!open) {
      setPanelStyle(undefined);
      return;
    }
    void repositionKey;
    updatePosition();
    const handleReposition = () => updatePosition();
    window.addEventListener('resize', handleReposition);
    window.addEventListener('scroll', handleReposition, true);
    return () => {
      window.removeEventListener('resize', handleReposition);
      window.removeEventListener('scroll', handleReposition, true);
    };
  }, [open, repositionKey, updatePosition]);

  useEffect(() => {
    if (!open) {
      return;
    }
    const handlePointerDown = (event: PointerEvent) => {
      const target = event.target;
      if (!(target instanceof Node)) {
        return;
      }
      if (triggerRef.current?.contains(target) || panelRef.current?.contains(target)) {
        return;
      }
      closePopover(false);
    };
    const handleKeyDown = (event: KeyboardEvent) => {
      if (event.key !== 'Escape') {
        return;
      }
      if (onEscapeRef.current?.(event)) {
        return;
      }
      event.preventDefault();
      event.stopPropagation();
      closePopover(true);
    };
    document.addEventListener('pointerdown', handlePointerDown);
    document.addEventListener('keydown', handleKeyDown, true);
    return () => {
      document.removeEventListener('pointerdown', handlePointerDown);
      document.removeEventListener('keydown', handleKeyDown, true);
    };
  }, [open, closePopover]);

  return { triggerRef, panelRef, panelStyle: open ? panelStyle : undefined, closePopover };
}
