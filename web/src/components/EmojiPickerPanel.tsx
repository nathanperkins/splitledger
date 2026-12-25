import {
  useEffect,
  useMemo,
  useRef,
  useState,
  type KeyboardEvent,
} from 'react';
import {
  EmojiPicker as FrimoussePicker,
  type EmojiData,
  type EmojiPickerListCategoryHeaderProps,
  type EmojiPickerListEmojiProps,
  type EmojiPickerListRowProps,
  type SkinTone,
} from 'frimousse';

type EmojiDataEntry = EmojiData['emojis'][number];
import compactEmojis from 'emojibase-data/en/compact.json';
import messagesData from 'emojibase-data/en/messages.json';
import type { EmojiPickerMode } from './emojiPresets';

interface CompactEmojiEntry {
  unicode: string;
  hexcode: string;
  label: string;
  group?: number;
  tags?: string[];
  skins?: Array<{
    unicode: string;
    hexcode: string;
    label: string;
    group?: number;
  }>;
}

const SKIN_TONE_BY_HEX: Record<string, Exclude<SkinTone, 'none'>> = {
  '1F3FB': 'light',
  '1F3FC': 'medium-light',
  '1F3FD': 'medium',
  '1F3FE': 'medium-dark',
  '1F3FF': 'dark',
};

const SKIN_TONE_HEX_RE = /1F3F[B-F]/g;

function capitalize(value: string): string {
  return value ? value.charAt(0).toUpperCase() + value.slice(1) : value;
}

function normalizeEmojiKey(emoji: string): string {
  return emoji.replace(/[\uFE0E\uFE0F]/gu, '');
}

function extractSkins(
  skins: CompactEmojiEntry['skins'],
): Record<Exclude<SkinTone, 'none'>, string> | undefined {
  if (!skins || skins.length === 0) {
    return undefined;
  }
  const map: Partial<Record<Exclude<SkinTone, 'none'>, string>> = {};
  for (const skin of skins) {
    const matches = skin.hexcode.toUpperCase().match(SKIN_TONE_HEX_RE);
    if (!matches || matches.length !== 1) {
      continue;
    }
    const tone = SKIN_TONE_BY_HEX[matches[0]];
    if (tone) {
      map[tone] = skin.unicode;
    }
  }
  if (
    map.light &&
    map['medium-light'] &&
    map.medium &&
    map['medium-dark'] &&
    map.dark
  ) {
    return map as Record<Exclude<SkinTone, 'none'>, string>;
  }
  return undefined;
}

function buildLocalEmojiBundle() {
  const categories = messagesData.groups
    .filter((g) => g.key !== 'component')
    .sort((a, b) => a.order - b.order)
    .map((g) => ({
      index: g.order,
      label: capitalize(g.message),
    }));

  const skinTones = messagesData.skinTones.reduce(
    (acc, st) => {
      acc[st.key as Exclude<SkinTone, 'none'>] = capitalize(st.message);
      return acc;
    },
    {} as Record<Exclude<SkinTone, 'none'>, string>,
  );

  const validCategories = new Set(categories.map((c) => c.index));
  const emojis: EmojiDataEntry[] = [];
  const metaByKey = new Map<string, { label: string; tags: string[] }>();

  for (const entry of compactEmojis as CompactEmojiEntry[]) {
    if (typeof entry.group !== 'number' || !validCategories.has(entry.group)) {
      continue;
    }
    const label = capitalize(entry.label);
    const tags = entry.tags ?? [];
    emojis.push({
      emoji: entry.unicode,
      category: entry.group,
      version: 0,
      label,
      tags,
      skins: extractSkins(entry.skins),
    });
    const norm = normalizeEmojiKey(entry.unicode);
    if (!metaByKey.has(norm)) {
      metaByKey.set(norm, { label, tags });
    }
  }

  const data: EmojiData = {
    locale: 'en',
    emojis,
    categories,
    skinTones,
  };

  return { data, metaByKey };
}

const LOCAL_EMOJI_BUNDLE = buildLocalEmojiBundle();
const resolveLocalEmojiData = () => LOCAL_EMOJI_BUNDLE.data;

