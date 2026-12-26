import assert from 'node:assert/strict';
import { describe, it } from 'node:test';

import {
  buildRoutePath,
  parseBoolQueryParam,
  parseLocation,
} from './router.ts';

describe('router spending involvement query params', () => {
  it('parses boolean query parameter variants strictly', () => {
    assert.equal(parseBoolQueryParam('true'), true);
    assert.equal(parseBoolQueryParam('TRUE'), true);
    assert.equal(parseBoolQueryParam(' 1 '), true);
    assert.equal(parseBoolQueryParam('false'), false);
    assert.equal(parseBoolQueryParam('0'), false);
    assert.equal(parseBoolQueryParam('yes'), false);
    assert.equal(parseBoolQueryParam(''), false);
    assert.equal(parseBoolQueryParam(null), false);
    assert.equal(parseBoolQueryParam(undefined), false);
  });

  it('defaults spending route to all group spending without involved_only', () => {
    const parsed = parseLocation({ pathname: '/groups/grp-1/spending', search: '' });
    assert.deepEqual(parsed, { kind: 'tab', groupId: 'grp-1', tab: 'spending' });
    assert.equal(buildRoutePath(parsed), '/groups/grp-1/spending');
  });

  it('parses and formats involved_only alongside optional month', () => {
    const withBoth = parseLocation({
      pathname: '/groups/grp-1/spending',
      search: '?month=2026-11&involved_only=true',
    });
    assert.deepEqual(withBoth, {
      kind: 'tab',
      groupId: 'grp-1',
      tab: 'spending',
      month: '2026-11',
      involvedOnly: true,
    });
    assert.equal(
      buildRoutePath(withBoth),
      '/groups/grp-1/spending?month=2026-11&involved_only=true',
    );

    const onlyInvolved = parseLocation({
      pathname: '/groups/grp-1/spending',
      search: '?involved_only=1',
    });
    assert.deepEqual(onlyInvolved, {
      kind: 'tab',
      groupId: 'grp-1',
      tab: 'spending',
      involvedOnly: true,
    });
    assert.equal(
      buildRoutePath(onlyInvolved),
      '/groups/grp-1/spending?involved_only=true',
    );
  });

  it('omits involved_only from canonical path when false or invalid', () => {
    const parsedFalse = parseLocation({
      pathname: '/groups/grp-1/spending',
      search: '?month=2026-12&involved_only=false',
    });
    assert.deepEqual(parsedFalse, {
      kind: 'tab',
      groupId: 'grp-1',
      tab: 'spending',
      month: '2026-12',
    });
    assert.equal(
      buildRoutePath(parsedFalse),
      '/groups/grp-1/spending?month=2026-12',
    );
    assert.equal(
      buildRoutePath({
        kind: 'tab',
        groupId: 'grp-1',
        tab: 'spending',
        involvedOnly: false,
      }),
      '/groups/grp-1/spending',
    );
  });
});
