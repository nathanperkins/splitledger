import assert from 'node:assert/strict';
import { afterEach, describe, it } from 'node:test';
import {
  DEFAULT_SPENDING_CARD_ORDER,
  SPENDING_LAYOUT_STORAGE_KEY,
  createDefaultSpendingLayoutPrefs,
  isCustomSpendingLayout,
  loadSpendingLayoutPrefs,
  moveSpendingCard,
  moveSpendingCardToIndex,
  resetSpendingLayoutPrefs,
  saveSpendingLayoutPrefs,
  toggleSpendingCardCollapsed,
  toggleSpendingControlsCollapsed,
} from './spendingLayout.ts';

function createMemoryStorage() {
  const data = new Map<string, string>();
  return {
    data,
    getItem(key: string): string | null {
      return data.has(key) ? (data.get(key) ?? null) : null;
    },
    setItem(key: string, value: string): void {
      data.set(key, String(value));
    },
    removeItem(key: string): void {
      data.delete(key);
    },
    clear(): void {
      data.clear();
    },
    key(index: number): string | null {
      return [...data.keys()][index] ?? null;
    },
    get length(): number {
      return data.size;
    },
  };
}

const originalLocalStorage = Object.getOwnPropertyDescriptor(globalThis, 'localStorage');

function restoreStorage() {
  if (originalLocalStorage) {
    Object.defineProperty(globalThis, 'localStorage', originalLocalStorage);
  } else {
    delete (globalThis as { localStorage?: Storage }).localStorage;
  }
}

function setStorage(storage: unknown) {
  Object.defineProperty(globalThis, 'localStorage', {
    configurable: true,
    value: storage,
  });
}

afterEach(() => {
  restoreStorage();
});

describe('spendingLayout constants and defaults', () => {
  it('exposes the versioned storage key and full default card order', () => {
    assert.equal(SPENDING_LAYOUT_STORAGE_KEY, 'splitledger:spending_layout_v1');
    assert.deepEqual(DEFAULT_SPENDING_CARD_ORDER, [
      'budgets',
      'insights',
      'wrapped',
      'category_breakdown',
      'tag_breakdown',
      'trends',
      'slices',
      'calendar',
      'matching',
    ]);
    assert.deepEqual(createDefaultSpendingLayoutPrefs(), {
      order: [...DEFAULT_SPENDING_CARD_ORDER],
      collapsed: {},
    });
  });
});

describe('loadSpendingLayoutPrefs', () => {
  it('returns defaults when localStorage is absent (SSR)', () => {
    delete (globalThis as { localStorage?: Storage }).localStorage;
    assert.deepEqual(loadSpendingLayoutPrefs(), createDefaultSpendingLayoutPrefs());
  });

  it('returns defaults when storage key is missing or contains corrupt JSON', () => {
    const storage = createMemoryStorage();
    setStorage(storage);
    assert.deepEqual(loadSpendingLayoutPrefs(), createDefaultSpendingLayoutPrefs());

    storage.setItem(SPENDING_LAYOUT_STORAGE_KEY, '{not-valid-json');
    assert.deepEqual(loadSpendingLayoutPrefs(), createDefaultSpendingLayoutPrefs());

    storage.setItem(SPENDING_LAYOUT_STORAGE_KEY, '["not","an","object"]');
    assert.deepEqual(loadSpendingLayoutPrefs(), createDefaultSpendingLayoutPrefs());

    storage.setItem(SPENDING_LAYOUT_STORAGE_KEY, 'null');
    assert.deepEqual(loadSpendingLayoutPrefs(), createDefaultSpendingLayoutPrefs());
  });

  it('handles throwing localStorage gracefully', () => {
    setStorage({
      getItem() {
        throw new Error('SecurityError');
      },
      setItem() {
        throw new Error('QuotaExceededError');
      },
      removeItem() {
        throw new Error('SecurityError');
      },
    });
    assert.deepEqual(loadSpendingLayoutPrefs(), createDefaultSpendingLayoutPrefs());
    assert.doesNotThrow(() => saveSpendingLayoutPrefs(createDefaultSpendingLayoutPrefs()));
    assert.deepEqual(resetSpendingLayoutPrefs(), createDefaultSpendingLayoutPrefs());
  });

  it('deduplicates IDs, strips unknown IDs, appends missing IDs in default order, and normalizes collapsed flags', () => {
    const storage = createMemoryStorage();
    setStorage(storage);
    storage.setItem(
      SPENDING_LAYOUT_STORAGE_KEY,
      JSON.stringify({
        order: ['trends', 'deprecated_card', 'category_breakdown', 'trends', 42, 'budgets'],
        collapsed: {
          trends: true,
          budgets: false,
          deprecated_card: true,
          calendar: 'yes',
          slices: true,
        },
      }),
    );

    const loaded = loadSpendingLayoutPrefs();
    assert.deepEqual(loaded.order, [
      'trends',
      'category_breakdown',
      'budgets',
      'insights',
      'wrapped',
      'tag_breakdown',
      'slices',
      'calendar',
      'matching',
    ]);
    assert.deepEqual(loaded.collapsed, {
      trends: true,
      slices: true,
    });
  });
});

