import assert from 'node:assert/strict';
import { describe, it } from 'node:test';
import type { ExpenseDetailDTO, ScanRefundReceiptResponse } from '../api/client.ts';
import {
  applyRefundReceiptScan,
  formatReceiptDiffValue,
  MAX_RECEIPT_FILE_BYTES,
  MAX_RECEIPT_PAGES,
  MAX_RECEIPT_TOTAL_BYTES,
  readReceiptCount,
  validateReceiptUploadBatch,
  type RefundReceiptDraftFields,
} from './refundReceiptDraft.ts';

function makeExpense(overrides: Partial<ExpenseDetailDTO> = {}): ExpenseDetailDTO {
  return {
    id: 'exp-1',
    group_id: 'grp-1',
    payee: 'Target',
    description: 'Order',
    icon: '🛒',
    category: 'Shopping',
    tags: [],
    metadata: {},
    expense_date: '2026-12-01',
    amount_minor: 5000,
    currency: 'USD',
    paid_by_user_id: 'u1',
    paid_by_name: 'Alex',
    split_mode: 'itemized',
    splits: [
      { user_id: 'u1', user_name: 'Alex', owed_minor: 2500, share_value: 0 },
      { user_id: 'u2', user_name: 'Sam', owed_minor: 2500, share_value: 0 },
    ],
    items: [
      {
        id: 'item-1',
        name: 'Sweater',
        amount_minor: 3000,
        quantity: 2,
        assigned_user_ids: ['u1'],
        category: 'Shopping',
        allocation_mode: 'assigned',
      },
      {
        id: 'item-2',
        name: 'Mug',
        amount_minor: 1600,
        quantity: 1,
        assigned_user_ids: ['u2'],
        category: 'Shopping',
        allocation_mode: 'assigned',
      },
    ],
    tax_minor: 400,
    tip_minor: 0,
    receipt_attachments: [],
    comments: [],
    reactions: [],
    adjustments: [],
    history: [],
    refunds: [],
    refundable_items: [
      {
        expense_item_id: 'item-1',
        name: 'Sweater',
        amount_minor: 3000,
        quantity: 2,
        refunded_quantity: 1,
        remaining_quantity: 1,
        assigned_user_ids: ['u1'],
      },
      {
        expense_item_id: 'item-2',
        name: 'Mug',
        amount_minor: 1600,
        quantity: 1,
        refunded_quantity: 0,
        remaining_quantity: 1,
        assigned_user_ids: ['u2'],
      },
    ],
    settlement_status: 'open',
    caller_is_participant: true,
    user_net_minor: 2500,
    created_by: 'u1',
    created_at: '2026-12-01T00:00:00Z',
    updated_at: '2026-12-01T00:00:00Z',
    ...overrides,
  };
}

function makeBaseDraft(): RefundReceiptDraftFields {
  return {
    mode: 'proportional',
    refundDate: '2026-12-10',
    description: '',
    note: '',
    checkedItems: {},
    itemQtys: { 'item-1': 1, 'item-2': 1 },
    itemsAmountDollars: '',
    itemsAmountOverridden: false,
    amountDollars: '',
  };
}

function makeScan(overrides: Partial<ScanRefundReceiptResponse> = {}): ScanRefundReceiptResponse {
  return {
    attachment_id: 'a1.jpg',
    receipt_uri: 'local://a1.jpg',
    preview_url: '/api/attachments/a1.jpg',
    content_type: 'image/jpeg',
    size_bytes: 120,
    attachments: [],
    refund_date: '2026-12-15',
    amount_minor: 1630,
    suggested_description: 'Return: Sweater',
    note: 'Size exchange',
    is_full_refund: false,
    suggested_mode: 'items',
    matched_items: [{ expense_item_id: 'item-1', quantity: 3 }],
    parser_mode: 'gemini',
    warnings: [],
    ...overrides,
  };
}

