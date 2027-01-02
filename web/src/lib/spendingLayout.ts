export const SPENDING_LAYOUT_STORAGE_KEY = 'splitledger:spending_layout_v1';

export type SpendingCardId =
  | 'budgets'
  | 'insights'
  | 'wrapped'
  | 'category_breakdown'
  | 'tag_breakdown'
  | 'trends'
  | 'slices'
  | 'calendar'
  | 'matching';

export const DEFAULT_SPENDING_CARD_ORDER: readonly SpendingCardId[] = [
  'budgets',
  'insights',
  'wrapped',
  'category_breakdown',
  'tag_breakdown',
  'trends',
  'slices',
  'calendar',
  'matching',
];

const VALID_CARD_IDS: ReadonlySet<string> = new Set<string>(DEFAULT_SPENDING_CARD_ORDER);

export interface SpendingLayoutPrefs {
  order: SpendingCardId[];
  collapsed: Partial<Record<SpendingCardId, boolean>>;
  controlsCollapsed?: boolean;
}

function isValidSpendingCardId(value: unknown): value is SpendingCardId {
  return typeof value === 'string' && VALID_CARD_IDS.has(value);
}

export function createDefaultSpendingLayoutPrefs(): SpendingLayoutPrefs {
  return {
    order: [...DEFAULT_SPENDING_CARD_ORDER],
    collapsed: {},
  };
}

export function normalizeSpendingCardOrder(rawOrder: unknown): SpendingCardId[] {
  const seen = new Set<SpendingCardId>();
  const normalized: SpendingCardId[] = [];

  if (Array.isArray(rawOrder)) {
    for (const entry of rawOrder) {
      if (isValidSpendingCardId(entry) && !seen.has(entry)) {
        seen.add(entry);
        normalized.push(entry);
      }
    }
  }

  for (const id of DEFAULT_SPENDING_CARD_ORDER) {
    if (!seen.has(id)) {
      normalized.push(id);
    }
  }

  return normalized;
}

function normalizeCollapsedMap(rawCollapsed: unknown): Partial<Record<SpendingCardId, boolean>> {
  const normalized: Partial<Record<SpendingCardId, boolean>> = {};
  if (!rawCollapsed || typeof rawCollapsed !== 'object' || Array.isArray(rawCollapsed)) {
    return normalized;
  }

  const record = rawCollapsed as Record<string, unknown>;
  for (const id of DEFAULT_SPENDING_CARD_ORDER) {
    if (record[id] === true) {
      normalized[id] = true;
    }
  }

  return normalized;
}

export function normalizeSpendingLayoutPrefs(raw: unknown): SpendingLayoutPrefs {
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) {
    return createDefaultSpendingLayoutPrefs();
  }
  const obj = raw as Record<string, unknown>;
  const normalized: SpendingLayoutPrefs = {
    order: normalizeSpendingCardOrder(obj.order),
    collapsed: normalizeCollapsedMap(obj.collapsed),
  };
  if (obj.controlsCollapsed === true) {
    normalized.controlsCollapsed = true;
  }
  return normalized;
}

export function loadSpendingLayoutPrefs(): SpendingLayoutPrefs {
  if (typeof globalThis === 'undefined' || !('localStorage' in globalThis)) {
    return createDefaultSpendingLayoutPrefs();
  }
  try {
    const raw = globalThis.localStorage.getItem(SPENDING_LAYOUT_STORAGE_KEY);
    if (!raw) {
      return createDefaultSpendingLayoutPrefs();
    }
    return normalizeSpendingLayoutPrefs(JSON.parse(raw));
  } catch {
    return createDefaultSpendingLayoutPrefs();
  }
}

export function saveSpendingLayoutPrefs(prefs: SpendingLayoutPrefs): void {
  if (typeof globalThis === 'undefined' || !('localStorage' in globalThis)) {
    return;
  }
  try {
    const normalized = normalizeSpendingLayoutPrefs(prefs);
    globalThis.localStorage.setItem(SPENDING_LAYOUT_STORAGE_KEY, JSON.stringify(normalized));
  } catch {
    // Ignore storage quota or privacy-mode failures.
  }
}

export function resetSpendingLayoutPrefs(): SpendingLayoutPrefs {
  if (typeof globalThis !== 'undefined' && 'localStorage' in globalThis) {
    try {
      globalThis.localStorage.removeItem(SPENDING_LAYOUT_STORAGE_KEY);
    } catch {
      // Ignore storage access failures.
    }
  }
  return createDefaultSpendingLayoutPrefs();
}

