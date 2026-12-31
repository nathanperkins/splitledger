import assert from 'node:assert/strict';
import test from 'node:test';
import {
  clearAppBadge,
  clearGroupSessionUnread,
  computeDisplayUnreadByGroup,
  EMPTY_NOTIFICATION_BADGE_STATE,
  formatBadgeCount,
  isAppBadgeSupported,
  mergeClearedIntoSession,
  otherGroupsUnreadTotal,
  syncAppBadge,
  type AppBadgeNavigator,
} from './appBadge.ts';

test('isAppBadgeSupported checks both setAppBadge and clearAppBadge functions', () => {
  assert.equal(isAppBadgeSupported(null), false);
  assert.equal(isAppBadgeSupported({}), false);
  assert.equal(isAppBadgeSupported({ setAppBadge: async () => {} }), false);
  assert.equal(isAppBadgeSupported({ clearAppBadge: async () => {} }), false);
  assert.equal(
    isAppBadgeSupported({ setAppBadge: async () => {}, clearAppBadge: async () => {} }),
    true,
  );
});

test('syncAppBadge and clearAppBadge handle positive, zero, negative, and rejected calls', async () => {
  const calls: Array<string | number> = [];
  const nav: AppBadgeNavigator = {
    setAppBadge: async (n) => {
      calls.push(n ?? 'undefined');
    },
    clearAppBadge: async () => {
      calls.push('clear');
    },
  };

  assert.equal(await syncAppBadge(3, nav), true);
  assert.equal(await syncAppBadge(2.9, nav), true);
  assert.equal(await syncAppBadge(0, nav), true);
  assert.equal(await syncAppBadge(-4, nav), true);
  assert.equal(await syncAppBadge(Number.NaN, nav), true);
  assert.equal(await clearAppBadge(nav), true);
  assert.deepEqual(calls, [3, 2, 'clear', 'clear', 'clear', 'clear']);

  const failingNav: AppBadgeNavigator = {
    setAppBadge: async () => {
      throw new Error('denied');
    },
    clearAppBadge: () => {
      throw new Error('denied');
    },
  };
  assert.equal(await syncAppBadge(5, failingNav), false);
  assert.equal(await clearAppBadge(failingNav), false);
  assert.equal(await syncAppBadge(5, null), false);
  assert.equal(await clearAppBadge(null), false);
});

test('formatBadgeCount formats <=0 as empty, 1..99 verbatim, and >99 as 99+', () => {
  assert.equal(formatBadgeCount(0), '');
  assert.equal(formatBadgeCount(-2), '');
  assert.equal(formatBadgeCount(Number.NaN), '');
  assert.equal(formatBadgeCount(1), '1');
  assert.equal(formatBadgeCount(99), '99');
  assert.equal(formatBadgeCount(100), '99+');
  assert.equal(formatBadgeCount(245), '99+');
});

test('mergeClearedIntoSession prevents double-counting and skips active activity group', () => {
  const afterOpen = mergeClearedIntoSession({}, { g1: 2, g2: 1 }, null);
  assert.deepEqual(afterOpen, {
    inSessionByGroup: { g1: 2, g2: 1 },
    liveByGroup: {},
  });

  // Live update arrives for g1 while user is on Ledger.
  const withLive = {
    inSessionByGroup: afterOpen.inSessionByGroup,
    liveByGroup: { g1: 1, g3: 2 },
  };
  assert.deepEqual(computeDisplayUnreadByGroup(withLive), {
    byGroup: { g1: 3, g2: 1, g3: 2 },
    total: 6,
  });
  assert.equal(otherGroupsUnreadTotal(computeDisplayUnreadByGroup(withLive).byGroup, 'g1'), 3);

  // Refocusing merges cleared live counts into inSession without double-counting.
  const afterRefocus = mergeClearedIntoSession(withLive.inSessionByGroup, { g1: 1, g3: 2 }, null);
  assert.deepEqual(afterRefocus, {
    inSessionByGroup: { g1: 3, g2: 1, g3: 2 },
    liveByGroup: {},
  });
  assert.deepEqual(computeDisplayUnreadByGroup(afterRefocus), {
    byGroup: { g1: 3, g2: 1, g3: 2 },
    total: 6,
  });

  // While already on Activity tab for g1, clearing skips g1 and zeroes any prior g1 count.
  const onActivity = mergeClearedIntoSession(afterRefocus.inSessionByGroup, { g1: 4, g2: 1 }, 'g1');
  assert.deepEqual(onActivity, {
    inSessionByGroup: { g2: 2, g3: 2 },
    liveByGroup: {},
  });
});

test('clearGroupSessionUnread clears only the targeted group and returns same ref when absent', () => {
  const state = {
    inSessionByGroup: { g1: 2, g2: 3 },
    liveByGroup: { g1: 1, g3: 4 },
  };
  const cleared = clearGroupSessionUnread(state, 'g1');
  assert.deepEqual(cleared, {
    inSessionByGroup: { g2: 3 },
    liveByGroup: { g3: 4 },
  });
  assert.equal(clearGroupSessionUnread(cleared, 'g1'), cleared);
  assert.equal(
    clearGroupSessionUnread(EMPTY_NOTIFICATION_BADGE_STATE, ''),
    EMPTY_NOTIFICATION_BADGE_STATE,
  );
});
