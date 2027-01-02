import assert from 'node:assert/strict';
import { describe, it } from 'node:test';
import {
  buildGroupEventsURL,
  computeReconnectDelayMs,
  createRevalidationThrottle,
  didSSEStateAdvance,
  extractGroupIdFromRouteURL,
  parsePushRefreshMessage,
  parseSSEGroupEvent,
  PUSH_REFRESH_MESSAGE_TYPE,
  shouldDeferLiveRefresh,
  shouldFlushPendingRefresh,
  shouldMaintainEventStream,
  shouldTriggerFocusRevalidation,
} from './liveRefresh.ts';

describe('computeReconnectDelayMs', () => {
  it('applies exponential backoff capped at 30 seconds', () => {
    assert.equal(computeReconnectDelayMs(0), 1000);
    assert.equal(computeReconnectDelayMs(1), 2000);
    assert.equal(computeReconnectDelayMs(2), 4000);
    assert.equal(computeReconnectDelayMs(3), 8000);
    assert.equal(computeReconnectDelayMs(4), 16000);
    assert.equal(computeReconnectDelayMs(5), 30000);
    assert.equal(computeReconnectDelayMs(10), 30000);
  });

  it('applies bounded jitter when rand is supplied without exceeding maxMs', () => {
    assert.equal(
      computeReconnectDelayMs(1, 1000, 30_000, () => 0),
      1600,
    );
    assert.equal(
      computeReconnectDelayMs(1, 1000, 30_000, () => 0.5),
      2000,
    );
    assert.equal(
      computeReconnectDelayMs(1, 1000, 30_000, () => 1),
      2400,
    );
    assert.equal(
      computeReconnectDelayMs(10, 1000, 30_000, () => 1),
      30_000,
    );
  });

  it('guards against negative or non-finite attempts', () => {
    assert.equal(computeReconnectDelayMs(-3), 1000);
    assert.equal(computeReconnectDelayMs(Number.NaN), 1000);
    assert.equal(computeReconnectDelayMs(Number.POSITIVE_INFINITY), 1000);
  });
});

describe('shouldMaintainEventStream', () => {
  const base = {
    authenticated: true,
    authLost: false,
    groupId: 'grp-1',
    online: true,
    visible: true,
    maintenanceBlocked: false,
    offlineSnapshotActive: false,
  };

  it('returns true only when signed in, online, visible, and active', () => {
    assert.equal(shouldMaintainEventStream(base), true);
  });

  it('pauses when hidden, offline, signed out, auth lost, missing group, maintenance, or offline snapshot', () => {
    assert.equal(shouldMaintainEventStream({ ...base, visible: false }), false);
    assert.equal(shouldMaintainEventStream({ ...base, online: false }), false);
    assert.equal(shouldMaintainEventStream({ ...base, authenticated: false }), false);
    assert.equal(shouldMaintainEventStream({ ...base, authLost: true }), false);
    assert.equal(shouldMaintainEventStream({ ...base, groupId: null }), false);
    assert.equal(shouldMaintainEventStream({ ...base, groupId: '   ' }), false);
    assert.equal(shouldMaintainEventStream({ ...base, maintenanceBlocked: true }), false);
    assert.equal(shouldMaintainEventStream({ ...base, offlineSnapshotActive: true }), false);
  });
});

describe('buildGroupEventsURL', () => {
  it('encodes group id and appends optional numeric since revision and epoch', () => {
    assert.equal(buildGroupEventsURL('grp/1', null), '/api/groups/grp%2F1/events');
    assert.equal(buildGroupEventsURL('grp-1', 0), '/api/groups/grp-1/events?since=0');
    assert.equal(buildGroupEventsURL('grp-1', 42), '/api/groups/grp-1/events?since=42');
    assert.equal(
      buildGroupEventsURL('grp-1', 42, 'ep-abc123'),
      '/api/groups/grp-1/events?since=42&epoch=ep-abc123',
    );
    assert.equal(
      buildGroupEventsURL('grp-1', null, 'ep-abc123'),
      '/api/groups/grp-1/events?epoch=ep-abc123',
    );
    assert.equal(buildGroupEventsURL('grp-1', -1), '/api/groups/grp-1/events');
    assert.equal(buildGroupEventsURL('grp-1', 1.5), '/api/groups/grp-1/events');
  });
});

describe('didSSEStateAdvance', () => {
  it('detects missed revisions and epoch mismatch restarts even with identical revision', () => {
    assert.equal(
      didSSEStateAdvance(
        { groupId: 'grp-1', rev: 3, epoch: 'ep-1' },
        { group_id: 'grp-1', revision: 3, epoch: 'ep-1' },
      ),
      false,
    );
    assert.equal(
      didSSEStateAdvance(
        { groupId: 'grp-1', rev: 3, epoch: 'ep-1' },
        { group_id: 'grp-1', revision: 4, epoch: 'ep-1' },
      ),
      true,
    );
    assert.equal(
      didSSEStateAdvance(
        { groupId: 'grp-1', rev: 3, epoch: 'ep-1' },
        { group_id: 'grp-1', revision: 3, epoch: 'ep-2' },
      ),
      true,
    );
    assert.equal(
      didSSEStateAdvance(
        { groupId: 'grp-1', rev: null, epoch: null },
        { group_id: 'grp-1', revision: 3, epoch: 'ep-1' },
      ),
      false,
    );
    assert.equal(
      didSSEStateAdvance(
        { groupId: 'other', rev: 1, epoch: 'ep-1' },
        { group_id: 'grp-1', revision: 3, epoch: 'ep-2' },
      ),
      false,
    );
  });
});

