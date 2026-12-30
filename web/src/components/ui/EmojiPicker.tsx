import {
  lazy,
  Suspense,
  useCallback,
  useEffect,
  useId,
  useLayoutEffect,
  useRef,
  useState,
  type CSSProperties,
  type ReactNode,
} from 'react';
import {
  getPresetsForMode,
  getRecentEmojis,
  recordRecentEmoji,
  type EmojiPickerMode,
} from './emojiPresets';

const LazyEmojiPickerPanel = lazy(() => import('./EmojiPickerPanel'));

const MOBILE_QUERY = '(max-width: 600px)';
const VIEWPORT_MARGIN = 8;
const PANEL_WIDTH = 344;
const ESTIMATED_PANEL_HEIGHT = 416;

function supportsPopover(): boolean {
  return (
    typeof HTMLElement !== 'undefined' &&
    Object.hasOwn(HTMLElement.prototype, 'popover')
  );
}

interface EmojiPickerPopoverProps {
  open: boolean;
  mode: EmojiPickerMode;
  popoverId: string;
  anchorRef: React.RefObject<HTMLElement | null>;
  selectedEmoji?: string;
  reactedEmojis?: readonly string[];
  onSelect: (emoji: string) => void;
  onClose: () => void;
  onClear?: () => void;
  dialogLabel?: string;
}

