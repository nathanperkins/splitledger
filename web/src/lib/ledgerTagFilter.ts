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