describe('validateReceiptUploadBatch', () => {
  it('accepts valid image and PDF files within limits', () => {
    const jpg = new File([new Uint8Array(10)], 'r.jpg', { type: 'image/jpeg' });
    const pdf = new File([new Uint8Array(10)], 'r.pdf', { type: '' });
    const res = validateReceiptUploadBatch(2, [jpg, pdf]);
    assert.equal(res.error, undefined);
    assert.equal(res.valid.length, 2);
  });

  it('rejects unsupported MIME types and oversized batches', () => {
    const txt = new File([new Uint8Array(10)], 'notes.txt', { type: 'text/plain' });
    assert.match(validateReceiptUploadBatch(0, [txt]).error ?? '', /Unsupported file/);

    const empty = new File([], 'empty.jpg', { type: 'image/jpeg' });
    assert.match(validateReceiptUploadBatch(0, [empty]).error ?? '', /empty/);

    const huge = new File([new Uint8Array(MAX_RECEIPT_FILE_BYTES + 1)], 'huge.png', {
      type: 'image/png',
    });
    assert.match(validateReceiptUploadBatch(0, [huge]).error ?? '', /10 MiB/);

    const tooMany = Array.from(
      { length: 2 },
      (_, i) => new File([new Uint8Array(5)], `p${i}.jpg`, { type: 'image/jpeg' }),
    );
    assert.match(validateReceiptUploadBatch(MAX_RECEIPT_PAGES - 1, tooMany).error ?? '', /1 slot/);

    const big1 = new File([new Uint8Array(8 * 1024 * 1024)], 'a.jpg', { type: 'image/jpeg' });
    const big2 = new File([new Uint8Array(MAX_RECEIPT_TOTAL_BYTES - 7 * 1024 * 1024)], 'b.jpg', {
      type: 'image/jpeg',
    });
    assert.match(validateReceiptUploadBatch(0, [big1, big2]).error ?? '', /14 MiB/);
  });
});

