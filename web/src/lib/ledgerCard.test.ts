import assert from 'node:assert/strict';
import { describe, it } from 'node:test';

import {
  isDeemphasizedSettledPersonalItem,
  isPersonalOpenExpense,
  isPersonalSettledItem,
} from './ledgerCard.ts';

describe('ledgerCard personal helpers', () => {
  it('deemphasizes open personal expenses only when user_net_minor is 0', () => {
    assert.equal(isPersonalOpenExpense({ split_mode: 'personal', user_net_minor: 0 }), true);
    assert.equal(isPersonalOpenExpense({ split_mode: 'personal', user_net_minor: 1200 }), false);
    assert.equal(isPersonalOpenExpense({ split_mode: 'equal', user_net_minor: 0 }), false);
    assert.equal(isPersonalOpenExpense({ split_mode: undefined, user_net_minor: 0 }), false);
  });

  it('matches the settled Personal badge invariant across splits', () => {
    assert.equal(
      isPersonalSettledItem({ split_mode: 'personal', splits: { alex: 3200 } }),
      true,
    );
    assert.equal(
      isPersonalSettledItem({ split_mode: 'personal', splits: { alex: 3200, sam: 0 } }),
      true,
    );
    assert.equal(
      isPersonalSettledItem({ split_mode: 'personal', splits: {} }),
      true,
    );
    assert.equal(
      isPersonalSettledItem({ split_mode: 'personal', splits: undefined }),
      true,
    );
    assert.equal(
      isPersonalSettledItem({ split_mode: 'personal', splits: { alex: 1600, sam: 1600 } }),
      false,
    );
    assert.equal(
      isPersonalSettledItem({ split_mode: 'equal', splits: { alex: 3200 } }),
      false,
    );
  });

  it('keeps adjusted, removed, or non-zero-net settled personal cards highlighted', () => {
    assert.equal(
      isDeemphasizedSettledPersonalItem({
        split_mode: 'personal',
        splits: { alex: 3200 },
        user_net_minor: 0,
        adjusted_delta_minor: 0,
        removed_above_line: false,
      }),
      true,
    );

    assert.equal(
      isDeemphasizedSettledPersonalItem({
        split_mode: 'personal',
        splits: { alex: 3200 },
        user_net_minor: 0,
        adjusted_delta_minor: 800,
        removed_above_line: false,
      }),
      false,
    );

    assert.equal(
      isDeemphasizedSettledPersonalItem({
        split_mode: 'personal',
        splits: { alex: 3200 },
        user_net_minor: 0,
        adjusted_delta_minor: 0,
        removed_above_line: true,
      }),
      false,
    );

    assert.equal(
      isDeemphasizedSettledPersonalItem({
        split_mode: 'personal',
        splits: { alex: 3200, sam: 0 },
        user_net_minor: -3200,
        adjusted_delta_minor: 0,
        removed_above_line: false,
      }),
      false,
    );

    assert.equal(
      isDeemphasizedSettledPersonalItem({
        split_mode: 'personal',
        splits: { alex: 1600, sam: 1600 },
        user_net_minor: 0,
        adjusted_delta_minor: 0,
        removed_above_line: false,
      }),
      false,
    );
  });
});
