import assert from 'node:assert/strict';
import { test } from 'node:test';
import type {
  AIReviewChangeDTO,
  AIReviewExpenseResponse,
  CreateExpenseInput,
  ExpenseEditFields,
} from '../api/types.ts';
import {
  applyAcceptedCreateChanges,
  applyAcceptedUpdateChanges,
  formatAiChangeDiff,
  hasActionableAiReview,
  hasFinancialAiChanges,
  sortAiProposedChanges,
} from './aiExpenseReview.ts';

test('hasActionableAiReview ignores unavailable and empty ok responses', () => {
  assert.equal(hasActionableAiReview(null), false);
  assert.equal(
    hasActionableAiReview({
      status: 'unavailable',
      summary: 'ignored',
      duplicates: [],
      matches: [],
      proposed_changes: [],
    }),
    false,
  );
  assert.equal(
    hasActionableAiReview({
      status: 'ok',
      summary: 'Looks good',
      duplicates: [],
      matches: [],
      proposed_changes: [],
    }),
    false,
  );

  const actionable: AIReviewExpenseResponse = {
    status: 'ok',
    summary: 'Found a match',
    duplicates: [],
    matches: [
      {
        kind: 'recurring_rule',
        target_id: 'rule-1',
        title: 'Rent',
        amount_minor: 200000,
        currency: 'USD',
        reason: 'Monthly match',
      },
    ],
    proposed_changes: [],
  };
  assert.equal(hasActionableAiReview(actionable), true);
});

test('applyAcceptedCreateChanges only modifies accepted metadata fields', () => {
  const base: CreateExpenseInput = {
    payee: 'Trader Joes',
    description: 'groceries',
    expense_date: '2027-01-02',
    amount_minor: 5400,
    currency: 'USD',
    paid_by_user_id: 'u-alex',
    category: 'Other',
    tags: ['food'],
    icon: '🧾',
    metadata: { note: 'old' },
  };
  const changes: AIReviewChangeDTO[] = [
    {
      field: 'payee',
      reason: 'Fix apostrophe',
      current_string: 'Trader Joes',
      proposed_string: "Trader Joe's",
    },
    { field: 'category', reason: 'History', current_string: 'Other', proposed_string: 'Groceries' },
    { field: 'icon', reason: 'Better icon', current_string: '🧾', proposed_string: '🛒' },
    {
      field: 'tags',
      reason: 'Consistent tags',
      current_tags: ['food'],
      proposed_tags: ['food', 'weekly'],
    },
    {
      field: 'metadata',
      reason: 'Add store',
      current_metadata: { note: 'old' },
      proposed_metadata: { note: 'old', store: '101', converted_to_refund_id: 'should-strip' },
    },
  ];
  const accepted = new Set(['payee', 'category', 'tags', 'metadata']);
  const updated = applyAcceptedCreateChanges(base, changes, accepted);

  assert.equal(updated.payee, "Trader Joe's");
  assert.equal(updated.category, 'Groceries');
  assert.equal(updated.icon, '🧾'); // unchecked
  assert.deepEqual(updated.tags, ['food', 'weekly']);
  assert.deepEqual(updated.metadata, { note: 'old', store: '101' });
  // Non-metadata fields stay identical
  assert.equal(updated.amount_minor, 5400);
  assert.equal(updated.expense_date, '2027-01-02');
  assert.equal(updated.paid_by_user_id, 'u-alex');
});