describe('saveSpendingLayoutPrefs and resetSpendingLayoutPrefs', () => {
  it('persists normalized preferences and resets back to defaults', () => {
    const storage = createMemoryStorage();
    setStorage(storage);

    const prefs = {
      order: moveSpendingCard(DEFAULT_SPENDING_CARD_ORDER, 'tag_breakdown', 'up'),
      collapsed: toggleSpendingCardCollapsed(toggleSpendingCardCollapsed({}, 'calendar'), 'trends'),
    };
    saveSpendingLayoutPrefs(prefs);
    assert.deepEqual(loadSpendingLayoutPrefs(), prefs);

    const reset = resetSpendingLayoutPrefs();
    assert.deepEqual(reset, createDefaultSpendingLayoutPrefs());
    assert.equal(storage.getItem(SPENDING_LAYOUT_STORAGE_KEY), null);
  });
});

describe('moveSpendingCard and moveSpendingCardToIndex', () => {
  it('moves cards up and down across the full order and respects boundaries', () => {
    const movedUp = moveSpendingCard(DEFAULT_SPENDING_CARD_ORDER, 'tag_breakdown', 'up');
    assert.equal(movedUp.indexOf('tag_breakdown'), 3);
    assert.equal(movedUp.indexOf('category_breakdown'), 4);

    const movedDown = moveSpendingCard(DEFAULT_SPENDING_CARD_ORDER, 'budgets', 'down');
    assert.equal(movedDown.indexOf('budgets'), 1);
    assert.equal(movedDown.indexOf('insights'), 0);

    // Boundaries are no-ops
    assert.deepEqual(
      moveSpendingCard(DEFAULT_SPENDING_CARD_ORDER, 'budgets', 'up'),
      DEFAULT_SPENDING_CARD_ORDER,
    );
    assert.deepEqual(
      moveSpendingCard(DEFAULT_SPENDING_CARD_ORDER, 'matching', 'down'),
      DEFAULT_SPENDING_CARD_ORDER,
    );
  });

  it('skips hidden cards when visibleIds is provided while keeping hidden cards intact', () => {
    // Monthly view without budgets or wrapped
    const monthlyVisible = [
      'insights',
      'category_breakdown',
      'tag_breakdown',
      'trends',
      'slices',
      'calendar',
      'matching',
    ] as const;

    const upResult = moveSpendingCard(
      DEFAULT_SPENDING_CARD_ORDER,
      'category_breakdown',
      'up',
      monthlyVisible,
    );
    assert.deepEqual(upResult, [
      'budgets',
      'category_breakdown',
      'insights',
      'wrapped',
      'tag_breakdown',
      'trends',
      'slices',
      'calendar',
      'matching',
    ]);

    // Moving down across a hidden card (wrapped between insights and category_breakdown)
    const downResult = moveSpendingCard(
      DEFAULT_SPENDING_CARD_ORDER,
      'insights',
      'down',
      monthlyVisible,
    );
    assert.deepEqual(downResult, [
      'budgets',
      'wrapped',
      'category_breakdown',
      'insights',
      'tag_breakdown',
      'trends',
      'slices',
      'calendar',
      'matching',
    ]);

    // Top visible card cannot move up even if hidden cards sit above it in full order
    assert.deepEqual(
      moveSpendingCard(DEFAULT_SPENDING_CARD_ORDER, 'insights', 'up', monthlyVisible),
      DEFAULT_SPENDING_CARD_ORDER,
    );
  });

  it('moves cards to arbitrary target indices with clamping and optional visibleIds', () => {
    const moved = moveSpendingCardToIndex(DEFAULT_SPENDING_CARD_ORDER, 'calendar', 0);
    assert.equal(moved[0], 'calendar');
    assert.equal(moved.length, DEFAULT_SPENDING_CARD_ORDER.length);

    const clampedHigh = moveSpendingCardToIndex(DEFAULT_SPENDING_CARD_ORDER, 'budgets', 99);
    assert.equal(clampedHigh[clampedHigh.length - 1], 'budgets');

    const clampedLow = moveSpendingCardToIndex(DEFAULT_SPENDING_CARD_ORDER, 'matching', -5);
    assert.equal(clampedLow[0], 'matching');

    const visible = ['insights', 'category_breakdown', 'trends', 'calendar'] as const;
    const movedVisible = moveSpendingCardToIndex(
      DEFAULT_SPENDING_CARD_ORDER,
      'calendar',
      1,
      visible,
    );
    assert.deepEqual(movedVisible, [
      'budgets',
      'insights',
      'wrapped',
      'calendar',
      'category_breakdown',
      'tag_breakdown',
      'trends',
      'slices',
      'matching',
    ]);
  });

  it('ignores non-finite target indices without corrupting card order', () => {
    for (const badIndex of [Number.NaN, Number.POSITIVE_INFINITY, Number.NEGATIVE_INFINITY]) {
      assert.deepEqual(
        moveSpendingCardToIndex(DEFAULT_SPENDING_CARD_ORDER, 'calendar', badIndex),
        DEFAULT_SPENDING_CARD_ORDER,
      );
      assert.deepEqual(
        moveSpendingCardToIndex(DEFAULT_SPENDING_CARD_ORDER, 'calendar', badIndex, [
          'insights',
          'calendar',
        ]),
        DEFAULT_SPENDING_CARD_ORDER,
      );
    }
  });
});

