export const DEFAULT_TAG_ICON = '🧾';

export const MAX_CATEGORY_ICON_RUNES = 32;

export const STARTER_CATEGORY_ICONS: Readonly<Record<string, string>> = {
  Groceries: '🛒',
  Dining: '🍽️',
  Household: '🛋️',
  Utilities: '⚡',
  Housing: '🏠',
  Transport: '🚗',
  Travel: '✈️',
  Shopping: '🛍️',
  Health: '🏥',
  Entertainment: '🎟️',
  Other: DEFAULT_TAG_ICON,
};

const STARTER_CATEGORY_ICONS_LOWER: Readonly<Record<string, string>> = Object.fromEntries(
  Object.entries(STARTER_CATEGORY_ICONS).map(([k, v]) => [k.toLowerCase(), v]),
);

/** Returns the built-in default emoji icon for a category name (falling back to 🧾). */
export function defaultCategoryIcon(category?: string | null): string {
  const key = (category ?? '').trim().toLowerCase();
  if (!key) {
    return DEFAULT_TAG_ICON;
  }
  return STARTER_CATEGORY_ICONS_LOWER[key] ?? DEFAULT_TAG_ICON;
}

/** Resolves a group's configured emoji icon for a category (case-insensitive), falling back to built-in default. */
export function resolveCategoryIcon(
  category?: string | null,
  categoryIcons?: Readonly<Record<string, string>> | null,
): string {
  const trimmedCat = (category ?? '').trim();
  if (categoryIcons && trimmedCat) {
    const exact = categoryIcons[trimmedCat]?.trim();
    if (exact) {
      return exact;
    }
    const target = trimmedCat.toLowerCase();
    for (const key of Object.keys(categoryIcons)) {
      if (key.trim().toLowerCase() === target) {
        const val = categoryIcons[key]?.trim();
        if (val) {
          return val;
        }
      }
    }
  }
  return defaultCategoryIcon(trimmedCat);
}

/** Resolves the display emoji for an item: explicit override if non-empty, otherwise its group category's emoji. */
export function resolveItemIcon(
  icon?: string | null,
  category?: string | null,
  categoryIcons?: Readonly<Record<string, string>> | null,
): string {
  const trimmed = (icon ?? '').trim();
  if (trimmed) {
    return trimmed;
  }
  return resolveCategoryIcon(category, categoryIcons);
}

/** Returns the starter emoji if category matches a built-in starter name (case-insensitive), else empty string. */
export function matchStarterCategoryIcon(category: string): string {
  const key = category.trim().toLowerCase();
  if (!key) {
    return '';
  }
  return STARTER_CATEGORY_ICONS_LOWER[key] ?? '';
}

const CONTROL_CHAR_RE = /[\u0000-\u001F\u007F-\u009F]/;
const FORMAT_CHAR_RE = /\p{Cf}/u;
const LINE_PARAGRAPH_SEP_RE = /[\u2028\u2029]/;
const ALLOWED_INVISIBLE_CHARS = new Set(['\u200D', '\uFE0E', '\uFE0F']);

/** Validates a required category emoji icon consistently with backend ValidateCategoryIcon. */
export function validateCategoryIcon(raw: string): string | null {
  if (CONTROL_CHAR_RE.test(raw)) {
    return 'Category icon must not contain control characters.';
  }
  if (LINE_PARAGRAPH_SEP_RE.test(raw)) {
    return 'Category icon must not contain line or paragraph separators.';
  }
  const trimmed = raw.trim();
  if (!trimmed) {
    return 'Choose an emoji icon for this category.';
  }
  const chars = Array.from(trimmed);
  if (chars.length > MAX_CATEGORY_ICON_RUNES) {
    return `Category icon must be at most ${MAX_CATEGORY_ICON_RUNES} characters.`;
  }
  let hasVisible = false;
  for (const ch of chars) {
    if (FORMAT_CHAR_RE.test(ch) && !ALLOWED_INVISIBLE_CHARS.has(ch)) {
      return 'Category icon must not contain unsupported format characters.';
    }
    if (!ALLOWED_INVISIBLE_CHARS.has(ch)) {
      hasVisible = true;
    }
  }
  if (!hasVisible) {
    return 'Category icon must contain a visible emoji character.';
  }
  return null;
}

/** Builds a normalized category_icons map covering every category in categories. */
export function buildCategoryIconsMap(
  categories: readonly string[],
  rawIcons?: Readonly<Record<string, string>> | null,
): Record<string, string> {
  const out: Record<string, string> = {};
  for (const cat of categories) {
    out[cat] = resolveCategoryIcon(cat, rawIcons);
  }
  return out;
}
