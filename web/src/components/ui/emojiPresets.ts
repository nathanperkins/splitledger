export type EmojiPickerMode = 'reaction' | 'expense';

export const REACTION_PRESETS: readonly string[] = [
  '👍',
  '❤️',
  '🎉',
  '🔥',
  '😂',
  '🙌',
  '👀',
  '💯',
  '🛒',
  '🍣',
  '📦',
  '🙏',
];

export const EXPENSE_ICON_PRESETS: readonly string[] = [
  '🛒',
  '🍽️',
  '☕',
  '⚡',
  '🏡',
  '✈️',
  '🚗',
  '💊',
  '🎬',
  '🛍️',
  '📱',
  '🧾',
];

const MAX_RECENT_EMOJIS = 12;

function recentStorageKey(mode: EmojiPickerMode): string {
  return `splitledger:recent-emojis:${mode}`;
}

export function getPresetsForMode(mode: EmojiPickerMode): readonly string[] {
  return mode === 'reaction' ? REACTION_PRESETS : EXPENSE_ICON_PRESETS;
}

export function normalizeEmojiKey(emoji: string): string {
  return emoji.replace(/[\uFE0E\uFE0F]/gu, '');
}

export function getRecentEmojis(mode: EmojiPickerMode): string[] {
  if (typeof window === 'undefined') {
    return [];
  }
  try {
    const raw = window.localStorage.getItem(recentStorageKey(mode));
    if (!raw) {
      return [];
    }
    const parsed: unknown = JSON.parse(raw);
    if (!Array.isArray(parsed)) {
      return [];
    }
    const seen = new Set<string>();
    const out: string[] = [];
    for (const item of parsed) {
      if (typeof item !== 'string') {
        continue;
      }
      const trimmed = item.trim();
      if (!trimmed || trimmed.length > 32 || seen.has(trimmed)) {
        continue;
      }
      seen.add(trimmed);
      out.push(trimmed);
      if (out.length >= MAX_RECENT_EMOJIS) {
        break;
      }
    }
    return out;
  } catch {
    return [];
  }
}

export function recordRecentEmoji(mode: EmojiPickerMode, emoji: string): string[] {
  const trimmed = emoji.trim();
  const prev = getRecentEmojis(mode);
  if (!trimmed || trimmed.length > 32) {
    return prev;
  }
  const next = [trimmed, ...prev.filter((item) => item !== trimmed)].slice(0, MAX_RECENT_EMOJIS);
  if (typeof window !== 'undefined') {
    try {
      window.localStorage.setItem(recentStorageKey(mode), JSON.stringify(next));
    } catch {
      // Ignore storage quota or privacy-mode failures.
    }
  }
  return next;
}
