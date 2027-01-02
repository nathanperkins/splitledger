import {
  type PointerEvent as ReactPointerEvent,
  useCallback,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
} from 'react';
import {
  type SpendingCardId,
  type SpendingLayoutPrefs,
  isCustomSpendingLayout,
  loadSpendingLayoutPrefs,
  moveSpendingCard,
  moveSpendingCardToIndex,
  resetSpendingLayoutPrefs,
  saveSpendingLayoutPrefs,
  toggleSpendingCardCollapsed,
  toggleSpendingControlsCollapsed,
} from '../../lib/spendingLayout';

function prefersReducedMotion(): boolean {
  return (
    typeof window !== 'undefined' &&
    typeof window.matchMedia === 'function' &&
    window.matchMedia('(prefers-reduced-motion: reduce)').matches
  );
}

interface PendingMoveTransition {
  movedCardId: SpendingCardId;
  prevRects: Map<SpendingCardId, { left: number; top: number }>;
  focusDir?: 'up' | 'down';
  scrollIntoView: boolean;
}

interface UseSpendingCardLayoutOptions {
  onResetLayout?: () => void;
  matchingExpanded?: boolean;
  onToggleMatchingExpanded?: () => void;
}

export function useSpendingCardLayout(options?: UseSpendingCardLayoutOptions) {
  const [prefs, setPrefs] = useState<SpendingLayoutPrefs>(() => loadSpendingLayoutPrefs());
  const [customizeMode, setCustomizeMode] = useState(false);
  const [announcement, setAnnouncement] = useState('');
  const prefsRef = useRef<SpendingLayoutPrefs>(prefs);
  prefsRef.current = prefs;
  const listRef = useRef<HTMLDivElement | null>(null);
  const customizeBtnRef = useRef<HTMLButtonElement | null>(null);
  const controlsCollapseBtnRef = useRef<HTMLButtonElement | null>(null);
  const announceTimerRef = useRef<number | null>(null);
  const pendingTransitionRef = useRef<PendingMoveTransition | null>(null);
  const pendingCollapseFocusRef = useRef<SpendingCardId | null>(null);
  const pendingControlsCollapseFocusRef = useRef(false);
  const pendingResetFocusRef = useRef(false);
  const activeDragCleanupRef = useRef<(() => void) | null>(null);
  const dragTokenRef = useRef(0);
  const elementDragTokenRef = useRef<WeakMap<HTMLElement, number>>(new WeakMap());
  const onResetLayoutRef = useRef(options?.onResetLayout);
  onResetLayoutRef.current = options?.onResetLayout;
  const onToggleMatchingExpandedRef = useRef(options?.onToggleMatchingExpanded);
  onToggleMatchingExpandedRef.current = options?.onToggleMatchingExpanded;

  const isCustomLayout = isCustomSpendingLayout(prefs);

  const announce = useCallback((message: string) => {
    if (announceTimerRef.current !== null) {
      window.clearTimeout(announceTimerRef.current);
      announceTimerRef.current = null;
    }
    setAnnouncement('');
    announceTimerRef.current = window.setTimeout(() => {
      announceTimerRef.current = null;
      setAnnouncement(message);
    }, 30);
  }, []);

  useEffect(() => {
    return () => {
      if (announceTimerRef.current !== null) {
        window.clearTimeout(announceTimerRef.current);
      }
      if (activeDragCleanupRef.current) {
        activeDragCleanupRef.current();
      }
    };
  }, []);

  const captureItemRects = useCallback((): Map<SpendingCardId, { left: number; top: number }> => {
    const rects = new Map<SpendingCardId, { left: number; top: number }>();
    const listEl = listRef.current;
    if (!listEl) {
      return rects;
    }
    const scrollX = window.scrollX;
    const scrollY = window.scrollY;
    const items = listEl.querySelectorAll<HTMLElement>('[data-spending-card-id]');
    for (const el of items) {
      const id = el.dataset.spendingCardId as SpendingCardId | undefined;
      if (id) {
        const rect = el.getBoundingClientRect();
        rects.set(id, { left: rect.left + scrollX, top: rect.top + scrollY });
      }
    }
    return rects;
  }, []);

  useLayoutEffect(() => {
    const focusCardId = pendingCollapseFocusRef.current;
    if (!focusCardId) {
      return;
    }
    pendingCollapseFocusRef.current = null;
    const btn = listRef.current?.querySelector<HTMLButtonElement>(
      `[data-spending-card-id="${focusCardId}"] [data-spending-collapse-btn]`,
    );
    if (btn) {
      btn.focus({ preventScroll: true });
    }
  }, [prefs.collapsed, options?.matchingExpanded]);

  useLayoutEffect(() => {
    if (!pendingControlsCollapseFocusRef.current) {
      return;
    }
    pendingControlsCollapseFocusRef.current = false;
    controlsCollapseBtnRef.current?.focus({ preventScroll: true });
  }, [prefs.controlsCollapsed]);

  useLayoutEffect(() => {
    if (!pendingResetFocusRef.current || isCustomLayout) {
      return;
    }
    pendingResetFocusRef.current = false;
    customizeBtnRef.current?.focus({ preventScroll: true });
  }, [isCustomLayout]);

  useLayoutEffect(() => {
    const pending = pendingTransitionRef.current;
    if (!pending) {
      return;
    }
    pendingTransitionRef.current = null;

    const listEl = listRef.current;
    if (!listEl) {
      return;
    }

    const movedEl = listEl.querySelector<HTMLElement>(
      `[data-spending-card-id="${pending.movedCardId}"]`,
    );

    if (movedEl && pending.scrollIntoView) {
      movedEl.scrollIntoView({ block: 'nearest', inline: 'nearest' });
    }

    if (movedEl && pending.focusDir) {
      const siblingDir = pending.focusDir === 'up' ? 'down' : 'up';
      const preferred = movedEl.querySelector<HTMLButtonElement>(
        `button[data-move-dir="${pending.focusDir}"]`,
      );
      const fallback = movedEl.querySelector<HTMLButtonElement>(
        `button[data-move-dir="${siblingDir}"]`,
      );
      const target = preferred && !preferred.disabled ? preferred : fallback;
      if (target && !target.disabled) {
        target.focus({ preventScroll: true });
      }
    }

    if (!prefersReducedMotion() && typeof Element.prototype.animate === 'function') {
      const scrollX = window.scrollX;
      const scrollY = window.scrollY;
      const items = listEl.querySelectorAll<HTMLElement>('[data-spending-card-id]');
      for (const el of items) {
        const id = el.dataset.spendingCardId as SpendingCardId | undefined;
        if (!id) {
          continue;
        }
        const prev = pending.prevRects.get(id);
        if (!prev) {
          continue;
        }
        el.getAnimations().forEach((anim) => anim.finish());
        const next = el.getBoundingClientRect();
        // Compare document-relative positions so scrollIntoView never induces phantom vertical jumps.
        const dx = prev.left - (next.left + scrollX);
        const dy = prev.top - (next.top + scrollY);
        if (Math.abs(dx) < 1 && Math.abs(dy) < 1) {
          continue;
        }
        el.animate([{ translate: `${dx}px ${dy}px` }, { translate: '0px 0px' }], {
          duration: 180,
          easing: 'cubic-bezier(0.2, 0, 0, 1)',
        });
      }
    }
  }, [prefs.order]);

  const handleToggleCustomize = useCallback(() => {
    setCustomizeMode((prev) => !prev);
  }, []);

  const handleToggleCollapsed = useCallback((cardId: SpendingCardId) => {
    if (cardId === 'matching' && onToggleMatchingExpandedRef.current) {
      pendingCollapseFocusRef.current = cardId;
      onToggleMatchingExpandedRef.current();
      return;
    }
    const prev = prefsRef.current;
    const next: SpendingLayoutPrefs = {
      order: prev.order,
      collapsed: toggleSpendingCardCollapsed(prev.collapsed, cardId),
      ...(prev.controlsCollapsed ? { controlsCollapsed: true } : {}),
    };
    prefsRef.current = next;
    pendingCollapseFocusRef.current = cardId;
    setPrefs(next);
    saveSpendingLayoutPrefs(next);
  }, []);

  const handleToggleControlsCollapsed = useCallback(() => {
    const prev = prefsRef.current;
    const next = toggleSpendingControlsCollapsed(prev);
    prefsRef.current = next;
    pendingControlsCollapseFocusRef.current = true;
    if (next.controlsCollapsed) {
      setCustomizeMode(false);
    }
    setPrefs(next);
    saveSpendingLayoutPrefs(next);
  }, []);

  const handleResetLayout = useCallback(() => {
    const active = document.activeElement;
    const wasResetFocused =
      active instanceof HTMLElement && active.classList.contains('spending-reset-layout-btn');
    const next = resetSpendingLayoutPrefs();
    prefsRef.current = next;
    if (wasResetFocused) {
      pendingResetFocusRef.current = true;
    }
    setPrefs(next);
    onResetLayoutRef.current?.();
    announce('Reset Spending dashboard layout to default order');
  }, [announce]);

  const handleMoveCard = useCallback(
    (
      cardId: SpendingCardId,
      direction: 'up' | 'down',
      visibleIds: readonly SpendingCardId[],
      title: string,
    ) => {
      const prev = prefsRef.current;
      const nextOrder = moveSpendingCard(prev.order, cardId, direction, visibleIds);
      if (
        nextOrder.length === prev.order.length &&
        nextOrder.every((id, idx) => id === prev.order[idx])
      ) {
        return;
      }
      const prevRects = captureItemRects();
      const next: SpendingLayoutPrefs = {
        ...prev,
        order: nextOrder,
      };
      prefsRef.current = next;
      pendingTransitionRef.current = {
        movedCardId: cardId,
        prevRects,
        focusDir: direction,
        scrollIntoView: true,
      };
      setPrefs(next);
      saveSpendingLayoutPrefs(next);

      const visibleSet = new Set<SpendingCardId>(visibleIds);
      const orderedVisible = nextOrder.filter((id) => visibleSet.has(id));
      const newPos = orderedVisible.indexOf(cardId) + 1;
      if (newPos > 0) {
        announce(`Moved ${title} ${direction} to position ${newPos} of ${orderedVisible.length}`);
      }
    },
    [announce, captureItemRects],
  );

  const handleStartPointerDrag = useCallback(
    (
      cardId: SpendingCardId,
      handleEl: HTMLButtonElement,
      event: ReactPointerEvent<HTMLButtonElement>,
      visibleIds: readonly SpendingCardId[],
      title: string,
    ) => {
      if (event.button !== 0 || activeDragCleanupRef.current) {
        return;
      }
      const listEl = listRef.current;
      if (!listEl) {
        return;
      }

      const draggedEl = listEl.querySelector<HTMLElement>(`[data-spending-card-id="${cardId}"]`);
      if (!draggedEl) {
        return;
      }

      const items = Array.from(listEl.querySelectorAll<HTMLElement>('[data-spending-card-id]'));
      const dragIdx = items.indexOf(draggedEl);
      if (dragIdx < 0 || items.length <= 1) {
        return;
      }

      event.preventDefault();
      const activePointerId = event.pointerId;
      const token = dragTokenRef.current + 1;
      dragTokenRef.current = token;
      elementDragTokenRef.current.set(draggedEl, token);
      const startClientY = event.clientY;
      const startScrollY = window.scrollY;
      let latestClientY = event.clientY;
      let targetInsertIdx = dragIdx;
      let rafId: number | null = null;
      let lastFrameTime = 0;
      let finished = false;

      draggedEl.getAnimations().forEach((anim) => anim.finish());
      draggedEl.classList.add('is-dragging');
      document.documentElement.classList.add('is-spending-dragging');

      try {
        handleEl.setPointerCapture(activePointerId);
      } catch {
        // Ignore if pointer capture is unavailable in synthetic tests.
      }

      const clearDropMarker = () => {
        listEl.removeAttribute('data-drop');
        listEl.style.removeProperty('--drop-x');
        listEl.style.removeProperty('--drop-y');
        listEl.style.removeProperty('--drop-w');
      };

      const isSnapshotValid = () =>
        draggedEl.isConnected &&
        listEl.isConnected &&
        items.every((el) => el.isConnected) &&
        listEl.querySelectorAll('[data-spending-card-id]').length === items.length;

      const stopAutoScroll = () => {
        if (rafId !== null) {
          window.cancelAnimationFrame(rafId);
          rafId = null;
        }
        lastFrameTime = 0;
      };

      const cleanup = (animateBack: boolean) => {
        if (finished) {
          return;
        }
        finished = true;
        stopAutoScroll();
        clearDropMarker();
        document.documentElement.classList.remove('is-spending-dragging');
        document.removeEventListener('pointermove', onPointerMove);
        document.removeEventListener('pointerup', onPointerUp);
        document.removeEventListener('pointercancel', onPointerCancel);
        document.removeEventListener('keydown', onKeyDown);
        handleEl.removeEventListener('lostpointercapture', onLostPointerCapture);
        activeDragCleanupRef.current = null;

        try {
          if (handleEl.hasPointerCapture(activePointerId)) {
            handleEl.releasePointerCapture(activePointerId);
          }
        } catch {
          // Ignore release failures.
        }

        if (
          animateBack &&
          draggedEl.isConnected &&
          !prefersReducedMotion() &&
          typeof Element.prototype.animate === 'function'
        ) {
          const currentTranslate = draggedEl.style.translate || '0px 0px';
          draggedEl.style.translate = '';
          const anim = draggedEl.animate(
            [{ translate: currentTranslate }, { translate: '0px 0px' }],
            { duration: 160, easing: 'cubic-bezier(0.2, 0, 0, 1)' },
          );
          anim.finished
            .catch(() => {})
            .finally(() => {
              if (elementDragTokenRef.current.get(draggedEl) === token) {
                draggedEl.classList.remove('is-dragging');
              }
            });
        } else {
          draggedEl.style.translate = '';
          if (elementDragTokenRef.current.get(draggedEl) === token) {
            draggedEl.classList.remove('is-dragging');
          }
        }
      };

      const updateDropPosition = (clientY: number) => {
        if (!isSnapshotValid()) {
          cleanup(false);
          return;
        }
        const listRect = listEl.getBoundingClientRect();
        const dy = clientY - startClientY + (window.scrollY - startScrollY);
        draggedEl.style.translate = `0px ${dy}px`;

        const pointerInList = Math.max(0, Math.min(listEl.offsetHeight, clientY - listRect.top));
        let insertIdx = items.length;
        for (let i = 0; i < items.length; i += 1) {
          const item = items[i]!;
          const midpoint = item.offsetTop + item.offsetHeight / 2;
          if (pointerInList < midpoint) {
            insertIdx = i;
            break;
          }
        }
        targetInsertIdx = insertIdx;

        if (insertIdx === dragIdx || insertIdx === dragIdx + 1) {
          clearDropMarker();
          return;
        }

        let markerY: number;
        if (insertIdx === 0) {
          markerY = listRect.top + items[0]!.offsetTop - 4;
        } else if (insertIdx === items.length) {
          const last = items[items.length - 1]!;
          markerY = listRect.top + last.offsetTop + last.offsetHeight + 4;
        } else {
          const prev = items[insertIdx - 1]!;
          const next = items[insertIdx]!;
          const prevBottom = listRect.top + prev.offsetTop + prev.offsetHeight;
          const nextTop = listRect.top + next.offsetTop;
          markerY = (prevBottom + nextTop) / 2;
        }

        listEl.setAttribute('data-drop', 'true');
        listEl.style.setProperty('--drop-x', `${Math.round(listRect.left + 4)}px`);
        listEl.style.setProperty('--drop-y', `${Math.round(markerY)}px`);
        listEl.style.setProperty('--drop-w', `${Math.max(40, Math.round(listRect.width - 8))}px`);
      };

      const tickAutoScroll = (now: number) => {
        if (finished) {
          return;
        }
        if (!isSnapshotValid()) {
          cleanup(false);
          return;
        }
        const edgeZone = 72;
        const maxSpeed = 680;
        let velocity = 0;
        if (latestClientY < edgeZone) {
          const ratio = Math.min(1.5, (edgeZone - latestClientY) / edgeZone);
          velocity = -maxSpeed * ratio;
        } else if (latestClientY > window.innerHeight - edgeZone) {
          const ratio = Math.min(1.5, (latestClientY - (window.innerHeight - edgeZone)) / edgeZone);
          velocity = maxSpeed * ratio;
        }

        if (velocity !== 0) {
          const dt = lastFrameTime > 0 ? Math.min(0.05, (now - lastFrameTime) / 1000) : 0.016;
          lastFrameTime = now;
          window.scrollBy(0, velocity * dt);
          updateDropPosition(latestClientY);
        } else {
          lastFrameTime = now;
        }
        rafId = window.requestAnimationFrame(tickAutoScroll);
      };

      const onPointerMove = (moveEvent: PointerEvent) => {
        if (moveEvent.pointerId !== activePointerId) {
          return;
        }
        if (!isSnapshotValid()) {
          cleanup(false);
          return;
        }
        latestClientY = moveEvent.clientY;
        updateDropPosition(latestClientY);
      };

      const onPointerUp = (upEvent: PointerEvent) => {
        if (upEvent.pointerId !== activePointerId) {
          return;
        }
        if (!isSnapshotValid()) {
          cleanup(false);
          return;
        }
        const isNoOp = targetInsertIdx === dragIdx || targetInsertIdx === dragIdx + 1;
        if (isNoOp) {
          cleanup(true);
          return;
        }

        const prev = prefsRef.current;
        const targetVisIdx = targetInsertIdx > dragIdx ? targetInsertIdx - 1 : targetInsertIdx;
        const nextOrder = moveSpendingCardToIndex(prev.order, cardId, targetVisIdx, visibleIds);
        if (
          nextOrder.length === prev.order.length &&
          nextOrder.every((id, idx) => id === prev.order[idx])
        ) {
          cleanup(true);
          return;
        }

        const prevRects = captureItemRects();
        cleanup(false);

        const next: SpendingLayoutPrefs = {
          ...prev,
          order: nextOrder,
        };
        prefsRef.current = next;
        pendingTransitionRef.current = {
          movedCardId: cardId,
          prevRects,
          scrollIntoView: true,
        };
        setPrefs(next);
        saveSpendingLayoutPrefs(next);

        const visibleSet = new Set<SpendingCardId>(visibleIds);
        const orderedVisible = nextOrder.filter((id) => visibleSet.has(id));
        const newPos = orderedVisible.indexOf(cardId) + 1;
        if (newPos > 0) {
          announce(`Moved ${title} to position ${newPos} of ${orderedVisible.length}`);
        }
      };

      const onPointerCancel = (cancelEvent: PointerEvent) => {
        if (cancelEvent.pointerId !== activePointerId) {
          return;
        }
        cleanup(true);
      };

      const onLostPointerCapture = () => {
        cleanup(true);
      };

      const onKeyDown = (keyEvent: KeyboardEvent) => {
        if (keyEvent.key === 'Escape') {
          keyEvent.preventDefault();
          cleanup(true);
          announce(`Cancelled moving ${title}`);
        }
      };

      activeDragCleanupRef.current = () => cleanup(false);
      document.addEventListener('pointermove', onPointerMove);
      document.addEventListener('pointerup', onPointerUp);
      document.addEventListener('pointercancel', onPointerCancel);
      document.addEventListener('keydown', onKeyDown);
      handleEl.addEventListener('lostpointercapture', onLostPointerCapture);
      updateDropPosition(latestClientY);
      rafId = window.requestAnimationFrame(tickAutoScroll);
    },
    [announce, captureItemRects],
  );

  return {
    prefs,
    customizeMode,
    isCustomLayout,
    controlsCollapsed: Boolean(prefs.controlsCollapsed),
    announcement,
    listRef,
    customizeBtnRef,
    controlsCollapseBtnRef,
    handleToggleCustomize,
    handleToggleCollapsed,
    handleToggleControlsCollapsed,
    handleResetLayout,
    handleMoveCard,
    handleStartPointerDrag,
  };
}