export function moveSpendingCardToIndex(
  order: readonly SpendingCardId[],
  cardId: SpendingCardId,
  targetIndex: number,
  visibleIds?: readonly SpendingCardId[],
): SpendingCardId[] {
  const normalized = normalizeSpendingCardOrder(order);
  if (!Number.isFinite(targetIndex)) {
    return normalized;
  }
  const currentIdx = normalized.indexOf(cardId);
  if (currentIdx < 0) {
    return normalized;
  }

  if (visibleIds && visibleIds.length > 0) {
    const visibleSet = new Set<SpendingCardId>(visibleIds);
    const orderedVisible = normalized.filter((id) => visibleSet.has(id));
    const currentVisibleIdx = orderedVisible.indexOf(cardId);
    if (currentVisibleIdx < 0 || orderedVisible.length <= 1) {
      return normalized;
    }

    const clampedVisibleIdx = Math.max(
      0,
      Math.min(orderedVisible.length - 1, Math.trunc(targetIndex)),
    );
    if (clampedVisibleIdx === currentVisibleIdx) {
      return normalized;
    }

    const targetNeighborId = orderedVisible[clampedVisibleIdx]!;
    const withoutCard = normalized.filter((id) => id !== cardId);
    const neighborIdx = withoutCard.indexOf(targetNeighborId);
    const insertIdx = clampedVisibleIdx < currentVisibleIdx ? neighborIdx : neighborIdx + 1;
    withoutCard.splice(insertIdx, 0, cardId);
    return withoutCard;
  }

  const clampedIdx = Math.max(0, Math.min(normalized.length - 1, Math.trunc(targetIndex)));
  if (clampedIdx === currentIdx) {
    return normalized;
  }

  const next = [...normalized];
  next.splice(currentIdx, 1);
  next.splice(clampedIdx, 0, cardId);
  return next;
}

export function moveSpendingCard(
  order: readonly SpendingCardId[],
  cardId: SpendingCardId,
  direction: 'up' | 'down',
  visibleIds?: readonly SpendingCardId[],
): SpendingCardId[] {
  const normalized = normalizeSpendingCardOrder(order);
  const delta = direction === 'up' ? -1 : 1;

  if (visibleIds && visibleIds.length > 0) {
    const visibleSet = new Set<SpendingCardId>(visibleIds);
    const orderedVisible = normalized.filter((id) => visibleSet.has(id));
    const currentVisibleIdx = orderedVisible.indexOf(cardId);
    if (currentVisibleIdx < 0) {
      return normalized;
    }
    const targetVisibleIdx = currentVisibleIdx + delta;
    if (targetVisibleIdx < 0 || targetVisibleIdx >= orderedVisible.length) {
      return normalized;
    }
    return moveSpendingCardToIndex(normalized, cardId, targetVisibleIdx, orderedVisible);
  }

  const currentIdx = normalized.indexOf(cardId);
  if (currentIdx < 0) {
    return normalized;
  }
  const targetIdx = currentIdx + delta;
  if (targetIdx < 0 || targetIdx >= normalized.length) {
    return normalized;
  }
  return moveSpendingCardToIndex(normalized, cardId, targetIdx);
}

export function toggleSpendingCardCollapsed(
  collapsed: Partial<Record<SpendingCardId, boolean>>,
  cardId: SpendingCardId,
): Partial<Record<SpendingCardId, boolean>> {
  const next = normalizeCollapsedMap(collapsed);
  if (next[cardId]) {
    delete next[cardId];
  } else {
    next[cardId] = true;
  }
  return next;
}

export function toggleSpendingControlsCollapsed(prefs: SpendingLayoutPrefs): SpendingLayoutPrefs {
  const normalized = normalizeSpendingLayoutPrefs(prefs);
  if (normalized.controlsCollapsed) {
    delete normalized.controlsCollapsed;
  } else {
    normalized.controlsCollapsed = true;
  }
  return normalized;
}

export function isCustomSpendingLayout(prefs: SpendingLayoutPrefs): boolean {
  const normalized = normalizeSpendingLayoutPrefs(prefs);
  for (let i = 0; i < DEFAULT_SPENDING_CARD_ORDER.length; i += 1) {
    if (normalized.order[i] !== DEFAULT_SPENDING_CARD_ORDER[i]) {
      return true;
    }
  }
  return Object.keys(normalized.collapsed).some((id) => id !== 'matching');
}