function matchesQuery(
  emoji: string,
  normalizedQuery: string,
  metaByKey: Map<string, { label: string; tags: string[] }>,
): boolean {
  if (!normalizedQuery) {
    return true;
  }
  if (emoji.includes(normalizedQuery)) {
    return true;
  }
  const meta = metaByKey.get(normalizeEmojiKey(emoji));
  if (!meta) {
    return false;
  }
  if (meta.label.toLowerCase().includes(normalizedQuery)) {
    return true;
  }
  return meta.tags.some((tag) => tag.toLowerCase().includes(normalizedQuery));
}

function CategoryHeader({
  category,
  className,
  ...props
}: EmojiPickerListCategoryHeaderProps) {
  return (
    <div
      {...props}
      className={
        className
          ? `emoji-picker-category-header ${className}`
          : 'emoji-picker-category-header'
      }
    >
      {category.label}
    </div>
  );
}

function EmojiRow({ className, ...props }: EmojiPickerListRowProps) {
  return (
    <div
      {...props}
      className={className ? `emoji-picker-row ${className}` : 'emoji-picker-row'}
    />
  );
}

export interface EmojiPickerPanelProps {
  mode: EmojiPickerMode;
  selectedEmoji?: string;
  reactedEmojis?: readonly string[];
  recentEmojis: readonly string[];
  presets: readonly string[];
  onSelect: (emoji: string) => void;
  onClose: () => void;
  onClear?: () => void;
}

