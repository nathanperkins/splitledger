import assert from 'node:assert/strict';
import { describe, it } from 'node:test';

import {
  buildSettleReminderMessage,
  buildSettleReminderUrl,
  extractFirstName,
  getRemindableTransfers,
  resolveSettleUpDefaultTransfer,
} from './settleReminder.ts';

describe('extractFirstName', () => {
  it('returns the first whitespace-delimited token or falls back to "there"', () => {
    assert.equal(extractFirstName('Alex Mercer'), 'Alex');
    assert.equal(extractFirstName('  Sam   Chen  '), 'Sam');
    assert.equal(extractFirstName('Jordan'), 'Jordan');
    assert.equal(extractFirstName('   '), 'there');
    assert.equal(extractFirstName(''), 'there');
  });
});

describe('getRemindableTransfers', () => {
  it('returns only positive transfers owed to the current user enriched with isStub', () => {
    const transfers = getRemindableTransfers(
      {
        currency: 'USD',
        members: [
          {
            id: 'u-alex',
            name: 'Alex',
            email: 'alex@example.com',
            venmo_handle: 'alex-demo',
            avatar_color: '',
            avatar_emoji: '',
            avatar_photo_url: '',
            avatar_url: '',
            is_stub: false,
            joined_at: '',
            role: 'owner',
          },
          {
            id: 'u-sam',
            name: 'Sam',
            email: 'sam@example.com',
            venmo_handle: 'sam-demo',
            avatar_color: '',
            avatar_emoji: '',
            avatar_photo_url: '',
            avatar_url: '',
            is_stub: false,
            joined_at: '',
            role: 'member',
          },
          {
            id: 'u-jordan',
            name: 'Jordan',
            email: '',
            venmo_handle: '',
            avatar_color: '',
            avatar_emoji: '',
            avatar_photo_url: '',
            avatar_url: '',
            is_stub: true,
            joined_at: '',
            role: 'member',
          },
        ],
      },
      {
        currency: 'USD',
        simplified_transfers: [
          {
            from_user_id: 'u-sam',
            from_name: 'Sam',
            to_user_id: 'u-alex',
            to_name: 'Alex',
            to_venmo_handle: 'alex-demo',
            amount_minor: 4250,
          },
          {
            from_user_id: 'u-jordan',
            from_name: 'Jordan',
            to_user_id: 'u-alex',
            to_name: 'Alex',
            to_venmo_handle: 'alex-demo',
            amount_minor: 1500,
          },
          {
            from_user_id: 'u-jordan',
            from_name: 'Jordan',
            to_user_id: 'u-sam',
            to_name: 'Sam',
            to_venmo_handle: 'sam-demo',
            amount_minor: 900,
          },
          {
            from_user_id: 'u-sam',
            from_name: 'Sam',
            to_user_id: 'u-alex',
            to_name: 'Alex',
            to_venmo_handle: 'alex-demo',
            amount_minor: 0,
          },
        ],
      },
      'u-alex',
    );

    assert.deepEqual(transfers, [
      {
        fromUserId: 'u-sam',
        fromName: 'Sam',
        toUserId: 'u-alex',
        toName: 'Alex',
        amountMinor: 4250,
        currency: 'USD',
        isStub: false,
      },
      {
        fromUserId: 'u-jordan',
        fromName: 'Jordan',
        toUserId: 'u-alex',
        toName: 'Alex',
        amountMinor: 1500,
        currency: 'USD',
        isStub: true,
      },
    ]);
  });

  it('normalizes JPY currency from ledger over group default', () => {
    const transfers = getRemindableTransfers(
      { currency: 'USD', members: [] },
      {
        currency: 'JPY',
        simplified_transfers: [
          {
            from_user_id: 'u-sam',
            from_name: 'Sam',
            to_user_id: 'u-alex',
            to_name: 'Alex',
            to_venmo_handle: '',
            amount_minor: 3200,
          },
        ],
      },
      'u-alex',
    );
    assert.equal(transfers.length, 1);
    assert.equal(transfers[0]?.currency, 'JPY');
    assert.equal(transfers[0]?.isStub, false);
  });
  it('falls back to group.currency when ledger.currency is omitted or empty', () => {
    const transfers = getRemindableTransfers(
      { currency: 'JPY', members: [] },
      {
        currency: '',
        simplified_transfers: [
          {
            from_user_id: 'u-sam',
            from_name: 'Sam',
            to_user_id: 'u-alex',
            to_name: 'Alex',
            to_venmo_handle: '',
            amount_minor: 1500,
          },
        ],
      },
      'u-alex',
    );
    assert.equal(transfers[0]?.currency, 'JPY');
  });
});