describe('applyRefundReceiptScan', () => {
  it('keeps draft untouched in attach_only mode', () => {
    const base = makeBaseDraft();
    const out = applyRefundReceiptScan(
      makeScan({ parser_mode: 'attach_only' }),
      makeExpense(),
      base,
    );
    assert.deepEqual(out, base);
  });

  it('selects matched items, clamps qty, and applies computed default amount', () => {
    const out = applyRefundReceiptScan(makeScan(), makeExpense(), makeBaseDraft());
    assert.equal(out.mode, 'items');
    assert.equal(out.checkedItems['item-1'], true);
    assert.equal(out.itemQtys['item-1'], 1);
    assert.equal(out.itemsAmountDollars, '16.30');
    assert.equal(out.itemsAmountOverridden, false);
    assert.equal(out.refundDate, '2026-12-15');
    assert.equal(out.description, 'Return: Sweater');
    assert.equal(out.note, 'Size exchange');
  });

  it('marks itemsAmountOverridden when return fee lowers refund amount', () => {
    const out = applyRefundReceiptScan(
      makeScan({ amount_minor: 1400, note: 'Restocking fee' }),
      makeExpense(),
      makeBaseDraft(),
    );
    assert.equal(out.mode, 'items');
    assert.equal(out.itemsAmountDollars, '14.00');
    assert.equal(out.itemsAmountOverridden, true);
  });

  it('falls back from full to proportional when active refunds already exist', () => {
    const exp = makeExpense({
      refunds: [
        {
          id: 'rf-1',
          group_id: 'grp-1',
          expense_id: 'exp-1',
          expense_description: 'Order',
          description: 'Prior',
          refund_date: '2026-12-05',
          amount_minor: 1000,
          currency: 'USD',
          received_by_user_id: 'u1',
          received_by_name: 'Alex',
          mode: 'proportional',
          refunded_items: [],
          credited_by_user: {},
          status: 'confirmed',
          note: '',
          receipt_attachments: [],
          caller_involved: true,
          user_net_minor: 0,
          is_backdated: false,
          is_settled: false,
          created_by: 'u1',
          created_at: '2026-12-05T00:00:00Z',
          updated_at: '2026-12-05T00:00:00Z',
        },
      ],
    });
    const out = applyRefundReceiptScan(
      makeScan({ suggested_mode: 'full', matched_items: [], amount_minor: 2000 }),
      exp,
      makeBaseDraft(),
    );
    assert.equal(out.mode, 'proportional');
    assert.equal(out.amountDollars, '20.00');
  });

  it('preserves draft on empty scan, caps oversized proportional amounts, and formats JPY', () => {
    const existing = {
      ...makeBaseDraft(),
      description: 'Keep me',
      note: 'Original note',
    };
    const emptyOut = applyRefundReceiptScan(
      makeScan({
        suggested_mode: 'items',
        matched_items: [{ expense_item_id: 'gone', quantity: 1 }],
        suggested_description: '',
        note: '',
        refund_date: '',
        amount_minor: 0,
      }),
      makeExpense(),
      existing,
    );
    assert.equal(emptyOut.description, 'Keep me');
    assert.equal(emptyOut.note, 'Original note');
    assert.equal(emptyOut.mode, 'proportional');

    const capped = applyRefundReceiptScan(
      makeScan({ suggested_mode: 'proportional', matched_items: [], amount_minor: 99999 }),
      makeExpense(),
      makeBaseDraft(),
    );
    assert.equal(capped.amountDollars, '50.00');

    const fullOut = applyRefundReceiptScan(
      makeScan({ suggested_mode: 'full', matched_items: [], amount_minor: 5000 }),
      makeExpense(),
      makeBaseDraft(),
    );
    assert.equal(fullOut.mode, 'full');

    const jpyOut = applyRefundReceiptScan(
      makeScan({ suggested_mode: 'proportional', matched_items: [], amount_minor: 1500 }),
      makeExpense({ currency: 'JPY', amount_minor: 3000 }),
      makeBaseDraft(),
    );
    assert.equal(jpyOut.amountDollars, '1500');
  });
});

describe('readReceiptCount and formatReceiptDiffValue', () => {
  it('falls back to receipt_uri and has_receipt and detects 1-to-1 replacements', () => {
    assert.equal(readReceiptCount({}), 0);
    assert.equal(readReceiptCount({ receipt_uri: 'local://a.jpg' }), 1);
    assert.equal(readReceiptCount({ has_receipt: true }), 1);
    assert.equal(readReceiptCount({ receipt_count: 3 }), 3);
    assert.equal(
      formatReceiptDiffValue(
        { receipt_count: 1, receipt_uri: 'local://a.jpg' },
        { receipt_count: 1, receipt_uri: 'local://b.jpg' },
      ),
      'replaced',
    );
    assert.equal(
      formatReceiptDiffValue({ receipt_uri: 'local://a.jpg' }, { receipt_count: 1 }),
      null,
    );
  });

  it('validates empty batches, full slots, and mismatched MIME vs extension', () => {
    assert.match(validateReceiptUploadBatch(0, []).error ?? '', /Choose at least one/);
    const jpg = new File([new Uint8Array(4)], 'p.jpg', { type: 'image/jpeg' });
    assert.match(
      validateReceiptUploadBatch(MAX_RECEIPT_PAGES, [jpg]).error ?? '',
      /Maximum 10 receipt pages/,
    );
    const extOnly = new File([new Uint8Array(4)], 'p.webp', { type: '' });
    assert.equal(validateReceiptUploadBatch(0, [extOnly]).error, undefined);
    const badMime = new File([new Uint8Array(4)], 'p.png', { type: 'text/plain' });
    assert.match(validateReceiptUploadBatch(0, [badMime]).error ?? '', /Unsupported file/);
  });
});
