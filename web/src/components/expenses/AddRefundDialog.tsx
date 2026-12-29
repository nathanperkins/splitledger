import { useEffect, useMemo, useRef, useState, type FormEvent } from 'react';
import {
  api,
  type CreateRefundInput,
  type ExpenseDetailDTO,
  type GroupMemberDTO,
} from '../../api/client';
import { todayPlainDate } from '../../lib/dates';
import { formatExpenseTitle } from '../../lib/expenseLabel';
import { resetFieldAriaInvalid } from '../../lib/formValidation';
import {
  currencyExponent,
  currencyInputMode,
  currencyInputPlaceholder,
  currencySymbol,
  minorToInputValue,
  formatMinor,
  formatSignedMinor,
  normalizeCurrency,
  parseDecimalToMinor,
} from '../../lib/money';
import {
  computeFullRefundPreview,
  computeItemsRefundPreview,
  computeProportionalRefundPreview,
  computeRemainingRefundableMinor,
  computeSingleItemDefaultMinor,
  refundNetDeltaForUser,
  type RefundPreviewResult,
} from '../../lib/refunds';
import { DiscardChangesDialog } from '../ui/ConfirmDialog';
import { ModalDialog } from '../ui/ModalDialog';

type RefundMode = 'items' | 'full' | 'proportional' | 'custom';
type RefundStatus = 'confirmed' | 'pending';

interface AddRefundDialogProps {
  open: boolean;
  onClose: () => void;
  groupId: string;
  expense: ExpenseDetailDTO;
  members: GroupMemberDTO[];
  currentUserId: string;
  onCreated: () => void;
}

export function AddRefundDialog({
  open,
  onClose,
  groupId,
  expense,
  members,
  currentUserId,
  onCreated,
}: AddRefundDialogProps) {
  const currency = normalizeCurrency(expense.currency);
  const [isDirty, setIsDirty] = useState(false);
  const [submitting, setSubmitting] = useState(false);
  const [confirmDiscardOpen, setConfirmDiscardOpen] = useState(false);

  const requestClose = () => {
    if (submitting) {
      return;
    }
    if (isDirty) {
      setConfirmDiscardOpen(true);
      return;
    }
    onClose();
  };

  return (
    <>
      <ModalDialog
        open={open}
        dirty={isDirty}
        disableClose={submitting}
        onCloseRequest={requestClose}
        onClose={() => {
          setIsDirty(false);
          setSubmitting(false);
          setConfirmDiscardOpen(false);
          onClose();
        }}
        title="Add Refund"
        subtitle={`${expense.icon ? `${expense.icon} ` : ''}${formatExpenseTitle(expense.payee, expense.description)} · ${formatMinor(expense.amount_minor, currency)}`}
        wide
      >
        <AddRefundForm
          groupId={groupId}
          expense={expense}
          members={members}
          currentUserId={currentUserId}
          onDirtyChange={setIsDirty}
          onSubmittingChange={setSubmitting}
          onCancel={requestClose}
          onCreated={() => {
            setIsDirty(false);
            setSubmitting(false);
            setConfirmDiscardOpen(false);
            onCreated();
          }}
        />
      </ModalDialog>
      <DiscardChangesDialog
        open={open && confirmDiscardOpen}
        onKeepEditing={() => setConfirmDiscardOpen(false)}
        onDiscard={() => {
          setConfirmDiscardOpen(false);
          setIsDirty(false);
          onClose();
        }}
      />
    </>
  );
}