test('applyAcceptedCreateChanges and applyAcceptedUpdateChanges handle financial and date fields', () => {
  const createBase: CreateExpenseInput = {
    payee: 'Coffee',
    expense_date: '2027-01-02',
    amount_minor: 450000,
    currency: 'USD',
    paid_by_user_id: 'u-alex',
    split_mode: 'percent',
    percents: { 'u-alex': 60, 'u-sam': 40 },
  };
  const changes: AIReviewChangeDTO[] = [
    {
      field: 'amount_minor',
      financial: true,
      reason: 'Decimal typo',
      current_minor: 450000,
      proposed_minor: 4500,
    },
    {
      field: 'paid_by_user_id',
      financial: true,
      reason: 'Sam paid',
      current_string: 'u-alex',
      proposed_string: 'u-sam',
      current_label: 'Alex',
      proposed_label: 'Sam',
    },
    {
      field: 'split_mode',
      financial: true,
      reason: 'Equal split',
      current_string: 'percent',
      proposed_string: 'equal',
    },
    {
      field: 'expense_date',
      reason: 'Yesterday',
      current_string: '2027-01-02',
      proposed_string: '2027-01-01',
    },
  ];
  const created = applyAcceptedCreateChanges(
    createBase,
    changes,
    new Set(['amount_minor', 'paid_by_user_id', 'split_mode', 'expense_date']),
    ['u-alex', 'u-sam'],
  );
  assert.equal(created.amount_minor, 4500);
  assert.equal(created.paid_by_user_id, 'u-sam');
  assert.equal(created.split_mode, 'equal');
  assert.deepEqual(created.participants, ['u-alex', 'u-sam']);
  assert.equal(created.percents, undefined);
  assert.equal(created.exact_minor, undefined);
  assert.equal(created.shares, undefined);
  assert.equal(created.expense_date, '2027-01-01');

  const updateBase: ExpenseEditFields = {
    payee: 'Coffee',
    expense_date: '2027-01-02',
    amount_minor: 1200,
    split_mode: 'exact',
    participants: ['u-alex', 'u-sam'],
    exact_minor: { 'u-alex': 600, 'u-sam': 600 },
  };
  const updated = applyAcceptedUpdateChanges(
    updateBase,
    [
      {
        field: 'split_mode',
        financial: true,
        reason: 'Personal',
        current_string: 'exact',
        proposed_string: 'personal',
      },
    ],
    new Set(['split_mode']),
    ['u-alex', 'u-sam'],
  );
  assert.equal(updated.split_mode, 'personal');
  assert.equal(updated.participants, undefined);
  assert.equal(updated.exact_minor, undefined);
  assert.equal(updated.percents, undefined);
  assert.equal(updated.shares, undefined);

  // Empty groupMemberIds leaves split_mode untouched for 'equal'.
  const noMembers = applyAcceptedCreateChanges(
    createBase,
    [
      {
        field: 'split_mode',
        financial: true,
        reason: 'Equal',
        current_string: 'percent',
        proposed_string: 'equal',
      },
      {
        field: 'amount_minor',
        financial: true,
        reason: 'Invalid zero',
        current_minor: 450000,
        proposed_minor: 0,
      },
    ],
    new Set(['split_mode', 'amount_minor']),
    [],
  );
  assert.equal(noMembers.split_mode, 'percent');
  assert.equal(noMembers.amount_minor, 450000);

  // Clearing metadata to {} becomes undefined on create and preserves converted_to_* on update.
  const clearedCreate = applyAcceptedCreateChanges(
    { ...createBase, metadata: { note: 'old' } },
    [
      {
        field: 'metadata',
        reason: 'Clear metadata',
        current_metadata: { note: 'old' },
        proposed_metadata: {},
      },
    ],
    new Set(['metadata']),
  );
  assert.equal(clearedCreate.metadata, undefined);

  const clearedUpdate = applyAcceptedUpdateChanges(
    { ...updateBase, metadata: { note: 'old', converted_to_refund_id: 'keep' } },
    [
      {
        field: 'metadata',
        reason: 'Clear metadata',
        current_metadata: { note: 'old' },
        proposed_metadata: {},
      },
    ],
    new Set(['metadata']),
  );
  assert.deepEqual(clearedUpdate.metadata, { converted_to_refund_id: 'keep' });
});

