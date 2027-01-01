export interface TextSuggestionsData {
  payees: string[];
  descriptions: string[];
  payeeDescriptions: Record<string, string[]>;
}

export interface RankedSuggestion {
  value: string;
  source: 'payee' | 'global';
}

export interface RankTextSuggestionsOptions {
  prioritized?: readonly string[];
  maxResults?: number;
}

const DEFAULT_MAX_RESULTS = 8;
const MAX_OFFLINE_ITEMS = 200;
const MAX_OFFLINE_PER_PAYEE = 10;

const APOSTROPHE_RE = /['’‘ʼ`]/g;
const COMBINING_MARKS_RE = /\p{M}+/gu;
const NON_ALNUM_RE = /[^\p{L}\p{N}]+/gu;
const WORD_SPLIT_RE = /[\s\-_/.,&()+:;!?'"’‘ʼ`]+/;

function cleanSuggestionText(s: string): string {
  return s.trim().replace(/\s+/g, ' ');
}

/**
 * Normalizes a payee or description string for diacritic- and punctuation-insensitive
 * autocomplete matching (e.g. "trader joes" matches "Trader Joe's", "cafe" matches "Café").
 */
export function normalizeSuggestionQuery(s: string): string {
  return s
    .normalize('NFD')
    .replace(COMBINING_MARKS_RE, '')
    .toLowerCase()
    .replace(APOSTROPHE_RE, '')
    .replace(NON_ALNUM_RE, ' ')
    .trim();
}

function getMatchTier(candidate: string, rawQuery: string, normQuery: string): number {
  const rawCand = cleanSuggestionText(candidate).toLowerCase();
  const normCand = normalizeSuggestionQuery(candidate);

  if (rawCand.startsWith(rawQuery) || (normQuery !== '' && normCand.startsWith(normQuery))) {
    return 0;
  }

  const rawWords = rawCand.split(WORD_SPLIT_RE);
  const normWords = normCand ? normCand.split(' ') : [];
  if (
    rawWords.some((w) => w.startsWith(rawQuery)) ||
    (normQuery !== '' && normWords.some((w) => w.startsWith(normQuery)))
  ) {
    return 1;
  }

  if (rawCand.includes(rawQuery) || (normQuery !== '' && normCand.includes(normQuery))) {
    return 2;
  }

  return -1;
}

/**
 * Ranks autocomplete candidates for a query string:
 * - Prefix match (raw or normalized) > word-boundary prefix > substring match
 * - Prioritized (payee-paired) entries rank before global entries within each tier
 * - Original recency/frequency ordering is preserved within each tier and source
 * - Deduplicates case-insensitively
 * - Returns [] when the only match equals the current query case-insensitively
 */
export function rankTextSuggestions(
  query: string,
  candidates: readonly string[],
  opts?: RankTextSuggestionsOptions,
): RankedSuggestion[] {
  const maxResults = opts?.maxResults ?? DEFAULT_MAX_RESULTS;
  if (maxResults <= 0) {
    return [];
  }

  const seen = new Set<string>();
  const merged: Array<{ value: string; source: 'payee' | 'global'; index: number }> = [];

  const pushUnique = (list: readonly string[] | undefined, source: 'payee' | 'global') => {
    if (!list) {
      return;
    }
    for (const raw of list) {
      const cleaned = cleanSuggestionText(raw);
      if (!cleaned) {
        continue;
      }
      const key = cleaned.toLowerCase();
      if (seen.has(key)) {
        continue;
      }
      seen.add(key);
      merged.push({ value: cleaned, source, index: merged.length });
    }
  };

  pushUnique(opts?.prioritized, 'payee');
  pushUnique(candidates, 'global');

  if (merged.length === 0) {
    return [];
  }

  const rawQuery = cleanSuggestionText(query).toLowerCase();
  if (rawQuery === '') {
    return merged.slice(0, maxResults).map(({ value, source }) => ({ value, source }));
  }

  const normQuery = normalizeSuggestionQuery(query);
  const scored: Array<{
    value: string;
    source: 'payee' | 'global';
    tier: number;
    sourceRank: number;
    index: number;
  }> = [];

  for (const item of merged) {
    const tier = getMatchTier(item.value, rawQuery, normQuery);
    if (tier < 0) {
      continue;
    }
    scored.push({
      value: item.value,
      source: item.source,
      tier,
      sourceRank: item.source === 'payee' ? 0 : 1,
      index: item.index,
    });
  }

  scored.sort((a, b) => {
    if (a.tier !== b.tier) {
      return a.tier - b.tier;
    }
    if (a.sourceRank !== b.sourceRank) {
      return a.sourceRank - b.sourceRank;
    }
    return a.index - b.index;
  });

  const only = scored[0];
  if (scored.length === 1 && only && only.value.toLowerCase() === rawQuery) {
    return [];
  }

  return scored.slice(0, maxResults).map(({ value, source }) => ({ value, source }));
}

interface StatEntry {
  canonical: string;
  count: number;
  latestDate: string;
}

function recordStat(map: Map<string, StatEntry>, raw: string | undefined, date: string): string {
  if (!raw) {
    return '';
  }
  const cleaned = cleanSuggestionText(raw);
  if (!cleaned) {
    return '';
  }
  const key = cleaned.toLowerCase();
  const existing = map.get(key);
  if (!existing) {
    map.set(key, { canonical: cleaned, count: 1, latestDate: date });
    return key;
  }
  existing.count += 1;
  if (
    date > existing.latestDate ||
    (date === existing.latestDate && cleaned < existing.canonical)
  ) {
    existing.latestDate = date;
    existing.canonical = cleaned;
  }
  return key;
}

function rankStats(map: Map<string, StatEntry>, limit: number): string[] {
  const entries = Array.from(map.values());
  entries.sort((a, b) => {
    if (b.count !== a.count) {
      return b.count - a.count;
    }
    if (a.latestDate !== b.latestDate) {
      return a.latestDate < b.latestDate ? 1 : -1;
    }
    return a.canonical.toLowerCase().localeCompare(b.canonical.toLowerCase());
  });
  return entries.slice(0, limit).map((e) => e.canonical);
}

export const EMPTY_SUGGESTIONS: readonly string[] = [];

/**
 * Derives payee, description, and payee-description suggestion lists from cached
 * ledger items for offline PWA fallback when /api/groups/{id}/suggestions is unavailable.
 */
export function deriveOfflineTextSuggestions(
  items: readonly { payee?: string; description?: string; expense_date?: string }[],
): TextSuggestionsData {
  const payeeStats = new Map<string, StatEntry>();
  const descStats = new Map<string, StatEntry>();
  const byPayee = new Map<string, Map<string, StatEntry>>();

  for (const item of items) {
    const date = item.expense_date ?? '';
    const payeeKey = recordStat(payeeStats, item.payee, date);
    const descKey = recordStat(descStats, item.description, date);
    if (payeeKey && descKey) {
      let inner = byPayee.get(payeeKey);
      if (!inner) {
        inner = new Map<string, StatEntry>();
        byPayee.set(payeeKey, inner);
      }
      recordStat(inner, item.description, date);
    }
  }

  const payees = rankStats(payeeStats, MAX_OFFLINE_ITEMS);
  const descriptions = rankStats(descStats, MAX_OFFLINE_ITEMS);
  const payeeDescriptions: Record<string, string[]> = Object.create(null) as Record<
    string,
    string[]
  >;

  for (const canonicalPayee of payees) {
    const inner = byPayee.get(canonicalPayee.toLowerCase());
    if (!inner || inner.size === 0) {
      continue;
    }
    payeeDescriptions[canonicalPayee] = rankStats(inner, MAX_OFFLINE_PER_PAYEE);
  }

  return { payees, descriptions, payeeDescriptions };
}

/**
 * Resolves text suggestions from active-group server data, falling back offline
 * to active cached ledger items (excluding settled items removed above the line).
 */
export function resolveTextSuggestions(
  groupId: string | undefined,
  groupSuggestions: (TextSuggestionsData & { groupId: string }) | null,
  ledger: {
    open_expenses: readonly { payee?: string; description?: string; expense_date?: string }[];
    settled_items: readonly {
      payee?: string;
      description?: string;
      expense_date?: string;
      removed_above_line?: boolean;
    }[];
  } | null,
): TextSuggestionsData {
  if (groupId && groupSuggestions?.groupId === groupId) {
    return {
      payees: groupSuggestions.payees,
      descriptions: groupSuggestions.descriptions,
      payeeDescriptions: groupSuggestions.payeeDescriptions,
    };
  }
  if (!ledger) {
    return {
      payees: [],
      descriptions: [],
      payeeDescriptions: Object.create(null) as Record<string, string[]>,
    };
  }
  return deriveOfflineTextSuggestions([
    ...ledger.open_expenses,
    ...ledger.settled_items.filter((item) => !item.removed_above_line),
  ]);
}

/**
 * Looks up paired descriptions for a payee case-insensitively.
 */
export function lookupPayeeDescriptions(
  data: TextSuggestionsData | undefined,
  payee: string,
): readonly string[] {
  if (!data) {
    return EMPTY_SUGGESTIONS;
  }
  const target = cleanSuggestionText(payee).toLowerCase();
  if (!target) {
    return EMPTY_SUGGESTIONS;
  }
  for (const [key, list] of Object.entries(data.payeeDescriptions)) {
    if (cleanSuggestionText(key).toLowerCase() === target) {
      return list;
    }
  }
  return EMPTY_SUGGESTIONS;
}
