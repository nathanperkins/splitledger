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

export interface CategorySliceSummary {
  category: string;
  amount_minor: number;
}

function allocateIntegerWeights(
  totalMinor: number,
  weights: Readonly<Record<string, number>>,
): Record<string, number> {
  const entries = Object.entries(weights);
  if (entries.length === 0) {
    return {};
  }
  let sumW = 0n;
  for (const [, w] of entries) {
    if (w > 0) {
      sumW += BigInt(Math.round(w));
    }
  }
  if (sumW <= 0n || totalMinor <= 0) {
    return Object.fromEntries(entries.map(([k]) => [k, 0]));
  }
  const totalBig = BigInt(totalMinor);
  const out: Record<string, number> = {};
  const remainders: Array<{ key: string; rem: bigint }> = [];
  let assigned = 0n;
  for (const [key, w] of entries) {
    const wBig = w > 0 ? BigInt(Math.round(w)) : 0n;
    const num = totalBig * wBig;
    const q = num / sumW;
    const r = num % sumW;
    out[key] = Number(q);
    assigned += q;
    remainders.push({ key, rem: r });
  }
  remainders.sort((a, b) => {
    if (b.rem !== a.rem) {
      return b.rem > a.rem ? 1 : -1;
    }
    return a.key < b.key ? -1 : a.key > b.key ? 1 : 0;
  });
  const leftover = Number(totalBig - assigned);
  for (let i = 0; i < leftover; i += 1) {
    out[remainders[i].key] = (out[remainders[i].key] ?? 0) + 1;
  }
  return out;
}

/**
 * Computes exact per-category slices (with single-pass netted proportional allocation
 * for tax, tip, and uncategorized proportional items matching the Go backend) for a
 * draft list of line items. Returns an empty array unless the resulting slices span
 * 2+ categories.
 */
export function computeDraftCategoryBreakdown(
  items: readonly {
    amountMinor: number;
    category?: string | null;
    allocationMode?: 'assigned' | 'proportional';
  }[],
  taxMinor: number,
  tipMinor: number,
  parentCategory?: string | null,
): CategorySliceSummary[] {
  if (items.length === 0) {
    return [];
  }
  const effParent = (parentCategory ?? '').trim() || 'Other';
  const canonByLower = new Map<string, string>();
  const subByCat: Record<string, number> = {};
  const countByCat: Record<string, number> = {};
  const explicitPropByCat: Record<string, number> = {};
  let subSum = 0;
  let uncatPropSum = 0;

  for (const it of items) {
    if (!Number.isFinite(it.amountMinor) || it.amountMinor < 0) {
      return [];
    }
    const mode = it.allocationMode ?? 'assigned';
    if (mode === 'proportional') {
      const rawPropCat = (it.category ?? '').trim();
      if (rawPropCat) {
        const low = rawPropCat.toLowerCase();
        let canon = canonByLower.get(low);
        if (!canon) {
          canon = rawPropCat;
          canonByLower.set(low, canon);
        }
        explicitPropByCat[canon] = (explicitPropByCat[canon] ?? 0) + it.amountMinor;
      } else {
        uncatPropSum += it.amountMinor;
      }
      continue;
    }
    const rawCat = (it.category ?? '').trim() || effParent;
    const low = rawCat.toLowerCase();
    let canon = canonByLower.get(low);
    if (!canon) {
      canon = rawCat;
      canonByLower.set(low, canon);
    }
    subByCat[canon] = (subByCat[canon] ?? 0) + it.amountMinor;
    countByCat[canon] = (countByCat[canon] ?? 0) + 1;
    subSum += it.amountMinor;
  }

  const assignedCats = Object.keys(subByCat);
  if (assignedCats.length === 0) {
    return [];
  }
  const propCats = Object.keys(explicitPropByCat);
  const allCats = Array.from(new Set([...assignedCats, ...propCats]));
  if (allCats.length <= 1) {
    return [];
  }

  const weights = subSum > 0 ? subByCat : countByCat;
  const propNet = Math.max(0, taxMinor) + Math.max(0, tipMinor) + uncatPropSum;
  const propAlloc = allocateIntegerWeights(propNet, weights);

  return allCats
    .map((cat) => ({
      category: cat,
      amount_minor:
        (subByCat[cat] ?? 0) + (propAlloc[cat] ?? 0) + (explicitPropByCat[cat] ?? 0),
    }))
    .filter((sl) => sl.amount_minor > 0)
    .sort((a, b) => {
      if (b.amount_minor !== a.amount_minor) {
        return b.amount_minor - a.amount_minor;
      }
      return a.category.toLowerCase().localeCompare(b.category.toLowerCase());
    });
}