export function EmojiPickerPopover({
  open,
  mode,
  popoverId,
  anchorRef,
  selectedEmoji,
  reactedEmojis,
  onSelect,
  onClose,
  onClear,
  dialogLabel = 'Emoji picker',
}: EmojiPickerPopoverProps) {
  const popoverRef = useRef<HTMLDivElement>(null);
  const [recentEmojis, setRecentEmojis] = useState<string[]>(() =>
    getRecentEmojis(mode),
  );
  const [isMobile, setIsMobile] = useState(() =>
    typeof window !== 'undefined' ? window.matchMedia(MOBILE_QUERY).matches : false,
  );
  const [panelStyle, setPanelStyle] = useState<CSSProperties | undefined>(undefined);
  const presets = getPresetsForMode(mode);
  const useNativePopover = supportsPopover();

  const onCloseRef = useRef(onClose);
  onCloseRef.current = onClose;

  useEffect(() => {
    if (!open) {
      return;
    }
    setRecentEmojis(getRecentEmojis(mode));
  }, [open, mode]);

  useEffect(() => {
    if (typeof window === 'undefined') {
      return;
    }
    const mq = window.matchMedia(MOBILE_QUERY);
    const update = () => setIsMobile(mq.matches);
    update();
    mq.addEventListener('change', update);
    return () => mq.removeEventListener('change', update);
  }, []);

  const updatePosition = useCallback(() => {
    if (isMobile) {
      setPanelStyle(undefined);
      return;
    }
    const anchor = anchorRef.current;
    if (!anchor) {
      return;
    }
    const rect = anchor.getBoundingClientRect();
    const vw = window.innerWidth;
    const vh = window.innerHeight;
    const panelWidth = Math.min(PANEL_WIDTH, vw - VIEWPORT_MARGIN * 2);
    const panelEl = popoverRef.current;
    const measuredHeight = panelEl?.offsetHeight || ESTIMATED_PANEL_HEIGHT;

    let left = rect.left;
    if (left + panelWidth > vw - VIEWPORT_MARGIN) {
      left = rect.right - panelWidth;
    }
    left = Math.max(VIEWPORT_MARGIN, Math.min(left, vw - panelWidth - VIEWPORT_MARGIN));

    // When opened inside a <dialog>, keep the popover below its header / × close button.
    const openDialog = anchor.closest('dialog[open]');
    const dialogHeader = openDialog?.querySelector<HTMLElement>(':scope > .modal-header');
    const dialogHeaderRect = dialogHeader?.getBoundingClientRect();
    const minTop =
      dialogHeaderRect && dialogHeaderRect.bottom > VIEWPORT_MARGIN
        ? Math.max(VIEWPORT_MARGIN, Math.ceil(dialogHeaderRect.bottom) + 6)
        : VIEWPORT_MARGIN;

    const availableHeight = Math.max(0, vh - minTop - VIEWPORT_MARGIN);
    const availableBelow = vh - (rect.bottom + 6) - VIEWPORT_MARGIN;
    const availableAbove = rect.top - 6 - minTop;
    const preferBelow =
      availableBelow >= measuredHeight || availableBelow >= availableAbove;

    let top: number;
    let maxHeight: number;
    if (preferBelow && availableBelow >= 180) {
      top = Math.max(minTop, rect.bottom + 6);
      maxHeight = Math.min(availableHeight, availableBelow);
    } else if (!preferBelow && availableAbove >= 180) {
      maxHeight = Math.min(availableHeight, availableAbove);
      const effectiveHeight = Math.min(measuredHeight, maxHeight);
      top = Math.max(minTop, rect.top - 6 - effectiveHeight);
    } else {
      maxHeight = Math.max(120, Math.min(availableHeight, vh - VIEWPORT_MARGIN * 2));
      const effectiveHeight = Math.min(measuredHeight, maxHeight);
      top = Math.max(minTop, Math.min(rect.bottom + 6, vh - effectiveHeight - VIEWPORT_MARGIN));
    }

    const nextStyle: CSSProperties = {
      position: 'fixed',
      top: `${Math.round(top)}px`,
      left: `${Math.round(left)}px`,
      width: `${Math.round(panelWidth)}px`,
      maxHeight: `${Math.round(maxHeight)}px`,
      margin: 0,
    };
    setPanelStyle((prev) =>
      prev &&
      prev.top === nextStyle.top &&
      prev.left === nextStyle.left &&
      prev.width === nextStyle.width &&
      prev.maxHeight === nextStyle.maxHeight
        ? prev
        : nextStyle,
    );
  }, [anchorRef, isMobile]);

  useLayoutEffect(() => {
    const el = popoverRef.current;
    if (!el) {
      return;
    }
    if (open) {
      if (useNativePopover && !el.matches(':popover-open')) {
        try {
          el.showPopover();
        } catch {
          // Ignore if already open or detached.
        }
      }
      updatePosition();
      const raf = window.requestAnimationFrame(updatePosition);
      const handleScrollOrResize = () => updatePosition();
      const resizeObserver =
        !isMobile && typeof ResizeObserver !== 'undefined'
          ? new ResizeObserver(() => updatePosition())
          : null;
      resizeObserver?.observe(el);
      window.addEventListener('resize', handleScrollOrResize);
      window.addEventListener('scroll', handleScrollOrResize, true);
      return () => {
        window.cancelAnimationFrame(raf);
        resizeObserver?.disconnect();
        window.removeEventListener('resize', handleScrollOrResize);
        window.removeEventListener('scroll', handleScrollOrResize, true);
      };
    } else if (useNativePopover && el.matches(':popover-open')) {
      try {
        el.hidePopover();
      } catch {
        // Ignore if already hidden.
      }
    }
  }, [open, useNativePopover, updatePosition, isMobile]);

  // Keep React open state in sync with native popover light-dismiss / Esc.
  useEffect(() => {
    const el = popoverRef.current;
    if (!el || !useNativePopover) {
      return;
    }
    const handleToggle = (e: Event) => {
      const toggleEvent = e as ToggleEvent;
      if (toggleEvent.newState === 'closed' && open) {
        onCloseRef.current();
      }
    };
    el.addEventListener('toggle', handleToggle);
    return () => el.removeEventListener('toggle', handleToggle);
  }, [open, useNativePopover]);

  // Fallback outside click + Esc dismissal when Popover API is unavailable.
  useEffect(() => {
    if (!open || useNativePopover) {
      return;
    }
    const handlePointerDown = (e: PointerEvent) => {
      const target = e.target as Node | null;
      if (!target) {
        return;
      }
      if (popoverRef.current?.contains(target)) {
        return;
      }
      if (anchorRef.current?.contains(target)) {
        return;
      }
      onCloseRef.current();
    };
    const handleKeyDown = (e: globalThis.KeyboardEvent) => {
      if (e.key === 'Escape') {
        e.preventDefault();
        e.stopPropagation();
        onCloseRef.current();
      }
    };
    document.addEventListener('pointerdown', handlePointerDown);
    document.addEventListener('keydown', handleKeyDown, true);
    return () => {
      document.removeEventListener('pointerdown', handlePointerDown);
      document.removeEventListener('keydown', handleKeyDown, true);
    };
  }, [open, useNativePopover, anchorRef]);

  const handleSelect = (emoji: string) => {
    const next = recordRecentEmoji(mode, emoji);
    setRecentEmojis(next);
    onSelect(emoji);
    onClose();
    window.requestAnimationFrame(() => {
      anchorRef.current?.focus({ preventScroll: true });
    });
  };

  const handleExplicitClose = () => {
    onClose();
    window.requestAnimationFrame(() => {
      anchorRef.current?.focus({ preventScroll: true });
    });
  };

  if (!open) {
    return null;
  }

  return (
    <div
      ref={popoverRef}
      id={popoverId}
      role="dialog"
      aria-label={dialogLabel}
      className={`emoji-picker-popover${isMobile ? ' emoji-picker-sheet' : ''}`}
      style={panelStyle}
      onClick={(e) => e.stopPropagation()}
      onPointerDown={(e) => e.stopPropagation()}
      onPointerUp={(e) => e.stopPropagation()}
      {...(useNativePopover
        ? ({ popover: 'auto' } as Record<string, string>)
        : {})}
    >
      <Suspense
        fallback={
          <div
            className="emoji-picker-panel-inner emoji-picker-fallback"
            onKeyDown={(e) => {
              if (e.key === 'Escape') {
                e.preventDefault();
                e.stopPropagation();
                handleExplicitClose();
              }
            }}
          >
            <div className="emoji-picker-header">
              <span className="emoji-picker-section-label">
                Loading full emoji picker…
              </span>
              <button
                type="button"
                className="emoji-picker-close-btn"
                aria-label="Close emoji picker"
                onClick={handleExplicitClose}
              >
                ×
              </button>
            </div>
            <div className="emoji-picker-presets">
              {recentEmojis.length > 0 && (
                <div className="emoji-picker-preset-group">
                  <span className="emoji-picker-section-label">Recent</span>
                  <div className="emoji-picker-quick-row">
                    {recentEmojis.slice(0, 8).map((em) => (
                      <button
                        key={em}
                        type="button"
                        className="emoji-picker-quick-btn"
                        aria-label={`Use ${em}`}
                        onClick={() => handleSelect(em)}
                      >
                        <span aria-hidden="true">{em}</span>
                      </button>
                    ))}
                  </div>
                </div>
              )}
              <div className="emoji-picker-preset-group">
                <span className="emoji-picker-section-label">
                  {mode === 'reaction' ? 'Quick reactions' : 'Common icons'}
                </span>
                <div className="emoji-picker-quick-row">
                  {presets.map((em) => (
                    <button
                      key={em}
                      type="button"
                      className="emoji-picker-quick-btn"
                      aria-label={`Use ${em}`}
                      onClick={() => handleSelect(em)}
                    >
                      <span aria-hidden="true">{em}</span>
                    </button>
                  ))}
                </div>
              </div>
            </div>
          </div>
        }
      >
        <LazyEmojiPickerPanel
          mode={mode}
          selectedEmoji={selectedEmoji}
          reactedEmojis={reactedEmojis}
          recentEmojis={recentEmojis}
          presets={presets}
          onSelect={handleSelect}
          onClose={handleExplicitClose}
          onClear={onClear}
        />
      </Suspense>
    </div>
  );
}