export default function EmojiPickerPanel({
  mode,
  selectedEmoji,
  reactedEmojis,
  recentEmojis,
  presets,
  onSelect,
  onClose,
  onClear,
}: EmojiPickerPanelProps) {
  const [search, setSearch] = useState('');
  const searchInputRef = useRef<HTMLInputElement>(null);

  useEffect(() => {
    const input = searchInputRef.current;
    if (input) {
      input.focus({ preventScroll: true });
    }
  }, []);

  // Runs in window bubble phase — strictly after frimousse's document keydown listener —
  // so Enter still selects the active emoji while preventing accidental <form> submit
  // when no emoji is active.
  useEffect(() => {
    const handleWindowKeyDown = (e: globalThis.KeyboardEvent) => {
      if (
        e.key === 'Enter' &&
        e.target === searchInputRef.current &&
        !e.defaultPrevented
      ) {
        e.preventDefault();
      }
    };
    window.addEventListener('keydown', handleWindowKeyDown);
    return () => window.removeEventListener('keydown', handleWindowKeyDown);
  }, []);

  const reactedSet = useMemo(
    () => new Set((reactedEmojis ?? []).map(normalizeEmojiKey)),
    [reactedEmojis],
  );
  const selectedKey = selectedEmoji ? normalizeEmojiKey(selectedEmoji) : '';
  const normalizedQuery = search.trim().toLowerCase();

  const quickMatches = useMemo(() => {
    if (!normalizedQuery) {
      return [];
    }
    const seen = new Set<string>();
    const out: string[] = [];
    for (const em of [...recentEmojis, ...presets]) {
      const key = normalizeEmojiKey(em);
      if (seen.has(key)) {
        continue;
      }
      if (matchesQuery(em, normalizedQuery, LOCAL_EMOJI_BUNDLE.metaByKey)) {
        seen.add(key);
        out.push(em);
      }
    }
    return out;
  }, [normalizedQuery, recentEmojis, presets]);

  const isSelected = (emoji: string) => {
    const key = normalizeEmojiKey(emoji);
    return (selectedKey !== '' && key === selectedKey) || reactedSet.has(key);
  };

  const getEmojiLabel = (emoji: string) =>
    LOCAL_EMOJI_BUNDLE.metaByKey.get(normalizeEmojiKey(emoji))?.label ?? emoji;

  const EmojiCell = useMemo(
    () =>
      function EmojiCellButton({
        emoji,
        className,
        ...props
      }: EmojiPickerListEmojiProps) {
        const pressed = isSelected(emoji.emoji);
        return (
          <button
            {...props}
            type="button"
            aria-label={pressed ? `${emoji.label} (selected)` : emoji.label}
            data-pressed={pressed ? 'true' : undefined}
            title={emoji.label}
            className={
              className
                ? `emoji-picker-cell ${className}`
                : 'emoji-picker-cell'
            }
          >
            <span aria-hidden="true">{emoji.emoji}</span>
          </button>
        );
      },
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [selectedKey, reactedSet],
  );

  const handlePanelKeyDown = (e: KeyboardEvent<HTMLDivElement>) => {
    if (e.key === 'Escape') {
      e.preventDefault();
      e.stopPropagation();
      onClose();
    }
  };

  const renderQuickButton = (em: string) => {
    const label = getEmojiLabel(em);
    const pressed = isSelected(em);
    return (
      <button
        key={em}
        type="button"
        className="emoji-picker-quick-btn"
        aria-label={label}
        aria-pressed={pressed}
        title={label}
        onClick={() => onSelect(em)}
      >
        <span aria-hidden="true">{em}</span>
      </button>
    );
  };

  return (
    <div
      className="emoji-picker-panel-inner"
      onKeyDown={handlePanelKeyDown}
    >
      <FrimoussePicker.Root
        className="emoji-picker-root"
        resolveEmojiData={resolveLocalEmojiData}
        onEmojiSelect={({ emoji }) => onSelect(emoji)}
        columns={8}
        sticky
      >
        <div className="emoji-picker-header">
          <div className="emoji-picker-search-wrap">
            <FrimoussePicker.Search
              ref={searchInputRef}
              className="input input-compact emoji-picker-search"
              placeholder="Search emojis (e.g. ramen, coffee)…"
              aria-label="Search emojis"
              value={search}
              onChange={(e) => setSearch(e.target.value)}
            />
            {search !== '' && (
              <button
                type="button"
                className="emoji-picker-search-clear"
                aria-label="Clear emoji search"
                onClick={() => {
                  setSearch('');
                  searchInputRef.current?.focus({ preventScroll: true });
                }}
              >
                ×
              </button>
            )}
          </div>
          {onClear && selectedEmoji && selectedEmoji.trim() !== '' && (
            <button
              type="button"
              className="btn btn-ghost btn-sm"
              onClick={() => {
                onClear();
                onClose();
              }}
            >
              Clear
            </button>
          )}
          <button
            type="button"
            className="emoji-picker-close-btn"
            aria-label="Close emoji picker"
            onClick={onClose}
          >
            ×
          </button>
        </div>

        {!normalizedQuery ? (
          <div className="emoji-picker-presets">
            {recentEmojis.length > 0 && (
              <div className="emoji-picker-preset-group">
                <span className="emoji-picker-section-label">Recent</span>
                <div
                  className="emoji-picker-quick-row"
                  role="group"
                  aria-label="Recently used emojis"
                >
                  {recentEmojis.slice(0, 8).map(renderQuickButton)}
                </div>
              </div>
            )}
            <div className="emoji-picker-preset-group">
              <span className="emoji-picker-section-label">
                {mode === 'reaction' ? 'Quick reactions' : 'Common icons'}
              </span>
              <div
                className="emoji-picker-quick-row"
                role="group"
                aria-label={
                  mode === 'reaction' ? 'Quick reaction presets' : 'Common expense icon presets'
                }
              >
                {presets.map(renderQuickButton)}
              </div>
            </div>
          </div>
        ) : quickMatches.length > 0 ? (
          <div className="emoji-picker-presets">
            <div className="emoji-picker-preset-group">
              <span className="emoji-picker-section-label">Quick matches</span>
              <div
                className="emoji-picker-quick-row"
                role="group"
                aria-label="Matching quick emojis"
              >
                {quickMatches.map(renderQuickButton)}
              </div>
            </div>
          </div>
        ) : null}

        <FrimoussePicker.Viewport className="emoji-picker-viewport">
          <FrimoussePicker.Loading className="emoji-picker-status">
            Loading emojis…
          </FrimoussePicker.Loading>
          <FrimoussePicker.Empty className="emoji-picker-status">
            {({ search: q }) => `No emojis matching “${q}”.`}
          </FrimoussePicker.Empty>
          <FrimoussePicker.List
            className="emoji-picker-list"
            components={{
              CategoryHeader,
              Row: EmojiRow,
              Emoji: EmojiCell,
            }}
          />
        </FrimoussePicker.Viewport>

        <div className="emoji-picker-footer">
          <FrimoussePicker.ActiveEmoji>
            {({ emoji }) =>
              emoji ? (
                <span className="emoji-picker-preview">
                  <span aria-hidden="true">{emoji.emoji}</span>
                  <span className="emoji-picker-preview-label">{emoji.label}</span>
                </span>
              ) : (
                <span className="emoji-picker-hint">
                  Arrow keys to browse · Enter to select · Esc to close
                </span>
              )
            }
          </FrimoussePicker.ActiveEmoji>
        </div>
      </FrimoussePicker.Root>
    </div>
  );
}
