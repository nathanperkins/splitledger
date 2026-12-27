import assert from 'node:assert/strict';
import { describe, it } from 'node:test';

import type { GroupMemberDTO } from '../api/client.ts';
import {
  applyGroupDefaultToDraft,
  createInitialSplitDraft,
  isDraftMatchingGroupDefault,
  type GroupDefaultSplitSpec,
} from './splitDraft.ts';

const MEMBERS: GroupMemberDTO[] = [
  { id: 'u1', name: 'Alex', email: 'alex@example.com' },
  { id: 'u2', name: 'Jordan', email: 'jordan@example.com' },
  { id: 'u3', name: 'Sam', email: 'sam@example.com' },
];

describe('group default split helpers (#321)', () => {
  it('matches equal default with all members or a configured subset', () => {
    const allDefault: GroupDefaultSplitSpec = {
      mode: 'equal',
      config: {},
      label: 'Equal',
    };
    const draft = createInitialSplitDraft(MEMBERS, 'equal');
    assert.equal(isDraftMatchingGroupDefault(draft, MEMBERS, allDefault), true);

    const subsetDraft = { ...draft, participants: ['u1', 'u2'] };
    assert.equal(isDraftMatchingGroupDefault(subsetDraft, MEMBERS, allDefault), false);

    const subsetDefault: GroupDefaultSplitSpec = {
      mode: 'equal',
      config: { participants: ['u2', 'u1'] },
      label: 'Equal (2)',
    };
    assert.equal(isDraftMatchingGroupDefault(subsetDraft, MEMBERS, subsetDefault), true);
  });

  it('matches percent default within 0.01 tolerance and detects drift', () => {
    const twoMembers = MEMBERS.slice(0, 2);
    const pctDefault: GroupDefaultSplitSpec = {
      mode: 'percent',
      config: { percents: { u1: 60, u2: 40 } },
      label: '60/40',
    };
    const matching = createInitialSplitDraft(twoMembers, 'percent', {
      percents: { u1: 60, u2: 40 },
    });
    assert.equal(isDraftMatchingGroupDefault(matching, twoMembers, pctDefault), true);

    const drifted = {
      ...matching,
      percents: { u1: '50', u2: '50' },
    };
    assert.equal(isDraftMatchingGroupDefault(drifted, twoMembers, pctDefault), false);

    const rounded = {
      ...matching,
      percents: { u1: '60.005', u2: '39.995' },
    };
    assert.equal(isDraftMatchingGroupDefault(rounded, twoMembers, pctDefault), true);
  });

  it('matches shares default and resets from itemized/personal while preserving items', () => {
    const twoMembers = MEMBERS.slice(0, 2);
    const sharesDefault: GroupDefaultSplitSpec = {
      mode: 'shares',
      config: { shares: { u1: 2, u2: 1 } },
      label: '2:1 shares',
    };
    const sharesDraft = createInitialSplitDraft(twoMembers, 'shares', {
      shares: { u1: 2, u2: 1 },
    });
    assert.equal(isDraftMatchingGroupDefault(sharesDraft, twoMembers, sharesDefault), true);

    const itemizedDraft = createInitialSplitDraft(twoMembers, 'itemized', {
      items: [
        {
          id: 'item-1',
          name: 'Coffee',
          amount_minor: 500,
          quantity: 1,
          assigned_user_ids: ['u1'],
          allocation_mode: 'assigned',
        },
      ],
      taxMinor: 45,
      tipMinor: 100,
      currency: 'USD',
    });
    assert.equal(isDraftMatchingGroupDefault(itemizedDraft, twoMembers, sharesDefault), false);

    const reset = applyGroupDefaultToDraft(itemizedDraft, twoMembers, sharesDefault, {
      amountMinor: 645,
      currency: 'USD',
    });
    assert.equal(reset.mode, 'shares');
    assert.deepEqual(reset.shares, { u1: '2', u2: '1' });
    assert.equal(reset.items.length, 1);
    assert.equal(reset.items[0].id, 'item-1');
    assert.equal(reset.taxDollars, '0.45');
    assert.equal(reset.tipDollars, '1.00');
    assert.equal(isDraftMatchingGroupDefault(reset, twoMembers, sharesDefault), true);
  });

  it('resets personal split back to group percent default', () => {
    const twoMembers = MEMBERS.slice(0, 2);
    const pctDefault: GroupDefaultSplitSpec = {
      mode: 'percent',
      config: { percents: { u1: 70, u2: 30 } },
      label: '70/30',
    };
    const personal = createInitialSplitDraft(twoMembers, 'personal', {
      amountMinor: 1000,
      currency: 'USD',
    });
    assert.equal(isDraftMatchingGroupDefault(personal, twoMembers, pctDefault), false);

    const reset = applyGroupDefaultToDraft(personal, twoMembers, pctDefault, {
      amountMinor: 1000,
      currency: 'USD',
    });
    assert.equal(reset.mode, 'percent');
    assert.deepEqual(reset.percents, { u1: '70', u2: '30' });
    assert.equal(isDraftMatchingGroupDefault(reset, twoMembers, pctDefault), true);
  });
});