interface EmojiFieldProps {
  id: string;
  name?: string;
  label: string;
  value: string;
  onChange: (next: string) => void;
  placeholder?: string;
  maxLength?: number;
  disabled?: boolean;
  mode?: EmojiPickerMode;
  describedby?: string;
  hint?: ReactNode;
  invalid?: boolean;
  inputRef?: React.Ref<HTMLInputElement>;
  showClear?: boolean;
}

/**
 * Shared emoji input + lazy-loaded picker button.
 * Keeps direct native OS/mobile emoji keyboard input and pasting while offering
 * quick presets, recents, and full searchable Unicode browsing in a popover/sheet.
 */
export function EmojiField({
  id,
  name,
  label,
  value,
  onChange,
  placeholder = '🛒',
  maxLength = 32,
  disabled = false,
  mode = 'expense',
  describedby,
  hint,
  invalid = false,
  inputRef,
  showClear = true,
}: EmojiFieldProps) {
  const [open, setOpen] = useState(false);
  const triggerRef = useRef<HTMLButtonElement>(null);
  const popoverId = useId();
  const displayEmoji = value.trim();

  return (
    <div className="field">
      <label htmlFor={id}>{label}</label>
      <div className="emoji-field-row">
        <button
          ref={triggerRef}
          type="button"
          className="emoji-field-trigger"
          disabled={disabled}
          aria-expanded={open}
          aria-controls={open ? popoverId : undefined}
          aria-label={
            displayEmoji
              ? `Choose emoji (current: ${displayEmoji})`
              : 'Choose emoji'
          }
          onClick={() => setOpen((v) => !v)}
        >
          <span aria-hidden="true">{displayEmoji || '😀'}</span>
        </button>
        <input
          ref={inputRef}
          id={id}
          name={name}
          type="text"
          className="input emoji-field-input"
          placeholder={placeholder}
          maxLength={maxLength}
          disabled={disabled}
          aria-invalid={invalid}
          aria-describedby={describedby}
          value={value}
          onChange={(e) => onChange(e.target.value)}
        />
        {showClear && displayEmoji !== '' && (
          <button
            type="button"
            className="btn btn-ghost btn-sm emoji-field-clear"
            disabled={disabled}
            aria-label="Clear emoji"
            onClick={() => onChange('')}
          >
            Clear
          </button>
        )}
      </div>
      {hint}
      <EmojiPickerPopover
        open={open}
        mode={mode}
        popoverId={popoverId}
        anchorRef={triggerRef}
        selectedEmoji={displayEmoji}
        dialogLabel="Choose icon emoji"
        onSelect={(emoji) => onChange(emoji)}
        onClear={showClear ? () => onChange('') : undefined}
        onClose={() => setOpen(false)}
      />
    </div>
  );
}
