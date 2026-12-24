import { useMemo, useRef, useState } from 'react';

export function normalizeTagToken(raw: string): string {
  return raw.trim().replace(/^#+/, '').toLowerCase();
}

export function parseTagsText(raw: string): string[] {
  const seen = new Set<string>();
  const out: string[] = [];
  for (const part of raw.split(',')) {
    const tag = normalizeTagToken(part);
    if (!tag || seen.has(tag)) {
      continue;
    }
    seen.add(tag);
    out.push(tag);
  }
  return out;
}

interface TagsAutocompleteInputProps {
  id: string;
  name?: string;
  label: string;
  value: string;
  onChange: (next: string) => void;
  availableTags: string[];
  placeholder?: string;
  disabled?: boolean;
  compact?: boolean;
  showSuggestionsOnlyWhenFocused?: boolean;
  maxSuggestions?: number;
}

export function TagsAutocompleteInput({
  id,
  name,
  label,
  value,
  onChange,
  availableTags,
  placeholder = 'groceries, weekly, vet',
  disabled = false,
  compact = false,
  showSuggestionsOnlyWhenFocused = false,
  maxSuggestions = 8,
}: TagsAutocompleteInputProps) {
  const inputRef = useRef<HTMLInputElement>(null);
  const [focused, setFocused] = useState(false);

  const { enteredBefore, currentToken } = useMemo(() => {
    const lastComma = value.lastIndexOf(',');
    if (lastComma === -1) {
      return {
        enteredBefore: [] as string[],
        currentToken: normalizeTagToken(value),
      };
    }
    return {
      enteredBefore: parseTagsText(value.slice(0, lastComma)),
      currentToken: normalizeTagToken(value.slice(lastComma + 1)),
    };
  }, [value]);

  const suggestions = useMemo(() => {
    if (availableTags.length === 0) {
      return [];
    }
    const excluded = new Set(enteredBefore);
    const matches: string[] = [];
    const seen = new Set<string>();
    for (const rawTag of availableTags) {
      const tag = normalizeTagToken(rawTag);
      if (!tag || seen.has(tag) || excluded.has(tag)) {
        continue;
      }
      if (currentToken && (!tag.includes(currentToken) || tag === currentToken)) {
        continue;
      }
      seen.add(tag);
      matches.push(tag);
      if (matches.length >= maxSuggestions) {
        break;
      }
    }
    return matches;
  }, [availableTags, enteredBefore, currentToken, maxSuggestions]);

  const handlePickTag = (tag: string) => {
    const next = [...enteredBefore, tag].join(', ');
    onChange(next);
    inputRef.current?.focus();
  };

  const showChips =
    !disabled && suggestions.length > 0 && (!showSuggestionsOnlyWhenFocused || focused);

  return (
    <div
      className="tags-autocomplete"
      onFocusCapture={() => setFocused(true)}
      onBlurCapture={(e) => {
        if (!e.currentTarget.contains(e.relatedTarget as Node | null)) {
          setFocused(false);
        }
      }}
    >
      <label htmlFor={id}>{label}</label>
      <input
        ref={inputRef}
        id={id}
        name={name}
        type="text"
        className={`input${compact ? ' input-compact' : ''}`}
        placeholder={placeholder}
        autoComplete="off"
        aria-invalid="false"
        disabled={disabled}
        value={value}
        onChange={(e) => onChange(e.target.value)}
      />
      {showChips && (
        <div className="tag-suggestions-row" aria-label="Suggested existing tags">
          {suggestions.map((tag) => (
            <button
              key={tag}
              type="button"
              className="suggestion-chip"
              aria-label={`Add tag ${tag}`}
              onMouseDown={(e) => e.preventDefault()}
              onClick={() => handlePickTag(tag)}
            >
              #{tag}
            </button>
          ))}
        </div>
      )}
    </div>
  );
}
