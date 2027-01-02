export const TAG_SEARCH_THRESHOLD = 10;

export function getEffectiveLedgerTags(
  availableTags: readonly string[],
  activeTags: string | readonly string[],
): string[] {
  const seen = new Set<string>();
  for (const raw of availableTags) {
    const trimmed = raw.trim();
    if (trimmed && trimmed !== 'all') {
      seen.add(trimmed);
    }
  }
  const activeList = typeof activeTags === 'string' ? [activeTags] : activeTags;
  for (const raw of activeList) {
    const trimmed = raw.trim();
    if (trimmed && trimmed !== 'all') {
      seen.add(trimmed);
    }
  }
  return Array.from(seen).sort();
}

export function filterLedgerTags(tags: readonly string[], rawQuery: string): string[] {
  const normalized = rawQuery
    .trim()
    .replace(/^[#\s]+/, '')
    .toLowerCase();
  if (!normalized) {
    return Array.from(tags);
  }
  return tags.filter((tag) => tag.toLowerCase().includes(normalized));
}

export function shouldShowLedgerTagSearch(tagCount: number): boolean {
  return tagCount >= TAG_SEARCH_THRESHOLD;
}

export interface LedgerRevealFilterInput {
  activeTags: readonly string[];
  activeUntagged: boolean;
  activeCategories: readonly string[];
  searchQuery: string;
  dateFrom?: string;
  dateTo?: string;
}

export function hasLedgerAutoRevealFilter(filters: LedgerRevealFilterInput): boolean {
  return (
    filters.activeTags.length > 0 ||
    filters.activeUntagged ||
    filters.activeCategories.length > 0 ||
    filters.searchQuery.trim() !== '' ||
    Boolean(filters.dateFrom || filters.dateTo)
  );
}

export function computeEffectiveShowSettled(params: {
  manualShowSettled: boolean;
  hasRevealFilter: boolean;
  dismissedWhileFiltered: boolean;
  offline: boolean;
}): boolean {
  return (
    params.manualShowSettled ||
    (!params.offline && params.hasRevealFilter && !params.dismissedWhileFiltered)
  );
}

export function nextShowSettledToggleState(params: {
  manualShowSettled: boolean;
  effectiveShowSettled: boolean;
  hasRevealFilter: boolean;
}): { manualShowSettled: boolean; dismissedWhileFiltered: boolean } {
  if (params.effectiveShowSettled) {
    return {
      manualShowSettled: false,
      dismissedWhileFiltered: params.hasRevealFilter,
    };
  }
  return {
    manualShowSettled: params.hasRevealFilter ? params.manualShowSettled : true,
    dismissedWhileFiltered: false,
  };
}

export interface LedgerTagCatalogSource {
  available_tags?: readonly string[];
  has_untagged?: boolean;
  due_recurring: readonly { tags: readonly string[] }[];
  open_expenses: readonly { tags: readonly string[] }[];
  settled_items: readonly { tags: readonly string[] }[];
}

export function resolveLedgerTagCatalog(source: LedgerTagCatalogSource | null): {
  tags: string[];
  hasUntagged: boolean;
} {
  if (!source) {
    return { tags: [], hasUntagged: false };
  }
  if (Array.isArray(source.available_tags)) {
    return {
      tags: [...source.available_tags],
      hasUntagged: Boolean(source.has_untagged),
    };
  }
  const tags = new Set<string>();
  let hasUntagged = false;
  const lists = [source.due_recurring, source.open_expenses, source.settled_items];
  for (const list of lists) {
    for (const item of list) {
      if (item.tags.length === 0) {
        hasUntagged = true;
      } else {
        for (const tag of item.tags) {
          tags.add(tag);
        }
      }
    }
  }
  return {
    tags: Array.from(tags).sort(),
    hasUntagged,
  };
}