function AddRefundForm({
  groupId,
  expense,
  members,
  currentUserId,
  onDirtyChange,
  onSubmittingChange,
  onCancel,
  onCreated,
}: {
  groupId: string;
  expense: ExpenseDetailDTO;
  members: GroupMemberDTO[];
  currentUserId: string;
  onDirtyChange: (dirty: boolean) => void;
  onSubmittingChange: (submitting: boolean) => void;
  onCancel: () => void;
  onCreated: () => void;
}) {
  const currency = normalizeCurrency(expense.currency);
  const symbol = currencySymbol(currency);
  const amountStep = currencyExponent(currency) === 0 ? '1' : '0.01';
  const amountInputMode = currencyInputMode(currency);
  const amountPlaceholder = currencyInputPlaceholder(currency);
  const zeroStr = formatMinor(0, currency);
  const hasStoredItems = expense.refundable_items.length > 0;
  const isItemizedSplit = expense.split_mode === 'itemized';
  const hasRefundableItems =
    hasStoredItems &&
    expense.refundable_items.some((it) => it.remaining_quantity > 0);
  const hasActiveRefunds = expense.refunds.length > 0;
  const remainingRefundableMinor = useMemo(
    () => computeRemainingRefundableMinor(expense),
    [expense],
  );

  const initialMode: RefundMode = hasRefundableItems
    ? 'items'
    : !hasActiveRefunds
      ? 'full'
      : 'proportional';

  const [mode, setMode] = useState<RefundMode>(initialMode);
  const [status, setStatus] = useState<RefundStatus>('confirmed');
  const [receivedBy, setReceivedBy] = useState(expense.paid_by_user_id);
  const [refundDate, setRefundDate] = useState(() => todayPlainDate());
  const [description, setDescription] = useState('');
  const [note, setNote] = useState('');

  // Items mode state
  const [checkedItems, setCheckedItems] = useState<Record<string, boolean>>({});
  const [itemQtys, setItemQtys] = useState<Record<string, number>>(() =>
    Object.fromEntries(
      expense.refundable_items.map((it) => [it.expense_item_id, 1]),
    ),
  );
  const [itemsAmountDollars, setItemsAmountDollars] = useState('');
  const [itemsAmountOverridden, setItemsAmountOverridden] = useState(false);

  // Proportional / Custom mode state
  const [amountDollars, setAmountDollars] = useState('');
  const [customCredits, setCustomCredits] = useState<Record<string, string>>(() =>
    Object.fromEntries(members.map((m) => [m.id, '0.00'])),
  );

  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState('');
  const itemsAmountInputRef = useRef<HTMLInputElement>(null);

  const serializeRefundForm = (vals: {
    mode: RefundMode;
    status: RefundStatus;
    receivedBy: string;
    refundDate: string;
    description: string;
    note: string;
    checkedItems: Record<string, boolean>;
    itemQtys: Record<string, number>;
    itemsAmountDollars: string;
    itemsAmountOverridden: boolean;
    amountDollars: string;
    customCredits: Record<string, string>;
  }) => {
    const selectedItemState = expense.refundable_items
      .filter((it) => Boolean(vals.checkedItems[it.expense_item_id]))
      .map((it) => [it.expense_item_id, vals.itemQtys[it.expense_item_id] ?? 1]);
    return JSON.stringify({
      mode: vals.mode,
      status: vals.status,
      receivedBy: vals.receivedBy,
      refundDate: vals.refundDate,
      description: vals.description,
      note: vals.note,
      selectedItemState,
      itemsAmountDollars: vals.itemsAmountDollars,
      itemsAmountOverridden: vals.itemsAmountOverridden,
      amountDollars: vals.amountDollars,
      customCredits: Object.keys(vals.customCredits)
        .sort()
        .map((k) => [k, (vals.customCredits[k] ?? '').trim()]),
    });
  };

  const [initialSnapshot] = useState(() =>
    serializeRefundForm({
      mode,
      status,
      receivedBy,
      refundDate,
      description,
      note,
      checkedItems,
      itemQtys,
      itemsAmountDollars,
      itemsAmountOverridden,
      amountDollars,
      customCredits,
    }),
  );

  const currentSnapshot = serializeRefundForm({
    mode,
    status,
    receivedBy,
    refundDate,
    description,
    note,
    checkedItems,
    itemQtys,
    itemsAmountDollars,
    itemsAmountOverridden,
    amountDollars,
    customCredits,
  });

  useEffect(() => {
    onDirtyChange(currentSnapshot !== initialSnapshot);
  }, [currentSnapshot, initialSnapshot, onDirtyChange]);

  useEffect(() => {
    onSubmittingChange(submitting);
  }, [submitting, onSubmittingChange]);

  const memberNames = useMemo(
    () => Object.fromEntries(members.map((m) => [m.id, m.name])),
    [members],
  );

  const selectedItems = useMemo(
    () =>
      expense.refundable_items
        .filter(
          (it) =>
            it.remaining_quantity > 0 && Boolean(checkedItems[it.expense_item_id]),
        )
        .map((it) => ({
          expenseItemId: it.expense_item_id,
          quantity: Math.min(
            Math.max(1, itemQtys[it.expense_item_id] ?? 1),
            it.remaining_quantity,
          ),
        })),
    [expense.refundable_items, checkedItems, itemQtys],
  );

  const syncItemsDefaultAmount = (
    nextChecked: Record<string, boolean>,
    nextQtys: Record<string, number>,
  ) => {
    const nextSel = expense.refundable_items
      .filter(
        (it) =>
          it.remaining_quantity > 0 && Boolean(nextChecked[it.expense_item_id]),
      )
      .map((it) => ({
        expenseItemId: it.expense_item_id,
        quantity: Math.min(
          Math.max(1, nextQtys[it.expense_item_id] ?? 1),
          it.remaining_quantity,
        ),
      }));
    if (nextSel.length === 0) {
      setItemsAmountDollars('');
      setItemsAmountOverridden(false);
      resetFieldAriaInvalid(itemsAmountInputRef.current);
      return;
    }
    const base = computeItemsRefundPreview(expense, nextSel, null);
    setItemsAmountDollars(
      base.defaultAmountMinor > 0 ? minorToInputValue(base.defaultAmountMinor, currency) : '',
    );
    setItemsAmountOverridden(false);
    resetFieldAriaInvalid(itemsAmountInputRef.current);
  };

  const handleToggleItem = (itemId: string) => {
    const nextChecked = { ...checkedItems, [itemId]: !checkedItems[itemId] };
    setCheckedItems(nextChecked);
    setError('');
    syncItemsDefaultAmount(nextChecked, itemQtys);
  };

  const handleChangeItemQty = (itemId: string, qty: number) => {
    const nextQtys = { ...itemQtys, [itemId]: qty };
    setItemQtys(nextQtys);
    setError('');
    const nextChecked = checkedItems[itemId]
      ? checkedItems
      : { ...checkedItems, [itemId]: true };
    if (!checkedItems[itemId]) {
      setCheckedItems(nextChecked);
    }
    syncItemsDefaultAmount(nextChecked, nextQtys);
  };

  const preview: RefundPreviewResult = useMemo(() => {
    if (mode === 'full') {
      return computeFullRefundPreview(expense);
    }
    if (mode === 'items') {
      const parsedOverride = itemsAmountOverridden
        ? parseDecimalToMinor(itemsAmountDollars, currency)
        : null;
      if (itemsAmountOverridden && (parsedOverride === null || parsedOverride <= 0)) {
        const base = computeItemsRefundPreview(expense, selectedItems, null);
        return {
          ...base,
          amountMinor: 0,
          error: `Enter a valid final refund amount greater than ${zeroStr}.`,
        };
      }
      return computeItemsRefundPreview(expense, selectedItems, parsedOverride);
    }
    if (mode === 'proportional') {
      const parsed = parseDecimalToMinor(amountDollars, currency);
      return computeProportionalRefundPreview(expense, parsed);
    }
    // Custom mode
    const parsedTotal = parseDecimalToMinor(amountDollars, currency);
    if (parsedTotal === null || parsedTotal <= 0) {
      return {
        amountMinor: 0,
        defaultAmountMinor: 0,
        remainingRefundableMinor,
        creditedByUser: {},
        itemAmounts: {},
        error: `Enter a refund amount greater than ${zeroStr}.`,
      };
    }
    if (parsedTotal > remainingRefundableMinor) {
      return {
        amountMinor: 0,
        defaultAmountMinor: 0,
        remainingRefundableMinor,
        creditedByUser: {},
        itemAmounts: {},
        error: `Refund amount (${formatMinor(parsedTotal, currency)}) exceeds remaining refundable balance (${formatMinor(remainingRefundableMinor, currency)}).`,
      };
    }
    const credits: Record<string, number> = {};
    let sum = 0;
    for (const m of members) {
      const raw = (customCredits[m.id] ?? '').trim();
      const c = raw === '' ? 0 : parseDecimalToMinor(raw, currency);
      if (c === null) {
        return {
          amountMinor: parsedTotal,
          defaultAmountMinor: parsedTotal,
          remainingRefundableMinor,
          creditedByUser: {},
          itemAmounts: {},
          error: `Enter a valid credit amount for ${m.name}.`,
        };
      }
      credits[m.id] = c;
      sum += c;
    }
    if (sum !== parsedTotal) {
      return {
        amountMinor: parsedTotal,
        defaultAmountMinor: parsedTotal,
        remainingRefundableMinor,
        creditedByUser: credits,
        itemAmounts: {},
        error: `Custom credits total ${formatMinor(sum, currency)} — must equal ${formatMinor(parsedTotal, currency)}.`,
      };
    }
    return {
      amountMinor: parsedTotal,
      defaultAmountMinor: parsedTotal,
      remainingRefundableMinor,
      creditedByUser: credits,
      itemAmounts: {},
    };
  }, [
    mode,
    expense,
    selectedItems,
    itemsAmountDollars,
    itemsAmountOverridden,
    amountDollars,
    customCredits,
    members,
    remainingRefundableMinor,
    currency,
    zeroStr,
  ]);

  const handleSubmit = async (e: FormEvent) => {
    e.preventDefault();
    if (submitting) {
      return;
    }
    setError('');

    if (remainingRefundableMinor <= 0) {
      setError(`This expense has already been fully refunded (${zeroStr} remaining).`);
      return;
    }
    if (mode === 'full' && hasActiveRefunds) {
      setError('Cannot create a full refund while active refunds already exist.');
      return;
    }
    if (preview.error) {
      setError(preview.error);
      return;
    }

    const body: CreateRefundInput = {
      mode,
      status,
      refund_date: refundDate,
      received_by_user_id: receivedBy,
      description: description.trim() || undefined,
      note: note.trim() || undefined,
    };

    if (mode === 'items') {
      body.items = selectedItems.map((s) => ({
        expense_item_id: s.expenseItemId,
        quantity: s.quantity,
      }));
      if (
        itemsAmountOverridden &&
        preview.amountMinor > 0 &&
        preview.amountMinor !== preview.defaultAmountMinor
      ) {
        body.amount_minor = preview.amountMinor;
      }
    } else if (mode === 'proportional') {
      body.amount_minor = preview.amountMinor;
    } else if (mode === 'custom') {
      body.amount_minor = preview.amountMinor;
      body.custom_credits = preview.creditedByUser;
    }

    setSubmitting(true);
    try {
      await api.createRefund(groupId, expense.id, body);
      onCreated();
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Failed to create refund.');
    } finally {
      setSubmitting(false);
    }
  };

  const modeTabs: Array<{ id: RefundMode; label: string; disabled?: boolean }> = [];
  if (hasStoredItems) {
    modeTabs.push({
      id: 'items',
      label: 'Select Items',
      disabled: !hasRefundableItems,
    });
  }
  modeTabs.push(
    { id: 'full', label: 'Entire Order', disabled: hasActiveRefunds },
    { id: 'proportional', label: 'Partial Order' },
    { id: 'custom', label: 'Exact Credits' },
  );

  const firstRefundableItemId = expense.refundable_items.find(
    (it) => it.remaining_quantity > 0,
  )?.expense_item_id;

  return (
    <form className="form-stack" onSubmit={handleSubmit}>
      {error && (
        <div className="alert alert-danger" role="alert">
          {error}
        </div>
      )}

      <div className="refund-parent-summary">
        <div className="flex-between">
          <strong>
            {expense.icon ? `${expense.icon} ` : ''}
            {formatExpenseTitle(expense.payee, expense.description)}
          </strong>
          <span className="mono tabular" style={{ fontWeight: 750 }}>
            {formatMinor(expense.amount_minor, currency)}
          </span>
        </div>
        <div className="card-meta tabular">
          Paid by {expense.paid_by_name} · Original splits:{' '}
          {expense.splits
            .map((s) => `${s.user_name} ${formatMinor(s.owed_minor, currency)}`)
            .join(' · ')}
          {expense.tax_minor > 0 ? ` (incl. ${formatMinor(expense.tax_minor, currency)} tax)` : ''}
          {expense.tip_minor > 0 ? ` (incl. ${formatMinor(expense.tip_minor, currency)} tip)` : ''}
          {remainingRefundableMinor < expense.amount_minor
            ? ` · Remaining refundable: ${formatMinor(remainingRefundableMinor, currency)}`
            : ''}
        </div>
      </div>

      {remainingRefundableMinor === 0 && (
        <div className="alert alert-danger" role="status">
          This expense has already been fully refunded ({zeroStr} remaining).
        </div>
      )}

      <div className="field">
        <span className="field-label-text">Refund Mode</span>
        <div className="split-mode-row" role="group" aria-label="Refund mode">
          {modeTabs.map((t) => (
            <button
              key={t.id}
              type="button"
              className="chip"
              aria-pressed={mode === t.id}
              disabled={t.disabled}
              onClick={() => {
                setMode(t.id);
                setError('');
              }}
            >
              {t.label}
            </button>
          ))}
        </div>
        {hasActiveRefunds && (
          <span className="hint">
            Entire Order refund is unavailable because an active refund already exists on this expense.
          </span>
        )}
      </div>

      {mode === 'items' && hasStoredItems && (
        <div className="stack-sm">
          <fieldset className="fieldset-plain">
            <legend className="hint" style={{ marginBottom: '0.5rem' }}>
              {isItemizedSplit
                ? 'Select returned item(s) — each item credits strictly according to its original split plus proportional tax & tip:'
                : `Select returned item(s) — refunds split according to the parent expense's original ${expense.split_mode} split plus proportional tax & tip:`}
            </legend>
            <div className="refund-items-list">
              {expense.refundable_items.map((it) => {
                const exhausted = it.remaining_quantity <= 0;
                const checked = !exhausted && Boolean(checkedItems[it.expense_item_id]);
                const qty = Math.min(
                  Math.max(1, itemQtys[it.expense_item_id] ?? 1),
                  Math.max(1, it.remaining_quantity),
                );
                const unitMinor = Math.round(it.amount_minor / Math.max(1, it.quantity));
                const estLineTotal = exhausted
                  ? 0
                  : computeSingleItemDefaultMinor(expense, it, qty);
                const splitLabel =
                  isItemizedSplit && it.assigned_user_ids.length > 0
                    ? `Assigned to ${it.assigned_user_ids.map((uid) => memberNames[uid] ?? uid).join(' & ')}`
                    : `Split via original ${expense.split_mode} split`;

                return (
                  <div
                    key={it.expense_item_id}
                    className={`refund-item-row ${checked ? 'is-selected' : ''} ${exhausted ? 'is-exhausted' : ''}`}
                  >
                    <label className="refund-item-check">
                      <input
                        type="checkbox"
                        checked={checked}
                        disabled={exhausted}
                        data-initial-focus={
                          it.expense_item_id === firstRefundableItemId ? 'true' : undefined
                        }
                        onChange={() => handleToggleItem(it.expense_item_id)}
                      />
                      <span className="refund-item-info">
                        <span className="refund-item-name">{it.name}</span>
                        <span className="card-meta">
                          {it.quantity > 1
                            ? `${formatMinor(unitMinor, currency)} each (${formatMinor(it.amount_minor, currency)} line)`
                            : formatMinor(it.amount_minor, currency)}{' '}
                          · {isItemizedSplit && it.assigned_user_ids.length > 0 ? (
                            <>
                              Assigned to{' '}
                              <strong>
                                {it.assigned_user_ids
                                  .map((uid) => memberNames[uid] ?? uid)
                                  .join(' & ')}
                              </strong>
                            </>
                          ) : (
                            splitLabel
                          )}{' '}
                          ·{' '}
                          {exhausted ? (
                            <span className="badge badge-ok">Refunded</span>
                          ) : (
                            `${it.remaining_quantity} of ${it.quantity} remaining`
                          )}
                        </span>
                      </span>
                    </label>

                    <div className="refund-item-controls">
                      {!exhausted && it.remaining_quantity > 1 && (
                        <label className="refund-qty-label">
                          <span>Qty</span>
                          <select
                            aria-label={`Quantity for ${it.name}`}
                            className="input input-compact mono"
                            aria-invalid="false"
                            value={qty}
                            onChange={(e) =>
                              handleChangeItemQty(it.expense_item_id, Number(e.target.value))
                            }
                          >
                            {Array.from(
                              { length: it.remaining_quantity },
                              (_, i) => i + 1,
                            ).map((n) => (
                              <option key={n} value={n}>
                                {n} of {it.remaining_quantity}
                              </option>
                            ))}
                          </select>
                        </label>
                      )}
                      {!exhausted && (
                        <span className="mono tabular refund-item-est">
                          {formatMinor(estLineTotal, currency)}
                        </span>
                      )}
                    </div>
                  </div>
                );
              })}
            </div>
          </fieldset>

          <div className="field">
            <div className="flex-between">
              <label htmlFor="refund-items-amount">Final Refund Amount ({symbol})</label>
              {itemsAmountOverridden && preview.defaultAmountMinor > 0 && (
                <button
                  type="button"
                  className="btn btn-ghost btn-sm"
                  onClick={() => {
                    setItemsAmountDollars(minorToInputValue(preview.defaultAmountMinor, currency));
                    setItemsAmountOverridden(false);
                    resetFieldAriaInvalid(itemsAmountInputRef.current);
                  }}
                >
                  Reset to {formatMinor(preview.defaultAmountMinor, currency)}
                </button>
              )}
            </div>
            <input
              ref={itemsAmountInputRef}
              id="refund-items-amount"
              type="number"
              inputMode={amountInputMode}
              step={amountStep}
              min={amountStep}
              placeholder={amountPlaceholder}
              className="input mono tabular"
              required={selectedItems.length > 0 && remainingRefundableMinor > 0}
              aria-invalid="false"
              data-error="refund-items-amount-err"
              value={itemsAmountDollars}
              onChange={(e) => {
                setItemsAmountDollars(e.target.value);
                setItemsAmountOverridden(true);
              }}
            />
            <div id="refund-items-amount-err" className="error-msg">
              Enter an amount greater than {zeroStr}.
            </div>
            {selectedItems.length > 0 &&
              remainingRefundableMinor > 0 &&
              (preview.rawDefaultAmountMinor ?? preview.defaultAmountMinor) <= 0 &&
              !itemsAmountOverridden && (
                <span className="hint">
                  Computed refund is {zeroStr} or less due to proportional discounts — enter an explicit refund amount above.
                </span>
              )}
            {preview.cappedByRemaining && remainingRefundableMinor > 0 && (
              <span className="hint">
                Capped at remaining refundable amount ({formatMinor(remainingRefundableMinor, currency)}) because of discount/prior refunds.
              </span>
            )}
            <span className="hint">
              Auto-calculated from selected items plus proportional tax, tip &amp; discounts; editable if a return fee was deducted.
            </span>
          </div>
        </div>
      )}

      {mode === 'full' && (
        <div className="split-summary-box">
          Reverses 100% of this expense ({formatMinor(expense.amount_minor, currency)}) using its exact original splits.
        </div>
      )}

      {mode === 'proportional' && (
        <div className="field">
          <label htmlFor="refund-prop-amount">Refund Amount ({symbol})</label>
          <input
            id="refund-prop-amount"
            type="number"
            inputMode={amountInputMode}
            step={amountStep}
            min={amountStep}
            placeholder={amountPlaceholder}
            className="input mono tabular"
            required={remainingRefundableMinor > 0}
            data-initial-focus="true"
            aria-invalid="false"
            data-error="refund-prop-amount-err"
            value={amountDollars}
            onChange={(e) => setAmountDollars(e.target.value)}
          />
          <div id="refund-prop-amount-err" className="error-msg">
            Enter a refund amount greater than {zeroStr}.
          </div>
          <span className="hint">
            Scales strictly in proportion to the original expense split ratio.
            {remainingRefundableMinor < expense.amount_minor
              ? ` Remaining refundable: ${formatMinor(remainingRefundableMinor, currency)}.`
              : ''}
          </span>
        </div>
      )}

      {mode === 'custom' && (
        <div className="stack-sm">
          <div className="field">
            <label htmlFor="refund-custom-amount">Total Refund Amount ({symbol})</label>
            <input
              id="refund-custom-amount"
              type="number"
              inputMode={amountInputMode}
              step={amountStep}
              min={amountStep}
              placeholder={amountPlaceholder}
              className="input mono tabular"
              required={remainingRefundableMinor > 0}
              data-initial-focus="true"
              aria-invalid="false"
              data-error="refund-custom-amount-err"
              value={amountDollars}
              onChange={(e) => setAmountDollars(e.target.value)}
            />
            <div id="refund-custom-amount-err" className="error-msg">
              Enter a refund amount greater than {zeroStr}.
            </div>
            {remainingRefundableMinor < expense.amount_minor && (
              <span className="hint">
                Remaining refundable: {formatMinor(remainingRefundableMinor, currency)}.
              </span>
            )}
          </div>
          <div className="split-grid">
            {members.map((m) => (
              <div key={m.id} className="split-member-row">
                <label htmlFor={`refund-custom-${m.id}`}>
                  {m.name} credit ({symbol})
                </label>
                <input
                  id={`refund-custom-${m.id}`}
                  type="number"
                  inputMode={amountInputMode}
                  step={amountStep}
                  min="0"
                  className="input input-compact mono tabular"
                  style={{ inlineSize: '6.5rem' }}
                  aria-invalid="false"
                  value={customCredits[m.id] ?? amountPlaceholder}
                  onChange={(e) =>
                    setCustomCredits((prev) => ({
                      ...prev,
                      [m.id]: e.target.value,
                    }))
                  }
                />
              </div>
            ))}
          </div>
        </div>
      )}

      <div
        className={`preview-box ${
          preview.error
            ? ''
            : status === 'pending'
              ? 'preview-box-warn'
              : 'preview-box-ok'
        }`}
      >
        <div className="flex-between">
          <strong>
            Live Credit Breakdown · Received by {memberNames[receivedBy] ?? 'Member'}
          </strong>
          {preview.amountMinor > 0 && (
            <strong className="mono tabular">
              -{formatMinor(preview.amountMinor, currency)}
            </strong>
          )}
        </div>
        {preview.error ? (
          <span className="muted">{preview.error}</span>
        ) : (
          <div className="refund-preview-rows">
            {members.map((m) => {
              const credit = preview.creditedByUser[m.id] ?? 0;
              const delta = refundNetDeltaForUser(
                preview.creditedByUser,
                receivedBy,
                preview.amountMinor,
                m.id,
                status,
              );
              return (
                <div key={m.id} className="refund-preview-row tabular">
                  <span>
                    {m.name}
                    {m.id === currentUserId ? ' (You)' : ''} credited{' '}
                    <strong className="mono">{formatMinor(credit, currency)}</strong>
                  </span>
                  <span
                    className={`mono ${
                      delta > 0 ? 'tone-pos' : delta < 0 ? 'tone-neg' : 'muted'
                    }`}
                  >
                    {status === 'pending'
                      ? `${zeroStr} (pending)`
                      : `Net ${formatSignedMinor(delta, currency)}`}
                  </span>
                </div>
              );
            })}
          </div>
        )}
      </div>

      <div className="form-row-2">
        <div className="field">
          <label htmlFor="refund-received-by">Received by</label>
          <select
            id="refund-received-by"
            className="input"
            aria-invalid="false"
            value={receivedBy}
            onChange={(e) => setReceivedBy(e.target.value)}
          >
            {members.map((m) => (
              <option key={m.id} value={m.id}>
                {m.name}
                {m.id === currentUserId ? ' (You)' : ''}
                {m.id === expense.paid_by_user_id ? ' · Original payer' : ''}
              </option>
            ))}
          </select>
        </div>

        <div className="field">
          <label htmlFor="refund-date">Refund Date</label>
          <input
            id="refund-date"
            type="date"
            className="input"
            required
            data-initial-focus={mode === 'full' ? 'true' : undefined}
            aria-invalid="false"
            data-error="refund-date-err"
            value={refundDate}
            onChange={(e) => setRefundDate(e.target.value)}
          />
          <div id="refund-date-err" className="error-msg">
            Please choose a valid refund date.
          </div>
        </div>
      </div>

      <div className="field">
        <span className="field-label-text">Refund Status</span>
        <div className="split-mode-row" role="group" aria-label="Refund status">
          <button
            type="button"
            className="chip"
            aria-pressed={status === 'confirmed'}
            onClick={() => setStatus('confirmed')}
          >
            Confirmed
          </button>
          <button
            type="button"
            className="chip"
            aria-pressed={status === 'pending'}
            onClick={() => setStatus('pending')}
          >
            Pending credit
          </button>
        </div>
        <span className="hint">
          {status === 'confirmed'
            ? 'Applies immediately to open balances and subtracts from monthly Net Spend.'
            : `Contributes ${zeroStr} and stays open across settlement lines until confirmed.`}
        </span>
      </div>

      <div className="form-row-2">
        <div className="field">
          <label htmlFor="refund-desc">Description (optional)</label>
          <input
            id="refund-desc"
            type="text"
            className="input"
            placeholder="Auto-generated if left blank"
            maxLength={200}
            aria-invalid="false"
            value={description}
            onChange={(e) => setDescription(e.target.value)}
          />
        </div>

        <div className="field">
          <label htmlFor="refund-note">Note (optional)</label>
          <input
            id="refund-note"
            type="text"
            className="input"
            placeholder="Return reason or restocking fee…"
            maxLength={500}
            aria-invalid="false"
            value={note}
            onChange={(e) => setNote(e.target.value)}
          />
        </div>
      </div>

      <div className="form-actions">
        <button type="button" className="btn" disabled={submitting} onClick={onCancel}>
          Cancel
        </button>
        <button
          type="submit"
          className="btn btn-primary"
          disabled={submitting}
        >
          {submitting
            ? 'Saving…'
            : status === 'pending'
              ? 'Save Pending Refund'
              : 'Add Refund'}
        </button>
      </div>
    </form>
  );
}