test('applyAcceptedUpdateChanges preserves internal metadata keys and untouched fields', () => {
  const base: ExpenseEditFields = {
    payee: 'TJ',
    description: 'Snacks',
    expense_date: '2027-01-01',
    amount_minor: 1500,
    icon: '🧾',
    metadata: { note: 'a', converted_to_refund_id: 'keep-me' },
  };
  const changes: AIReviewChangeDTO[] = [
    {
      field: 'description',
      reason: 'Clarify',
      current_string: 'Snacks',
      proposed_string: 'Party snacks',
    },
    {
      field: 'metadata',
      reason: 'Add aisle',
      current_metadata: { note: 'a' },
      proposed_metadata: { note: 'a', aisle: '4', converted_to_parent_expense_id: 'strip-me' },
    },
  ];
  const updated = applyAcceptedUpdateChanges(base, changes, new Set(['description', 'metadata']));
  assert.equal(updated.payee, 'TJ');
  assert.equal(updated.description, 'Party snacks');
  assert.equal(updated.amount_minor, 1500);
  assert.deepEqual(updated.metadata, {
    converted_to_refund_id: 'keep-me',
    note: 'a',
    aisle: '4',
  });
});

test('sortAiProposedChanges places financial fields first and hasFinancialAiChanges detects them', () => {
  const changes: AIReviewChangeDTO[] = [
    { field: 'payee', reason: 'typo', current_string: 'A', proposed_string: 'B' },
    { field: 'amount_minor', reason: 'typo', current_minor: 450000, proposed_minor: 4500 },
    { field: 'category', reason: 'cat', current_string: 'Other', proposed_string: 'Dining' },
    { field: 'paid_by_user_id', reason: 'payer', current_string: 'u1', proposed_string: 'u2' },
  ];
  assert.equal(hasFinancialAiChanges(changes), true);
  assert.equal(
    hasFinancialAiChanges(changes.filter((c) => c.field === 'payee' || c.field === 'category')),
    false,
  );
  const sorted = sortAiProposedChanges(changes);
  assert.deepEqual(
    sorted.map((c) => c.field),
    ['amount_minor', 'paid_by_user_id', 'payee', 'category'],
  );
});

test('formatAiChangeDiff computes string, financial, tag, and metadata diffs', () => {
  const amtDiff = formatAiChangeDiff(
    {
      field: 'amount_minor',
      financial: true,
      reason: 'Decimal typo',
      current_minor: 450000,
      proposed_minor: 4500,
    },
    { currency: 'USD' },
  );
  assert.equal(amtDiff.financial, true);
  assert.equal(amtDiff.label, 'Amount');
  assert.equal(amtDiff.beforeText, '$4,500.00');
  assert.equal(amtDiff.afterText, '$45.00');

  const payerDiff = formatAiChangeDiff(
    {
      field: 'paid_by_user_id',
      financial: true,
      reason: 'Wrong payer',
      current_string: 'u-alex',
      proposed_string: 'u-sam',
    },
    { memberNameById: { 'u-alex': 'Alex', 'u-sam': 'Sam' } },
  );
  assert.equal(payerDiff.beforeText, 'Alex');
  assert.equal(payerDiff.afterText, 'Sam');

  const splitDiff = formatAiChangeDiff({
    field: 'split_mode',
    financial: true,
    reason: 'Personal',
    current_string: 'equal',
    proposed_string: 'personal',
  });
  assert.equal(splitDiff.beforeText, 'Equal');
  assert.equal(splitDiff.afterText, 'Personal');

  const tagDiff = formatAiChangeDiff({
    field: 'tags',
    reason: 'Consistent',
    current_tags: ['old', 'shared'],
    proposed_tags: ['shared', 'new'],
  });
  assert.deepEqual(tagDiff.addedItems, ['new']);
  assert.deepEqual(tagDiff.removedItems, ['old']);

  const metaDiff = formatAiChangeDiff({
    field: 'metadata',
    reason: 'Store metadata',
    current_metadata: { a: '1', b: '2' },
    proposed_metadata: { a: '10', c: '3' },
  });
  assert.deepEqual(metaDiff.changedPairs, [
    { key: 'a', before: '1', after: '10', status: 'updated' },
    { key: 'b', before: '2', status: 'removed' },
    { key: 'c', after: '3', status: 'added' },
  ]);

  const strDiff = formatAiChangeDiff({
    field: 'category',
    reason: 'Match history',
    current_string: '',
    proposed_string: 'Groceries',
  });
  assert.equal(strDiff.beforeText, '(empty)');
  assert.equal(strDiff.afterText, 'Groceries');
});
