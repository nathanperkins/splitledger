import {
  useEffect,
  useId,
  useMemo,
  useRef,
  useState,
  type FocusEvent,
  type KeyboardEvent,
  type PointerEvent,
  type RefObject,
} from 'react';
import { rankTextSuggestions } from '../../lib/textSuggestions';

export interface AutocompleteInputProps {
  id: string;
  name?: string;
  value: string;
  onChange: (next: string) => void;
  suggestions: readonly string[];
  prioritized?: readonly string[];
  prioritizedBadge?: string;
  listboxLabel?: string;
  maxSuggestions?: number;
  className?: string;
  placeholder?: string;
  maxLength?: number;
  disabled?: boolean;
  required?: boolean;
  inputRef?: RefObject<HTMLInputElement | null>;
  'aria-invalid'?: boolean | 'true' | 'false';
  'aria-describedby'?: string;
  'data-initial-focus'?: 'true' | boolean;
}

function shouldFlipListboxUp(anchor: HTMLElement): boolean {
  const rect = anchor.getBoundingClientRect();
  let topBound = 0;
  let bottomBound = window.innerHeight;
  let parent = anchor.parentElement;
  while (parent) {
    const oy = window.getComputedStyle(parent).overflowY;
    if (oy === 'auto' || oy === 'scroll' || oy === 'overlay') {
      const pRect = parent.getBoundingClientRect();
      topBound = Math.max(topBound, pRect.top);
      bottomBound = Math.min(bottomBound, pRect.bottom);
      break;
    }
    parent = parent.parentElement;
  }
  const spaceBelow = bottomBound - rect.bottom;
  const spaceAbove = rect.top - topBound;
  return spaceBelow < 200 && spaceAbove > spaceBelow;
}

