import assert from 'node:assert/strict';
import { afterEach, beforeEach, describe, it } from 'node:test';
import type { GroupDetailDTO, LedgerResponse, UserDTO } from '../api/client';
import {
  clearOfflineSnapshot,
  isNetworkError,
  loadOfflineSnapshot,
  OFFLINE_SNAPSHOT_KEY,
  saveOfflineSnapshot,
} from './offlineCache.ts';

function makeMockStorage() {
  const data = new Map<string, string>();
  return {
    get length() {
      return data.size;
    },
    key(index: number) {
      return Array.from(data.keys())[index] ?? null;
    },
    getItem(k: string) {
      return data.has(k) ? data.get(k)! : null;
    },
    setItem(k: string, v: string) {
      data.set(k, v);
    },
    removeItem(k: string) {
      data.delete(k);
    },
    clear() {
      data.clear();
    },
  } as Storage;
}

const sampleUser: UserDTO = {
  id: 'u_alex',
  name: 'Alex',
  email: 'alex@example.com',
  venmo_handle: 'alex',
  avatar_url: '',
  avatar_color: '',
  avatar_emoji: '',
  avatar_photo_url: '',
  is_admin: false,
  is_stub: false,
  created_at: '2026-01-01T00:00:00Z',
};

const sampleGroup: GroupDetailDTO = {
  id: 'g_house',
  name: 'Household',
  icon: '🏡',
  currency: 'USD',
  simplify_debts: true,
  default_split_mode: 'equal',
  default_split_config: { participants: ['u_alex'] },
  categories: ['Groceries'],
  category_icons: {},
  members: [
    {
      id: 'u_alex',
      name: 'Alex',
      email: 'alex@example.com',
      role: 'member',
      venmo_handle: 'alex',
      avatar_url: '',
      avatar_color: '',
      avatar_emoji: '',
      avatar_photo_url: '',
      is_stub: false,
      joined_at: '2026-01-01T00:00:00Z',
    },
  ],
  created_at: '2026-01-01T00:00:00Z',
};

const sampleLedger = {
  group_id: 'g_house',
  currency: 'USD',
  your_balance_minor: 4200,
  balances: [],
  simplified_transfers: [],
  due_recurring: [],
  open_adjustments: [],
  open_expenses: [],
  open_refunds: [],
  open_settlements: [],
  settled_items: Array.from({ length: 120 }, (_, i) => ({ id: `s_${i}` })),
  settled_count: 120,
  settled_has_more: false,
  checkpoints: [],
} as unknown as LedgerResponse;

describe('offlineCache', () => {
  const originalWindow = (globalThis as { window?: unknown }).window;

  beforeEach(() => {
    (globalThis as { window?: unknown }).window = { localStorage: makeMockStorage() };
  });

  afterEach(() => {
    if (originalWindow === undefined) {
      delete (globalThis as { window?: unknown }).window;
    } else {
      (globalThis as { window?: unknown }).window = originalWindow;
    }
  });

  it('saves sanitized snapshot without emails and caps settled_items', () => {
    assert.equal(saveOfflineSnapshot(sampleUser, sampleGroup, sampleLedger), true);
    const loaded = loadOfflineSnapshot('u_alex');
    assert.ok(loaded);
    assert.equal(loaded.user.email, '');
    const [firstMember] = loaded.group.members;
    assert.ok(firstMember);
    assert.equal(firstMember.email, '');
    assert.equal(loaded.ledger.settled_items.length, 100);
    assert.equal(loaded.ledger.settled_has_more, true);
    assert.equal(loadOfflineSnapshot('u_other'), null);
  });

  it('clears snapshot on logout and discards corrupt JSON', () => {
    saveOfflineSnapshot(sampleUser, sampleGroup, sampleLedger);
    clearOfflineSnapshot();
    assert.equal(loadOfflineSnapshot('u_alex'), null);

    (globalThis as { window: { localStorage: Storage } }).window.localStorage.setItem(
      OFFLINE_SNAPSHOT_KEY,
      '{bad-json',
    );
    assert.equal(loadOfflineSnapshot('u_alex'), null);
    assert.equal(
      (globalThis as { window: { localStorage: Storage } }).window.localStorage.getItem(
        OFFLINE_SNAPSHOT_KEY,
      ),
      null,
    );
  });

  it('distinguishes network failures from HTTP errors', () => {
    assert.equal(isNetworkError(new TypeError('Failed to fetch')), true);
    assert.equal(isNetworkError(new TypeError("You're offline — reconnect to continue.")), true);
    assert.equal(
      isNetworkError(new TypeError('Network error — check your connection and try again.')),
      true,
    );
    assert.equal(isNetworkError({ status: 401, message: 'unauthorized' }), false);
    assert.equal(isNetworkError({ status: 500, message: 'server error' }), false);
  });
});
