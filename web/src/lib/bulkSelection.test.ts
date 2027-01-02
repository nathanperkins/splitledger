import assert from 'node:assert/strict';
import { describe, it } from 'node:test';

import {
  createEmptyBulkSelectionState,
  MAX_BULK_SELECT,
  pruneBulkSelectionState,
  selectAllBulkSelectionItems,
  toggleBulkSelectionItem,
} from './bulkSelection.ts';

describe('bulkSelection state transitions', () => {
  it('starts empty with no warning', () => {
    const state = createEmptyBulkSelectionState();
    assert.equal(state.selectedIds.size, 0);
    assert.equal(state.capWarning, '');
  });

  it('toggles items on and off without mutating previous state', () => {
    const s0 = createEmptyBulkSelectionState();
    const s1 = toggleBulkSelectionItem(s0, 'exp-1');
    assert.equal(s0.selectedIds.size, 0);
    assert.deepEqual([...s1.selectedIds], ['exp-1']);
    assert.equal(s1.capWarning, '');

    const s2 = toggleBulkSelectionItem(s1, 'exp-2');
    assert.deepEqual([...s1.selectedIds], ['exp-1']);
    assert.deepEqual([...s2.selectedIds], ['exp-1', 'exp-2']);

    const s3 = toggleBulkSelectionItem(s2, 'exp-1');
    assert.deepEqual([...s2.selectedIds], ['exp-1', 'exp-2']);
    assert.deepEqual([...s3.selectedIds], ['exp-2']);
    assert.equal(s3.capWarning, '');
  });

  it('applies rapid sequential toggles accurately', () => {
    const ids = ['a', 'b', 'c', 'd', 'e'];
    let state = createEmptyBulkSelectionState();
    for (const id of ids) {
      state = toggleBulkSelectionItem(state, id);
    }
    state = toggleBulkSelectionItem(state, 'c');
    state = toggleBulkSelectionItem(state, 'f');
    assert.deepEqual([...state.selectedIds], ['a', 'b', 'd', 'e', 'f']);
    assert.equal(state.capWarning, '');
  });

  it('enforces max cap and preserves reference identity when warning is already shown', () => {
    let state = createEmptyBulkSelectionState();
    state = toggleBulkSelectionItem(state, 'exp-1', 2);
    state = toggleBulkSelectionItem(state, 'exp-2', 2);

    const capped = toggleBulkSelectionItem(state, 'exp-3', 2);
    assert.deepEqual([...capped.selectedIds], ['exp-1', 'exp-2']);
    assert.equal(capped.capWarning, 'You can select at most 2 expenses per bulk edit.');
    assert.equal(capped.selectedIds, state.selectedIds);

    const cappedAgain = toggleBulkSelectionItem(capped, 'exp-4', 2);
    assert.equal(cappedAgain, capped);

    const deselected = toggleBulkSelectionItem(capped, 'exp-1', 2);
    assert.deepEqual([...deselected.selectedIds], ['exp-2']);
    assert.equal(deselected.capWarning, '');
  });

  it('selects all visible items up to max cap', () => {
    assert.equal(MAX_BULK_SELECT, 200);
    const under = selectAllBulkSelectionItems(['a', 'b', 'c'], 5);
    assert.deepEqual([...under.selectedIds], ['a', 'b', 'c']);
    assert.equal(under.capWarning, '');

    const exact = selectAllBulkSelectionItems(['a', 'b', 'c'], 3);
    assert.deepEqual([...exact.selectedIds], ['a', 'b', 'c']);
    assert.equal(exact.capWarning, '');

    const over = selectAllBulkSelectionItems(['a', 'b', 'c', 'd'], 2);
    assert.deepEqual([...over.selectedIds], ['a', 'b']);
    assert.equal(
      over.capWarning,
      'Selected the first 2 of 4 visible expenses (limit per bulk edit).',
    );
  });

  it('prunes hidden items and preserves reference identity on no-op prune', () => {
    const initial = {
      selectedIds: new Set(['a', 'b', 'c']),
      capWarning: 'You can select at most 3 expenses per bulk edit.',
    };

    const noop = pruneBulkSelectionState(initial, new Set(['a', 'b', 'c', 'd']), 4, 3);
    assert.equal(noop, initial);

    const clearedWarning = pruneBulkSelectionState(initial, new Set(['a', 'b', 'c']), 3, 3);
    assert.notEqual(clearedWarning, initial);
    assert.equal(clearedWarning.selectedIds, initial.selectedIds);
    assert.equal(clearedWarning.capWarning, '');

    const pruned = pruneBulkSelectionState(initial, new Set(['a', 'c']), 2, 3);
    assert.deepEqual([...pruned.selectedIds], ['a', 'c']);
    assert.equal(pruned.capWarning, '');
  });
});