describe('parseSSEGroupEvent', () => {
  it('parses valid lightweight group revision payloads with optional epoch', () => {
    assert.deepEqual(parseSSEGroupEvent('{"group_id":"grp-1","revision":7}'), {
      group_id: 'grp-1',
      revision: 7,
    });
    assert.deepEqual(parseSSEGroupEvent('{"group_id":"grp-1","revision":7,"epoch":"boot123"}'), {
      group_id: 'grp-1',
      revision: 7,
      epoch: 'boot123',
    });
  });

  it('rejects malformed, float, null, or invalid payloads', () => {
    assert.equal(parseSSEGroupEvent(''), null);
    assert.equal(parseSSEGroupEvent('{bad json'), null);
    assert.equal(parseSSEGroupEvent('[]'), null);
    assert.equal(parseSSEGroupEvent('{"group_id":"","revision":1}'), null);
    assert.equal(parseSSEGroupEvent('{"group_id":"grp-1","revision":-2}'), null);
    assert.equal(parseSSEGroupEvent('{"group_id":"grp-1","revision":1.5}'), null);
    assert.equal(parseSSEGroupEvent('{"group_id":"grp-1","revision":null}'), null);
    assert.equal(parseSSEGroupEvent('{"group_id":"grp-1","revision":"3"}'), null);
  });
});

describe('parsePushRefreshMessage', () => {
  it('accepts explicit groupId or extracts from safe relative URL', () => {
    assert.deepEqual(
      parsePushRefreshMessage({
        type: PUSH_REFRESH_MESSAGE_TYPE,
        url: '/groups/grp-2/expenses/exp-9',
        tag: 'expense-exp-9',
      }),
      {
        type: PUSH_REFRESH_MESSAGE_TYPE,
        url: '/groups/grp-2/expenses/exp-9',
        tag: 'expense-exp-9',
        groupId: 'grp-2',
      },
    );
    assert.deepEqual(
      parsePushRefreshMessage({
        type: PUSH_REFRESH_MESSAGE_TYPE,
        url: '/groups/other',
        groupId: 'grp-explicit',
      }),
      {
        type: PUSH_REFRESH_MESSAGE_TYPE,
        url: '/groups/other',
        groupId: 'grp-explicit',
      },
    );
  });

  it('rejects unrelated messages, unsafe URLs, and traversal segments', () => {
    assert.equal(parsePushRefreshMessage({ type: 'other' }), null);
    assert.equal(parsePushRefreshMessage(null), null);
    assert.equal(extractGroupIdFromRouteURL('https://evil.example/groups/x'), undefined);
    assert.equal(extractGroupIdFromRouteURL('//evil.example/groups/x'), undefined);
    assert.equal(extractGroupIdFromRouteURL('/groups/../ledger'), undefined);
    assert.equal(extractGroupIdFromRouteURL('/groups/%2e%2e/ledger'), undefined);
    assert.equal(extractGroupIdFromRouteURL('/groups/%2e/ledger'), undefined);
    assert.equal(extractGroupIdFromRouteURL('/groups/a%2fb/ledger'), undefined);
    assert.equal(extractGroupIdFromRouteURL('/groups/a%5cb/ledger'), undefined);
    assert.equal(extractGroupIdFromRouteURL('/groups/a%20b/ledger'), 'a b');
    assert.deepEqual(
      parsePushRefreshMessage({
        type: PUSH_REFRESH_MESSAGE_TYPE,
        groupId: '../escape',
      }),
      { type: PUSH_REFRESH_MESSAGE_TYPE },
    );
  });
});

describe('createRevalidationThrottle', () => {
  it('throttles duplicate focus/visibility events inside minimum interval', () => {
    const throttle = createRevalidationThrottle(2500);
    assert.equal(throttle.shouldRun(1000), true);
    assert.equal(throttle.shouldRun(2000), false);
    assert.equal(throttle.shouldRun(3499), false);
    assert.equal(throttle.shouldRun(3500), true);
    throttle.reset();
    assert.equal(throttle.shouldRun(3510), true);
  });
});

describe('live refresh deferral helpers', () => {
  it('defers updates while any dialog, inline editor, or bulk selection is active', () => {
    assert.equal(shouldDeferLiveRefresh(false, false), false);
    assert.equal(shouldDeferLiveRefresh(false, false, false), false);
    assert.equal(shouldDeferLiveRefresh(true, false), true);
    assert.equal(shouldDeferLiveRefresh(false, true), true);
    assert.equal(shouldDeferLiveRefresh(false, false, true), true);
    assert.equal(shouldDeferLiveRefresh(true, true, true), true);
  });

  it('flushes deferred updates once dialogs, inline editors, and bulk selection close', () => {
    assert.equal(shouldFlushPendingRefresh(false, false, false), false);
    assert.equal(shouldFlushPendingRefresh(true, true, false), false);
    assert.equal(shouldFlushPendingRefresh(true, false, true), false);
    assert.equal(shouldFlushPendingRefresh(true, false, false, true), false);
    assert.equal(shouldFlushPendingRefresh(true, false, false, false), true);
    assert.equal(shouldFlushPendingRefresh(true, false, false), true);
  });

  it('triggers speculative focus revalidation only when no dialog, inline edit, or bulk selection is open', () => {
    assert.equal(shouldTriggerFocusRevalidation(false, false), true);
    assert.equal(shouldTriggerFocusRevalidation(false, false, false), true);
    assert.equal(shouldTriggerFocusRevalidation(true, false), false);
    assert.equal(shouldTriggerFocusRevalidation(false, true), false);
    assert.equal(shouldTriggerFocusRevalidation(false, false, true), false);
    assert.equal(shouldTriggerFocusRevalidation(true, true, true), false);
  });
});