describe('buildSettleReminderUrl and buildSettleReminderMessage', () => {
  it('builds canonical settle deep links with action=settle and to param', () => {
    assert.equal(
      buildSettleReminderUrl('grp 1', 'user-alex', 'https://ledger.example.com/'),
      'https://ledger.example.com/groups/grp%201/ledger?action=settle&to=user-alex',
    );
    assert.equal(
      buildSettleReminderUrl('grp-1', '   ', 'https://ledger.example.com'),
      'https://ledger.example.com/groups/grp-1/ledger?action=settle',
    );
  });

  it('formats concise method-agnostic messages in USD and JPY without Venmo handles', () => {
    const usdUrl = 'https://ledger.example.com/groups/g-1/ledger?action=settle&to=u-alex';
    assert.equal(
      buildSettleReminderMessage({
        debtorName: 'Sam Chen',
        amountMinor: 4250,
        currency: 'USD',
        groupName: 'Household',
        settleUrl: usdUrl,
      }),
      `Hey Sam! Friendly reminder to settle up $42.50 for Household on SplitLedger: ${usdUrl}`,
    );

    const jpyUrl = 'https://ledger.example.com/groups/g-2/ledger?action=settle&to=u-alex';
    assert.equal(
      buildSettleReminderMessage({
        debtorName: '  ',
        amountMinor: 5000,
        currency: 'JPY',
        groupName: '  ',
        settleUrl: jpyUrl,
      }),
      `Hey there! Friendly reminder to settle up ¥5,000 for our group on SplitLedger: ${jpyUrl}`,
    );
  });
});

describe('resolveSettleUpDefaultTransfer', () => {
  const transfers = [
    {
      from_user_id: 'u-sam',
      from_name: 'Sam',
      to_user_id: 'u-jordan',
      to_name: 'Jordan',
      to_venmo_handle: '',
      amount_minor: 1000,
    },
    {
      from_user_id: 'u-sam',
      from_name: 'Sam',
      to_user_id: 'u-alex',
      to_name: 'Alex',
      to_venmo_handle: 'alex-demo',
      amount_minor: 2500,
    },
    {
      from_user_id: 'u-pat',
      from_name: 'Pat',
      to_user_id: 'u-sam',
      to_name: 'Sam',
      to_venmo_handle: 'sam-demo',
      amount_minor: 500,
    },
  ];

  it('prefers the transfer matching preferredToUserId when current user owes them', () => {
    const picked = resolveSettleUpDefaultTransfer(
      { simplified_transfers: transfers },
      'u-sam',
      '  u-alex  ',
    );
    assert.equal(picked?.to_user_id, 'u-alex');
    assert.equal(picked?.amount_minor, 2500);
  });

  it('ignores zero-amount preferred transfers and returns undefined for empty lists', () => {
    const zeroMatch = { ...transfers[1]!, amount_minor: 0 };
    const picked = resolveSettleUpDefaultTransfer(
      { simplified_transfers: [transfers[0]!, zeroMatch] },
      'u-sam',
      'u-alex',
    );
    assert.equal(picked?.to_user_id, 'u-jordan');
    assert.equal(
      resolveSettleUpDefaultTransfer({ simplified_transfers: [] }, 'u-sam', 'u-alex'),
      undefined,
    );
  });

  it('prefers an incoming transfer when preferredToUserId equals current user', () => {
    const picked = resolveSettleUpDefaultTransfer(
      { simplified_transfers: transfers },
      'u-sam',
      'u-sam',
    );
    assert.equal(picked?.from_user_id, 'u-pat');
    assert.equal(picked?.to_user_id, 'u-sam');
  });

  it('falls back to outgoing, then incoming, then first transfer when preferred target does not match', () => {
    const fallbackOut = resolveSettleUpDefaultTransfer(
      { simplified_transfers: transfers },
      'u-sam',
      'u-missing',
    );
    assert.equal(fallbackOut?.to_user_id, 'u-jordan');

    const fallbackIn = resolveSettleUpDefaultTransfer(
      { simplified_transfers: [transfers[2]!] },
      'u-sam',
      'u-missing',
    );
    assert.equal(fallbackIn?.from_user_id, 'u-pat');

    const fallbackAny = resolveSettleUpDefaultTransfer(
      { simplified_transfers: [transfers[0]!] },
      'u-other',
      null,
    );
    assert.equal(fallbackAny?.from_user_id, 'u-sam');
  });
});