describe('toggleSpendingCardCollapsed and isCustomSpendingLayout', () => {
  it('toggles collapse state immutably and removes false entries', () => {
    const initial = {};
    const collapsed = toggleSpendingCardCollapsed(initial, 'trends');
    assert.deepEqual(initial, {});
    assert.deepEqual(collapsed, { trends: true });

    const expanded = toggleSpendingCardCollapsed(collapsed, 'trends');
    assert.deepEqual(expanded, {});
    assert.equal(Object.hasOwn(expanded, 'trends'), false);
  });

  it('reports custom status accurately for default, reordered, collapsed, and restored prefs', () => {
    const def = createDefaultSpendingLayoutPrefs();
    assert.equal(isCustomSpendingLayout(def), false);

    assert.equal(
      isCustomSpendingLayout({
        order: moveSpendingCard(def.order, 'trends', 'up'),
        collapsed: {},
      }),
      true,
    );
    assert.equal(
      isCustomSpendingLayout({
        order: [...def.order],
        collapsed: { insights: true },
      }),
      true,
    );
    assert.equal(
      isCustomSpendingLayout({
        order: [...def.order],
        collapsed: { insights: false },
      }),
      false,
    );
    assert.equal(
      isCustomSpendingLayout({
        order: [...def.order],
        collapsed: { matching: true },
      }),
      false,
    );
  });

  it('normalizes, toggles, persists, and resets controlsCollapsed without marking layout custom', () => {
    const storage = createMemoryStorage();
    setStorage(storage);

    const def = createDefaultSpendingLayoutPrefs();
    assert.equal(Object.hasOwn(def, 'controlsCollapsed'), false);

    const collapsed = toggleSpendingControlsCollapsed(def);
    assert.equal(collapsed.controlsCollapsed, true);
    assert.equal(isCustomSpendingLayout(collapsed), false);

    saveSpendingLayoutPrefs(collapsed);
    assert.equal(loadSpendingLayoutPrefs().controlsCollapsed, true);

    const expanded = toggleSpendingControlsCollapsed(collapsed);
    assert.equal(Object.hasOwn(expanded, 'controlsCollapsed'), false);

    storage.setItem(
      SPENDING_LAYOUT_STORAGE_KEY,
      JSON.stringify({ order: [...def.order], collapsed: {}, controlsCollapsed: 'yes' }),
    );
    assert.equal(Object.hasOwn(loadSpendingLayoutPrefs(), 'controlsCollapsed'), false);

    saveSpendingLayoutPrefs(collapsed);
    assert.equal(Object.hasOwn(resetSpendingLayoutPrefs(), 'controlsCollapsed'), false);
  });
});