export function AutocompleteInput({
  id,
  name,
  value,
  onChange,
  suggestions,
  prioritized,
  prioritizedBadge = 'For payee',
  listboxLabel = 'Suggestions',
  maxSuggestions = 8,
  className = 'input',
  placeholder,
  maxLength,
  disabled = false,
  required = false,
  inputRef,
  'aria-invalid': ariaInvalid,
  'aria-describedby': ariaDescribedBy,
  'data-initial-focus': dataInitialFocus,
}: AutocompleteInputProps) {
  const reactId = useId();
  const listboxId = `${id}-listbox-${reactId.replace(/[^a-zA-Z0-9_-]/g, '')}`;
  const [open, setOpen] = useState(false);
  const [activeIndex, setActiveIndex] = useState(-1);
  const [flipUp, setFlipUp] = useState(false);
  const readyForFocusOpenRef = useRef(false);
  const wrapperRef = useRef<HTMLDivElement>(null);
  const optionRefs = useRef<Array<HTMLLIElement | null>>([]);

  useEffect(() => {
    const raf = window.requestAnimationFrame(() => {
      readyForFocusOpenRef.current = true;
    });
    return () => window.cancelAnimationFrame(raf);
  }, []);

  const options = useMemo(
    () =>
      rankTextSuggestions(value, suggestions, {
        prioritized,
        maxResults: maxSuggestions,
      }),
    [value, suggestions, prioritized, maxSuggestions],
  );

  const isOpen = open && !disabled && options.length > 0;
  const safeActiveIndex =
    isOpen && activeIndex >= 0 && activeIndex < options.length ? activeIndex : -1;

  useEffect(() => {
    if (isOpen && wrapperRef.current) {
      setFlipUp(shouldFlipListboxUp(wrapperRef.current));
    }
  }, [isOpen, options.length]);

  useEffect(() => {
    if (safeActiveIndex >= 0) {
      optionRefs.current[safeActiveIndex]?.scrollIntoView?.({ block: 'nearest' });
    }
  }, [safeActiveIndex]);

  useEffect(() => {
    if (disabled && open) {
      setOpen(false);
      setActiveIndex(-1);
    }
  }, [disabled, open]);

  const close = () => {
    setOpen(false);
    setActiveIndex(-1);
  };

  const selectOption = (nextValue: string) => {
    onChange(nextValue);
    close();
  };

  const handleFocus = (_e: FocusEvent<HTMLInputElement>) => {
    if (!disabled && readyForFocusOpenRef.current) {
      setOpen(true);
    }
  };

  const handlePointerDown = (_e: PointerEvent<HTMLInputElement>) => {
    readyForFocusOpenRef.current = true;
    if (!disabled) {
      setOpen(true);
    }
  };

  const handleBlur = () => {
    close();
  };

  const handleKeyDown = (e: KeyboardEvent<HTMLInputElement>) => {
    if (disabled || e.nativeEvent.isComposing || e.keyCode === 229) {
      return;
    }

    if (e.key === 'ArrowDown') {
      if (options.length === 0) {
        return;
      }
      e.preventDefault();
      if (!isOpen) {
        setOpen(true);
        setActiveIndex(0);
      } else {
        setActiveIndex((prev) => (prev + 1) % options.length);
      }
      return;
    }

    if (e.key === 'ArrowUp') {
      if (options.length === 0) {
        return;
      }
      e.preventDefault();
      if (!isOpen) {
        setOpen(true);
        setActiveIndex(options.length - 1);
      } else {
        setActiveIndex((prev) => (prev <= 0 ? options.length - 1 : prev - 1));
      }
      return;
    }

    if (e.key === 'Escape') {
      if (isOpen) {
        e.preventDefault();
        e.stopPropagation();
        close();
      }
      return;
    }

    if (e.key === 'Tab') {
      if (open) {
        close();
      }
      return;
    }

    if (e.key === 'Enter' && isOpen && safeActiveIndex >= 0) {
      const chosen = options[safeActiveIndex];
      if (chosen) {
        e.preventDefault();
        selectOption(chosen.value);
      }
    }
  };

  const activeOptionId =
    isOpen && safeActiveIndex >= 0 ? `${listboxId}-opt-${safeActiveIndex}` : undefined;

  return (
    <div ref={wrapperRef} className="autocomplete-field">
      <input
        ref={inputRef}
        id={id}
        name={name}
        type="text"
        role="combobox"
        aria-autocomplete="list"
        aria-expanded={isOpen}
        aria-controls={isOpen ? listboxId : undefined}
        aria-activedescendant={activeOptionId}
        aria-invalid={ariaInvalid}
        aria-describedby={ariaDescribedBy}
        autoComplete="off"
        className={className}
        placeholder={placeholder}
        maxLength={maxLength}
        disabled={disabled}
        required={required}
        data-initial-focus={dataInitialFocus ? 'true' : undefined}
        value={value}
        onFocus={handleFocus}
        onPointerDown={handlePointerDown}
        onBlur={handleBlur}
        onKeyDown={handleKeyDown}
        onChange={(e) => {
          onChange(e.target.value);
          setOpen(true);
          setActiveIndex(-1);
        }}
      />
      {isOpen && (
        <ul
          id={listboxId}
          role="listbox"
          aria-label={listboxLabel}
          className={`autocomplete-listbox${flipUp ? ' is-flipped-up' : ''}`}
        >
          {options.map((opt, idx) => {
            const isSelected = idx === safeActiveIndex;
            return (
              <li
                key={opt.value.toLowerCase()}
                id={`${listboxId}-opt-${idx}`}
                ref={(el) => {
                  optionRefs.current[idx] = el;
                }}
                role="option"
                aria-selected={isSelected}
                title={opt.value}
                className={`autocomplete-option${isSelected ? ' is-active' : ''}`}
                onMouseDown={(e) => e.preventDefault()}
                onMouseEnter={() => setActiveIndex(idx)}
                onClick={() => selectOption(opt.value)}
              >
                <span className="autocomplete-option-label">{opt.value}</span>
                {opt.source === 'payee' && prioritizedBadge && (
                  <span className="autocomplete-option-badge">{prioritizedBadge}</span>
                )}
              </li>
            );
          })}
        </ul>
      )}
    </div>
  );
}
