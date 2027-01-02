import { useId, useMemo, useRef, useState, type FormEvent } from 'react';
import type { RecurringRuleDTO } from '../../api/client';
import { formatDateWithYear, todayPlainDate } from '../../lib/dates';
import { formatExpenseTitle } from '../../lib/expenseLabel';
import {
  currencyExponent,
  currencyInputMode,
  currencyInputPlaceholder,
  currencySymbol,
  formatMinor,
  minorToInputValue,
  normalizeCurrency,
  parseDecimalToMinor,
  type SupportedCurrency,
} from '../../lib/money';
import {
  computeDefaultResumeDate,
  formatFrequencyAdjective,
  formatFrequencyRepeatDetail,
  formatFrequencyWeekdayLabel,
  isDayOfMonthAnchored,
} from '../../lib/recurring';
import { ModalDialog } from '../ui/ModalDialog';
import { hasTooManyDecimals } from './recurringDetailHelpers';

export interface ResumeRecurringPayload {
  next_run_date: string;
  day_of_month?: number;
  amount_minor?: number;
}

interface ResumeRecurringDialogProps {
  open: boolean;
  rule: RecurringRuleDTO | null;
  currency: string;
  busy: boolean;
  error: string;
  offline: boolean;
  onCancel: () => void;
  onConfirm: (payload: ResumeRecurringPayload) => void;
}

function dayFromISODate(isoDate: string): number {
  const match = /^\d{4}-\d{2}-(\d{2})$/.exec(isoDate.trim());
  if (!match) {
    return 1;
  }
  const n = Number(match[1]);
  return Number.isInteger(n) && n >= 1 && n <= 31 ? n : 1;
}

export function ResumeRecurringDialog({
  open,
  rule,
  currency,
  busy,
  error,
  offline,
  onCancel,
  onConfirm,
}: ResumeRecurringDialogProps) {
  const normalizedCurrency = normalizeCurrency(currency);
  const title = rule
    ? `Resume ${formatFrequencyAdjective(rule.frequency, rule.interval_count, rule.interval_unit)} bill?`
    : 'Resume recurring bill?';
  const subtitle = rule
    ? `${formatExpenseTitle(rule.payee, rule.description)} · Was scheduled for ${formatDateWithYear(rule.next_run_date)}`
    : undefined;

  return (
    <ModalDialog
      open={open && rule !== null}
      disableClose={busy}
      onClose={() => {
        if (!busy) {
          onCancel();
        }
      }}
      title={title}
      subtitle={subtitle}
    >
      {rule && (
        <ResumeRecurringForm
          key={`${rule.id}:${rule.updated_at}`}
          rule={rule}
          currency={normalizedCurrency}
          busy={busy}
          error={error}
          offline={offline}
          onCancel={onCancel}
          onConfirm={onConfirm}
        />
      )}
    </ModalDialog>
  );
}

function ResumeRecurringForm({
  rule,
  currency,
  busy,
  error,
  offline,
  onCancel,
  onConfirm,
}: {
  rule: RecurringRuleDTO;
  currency: SupportedCurrency;
  busy: boolean;
  error: string;
  offline: boolean;
  onCancel: () => void;
  onConfirm: (payload: ResumeRecurringPayload) => void;
}) {
  const dateId = useId();
  const dateHintId = useId();
  const dateErrId = useId();
  const amountId = useId();
  const amountHintId = useId();
  const amountErrId = useId();
  const dateInputRef = useRef<HTMLInputElement>(null);
  const amountInputRef = useRef<HTMLInputElement>(null);

  const defaultNextRunDate = useMemo(
    () =>
      computeDefaultResumeDate(
        rule.next_run_date,
        rule.day_of_month,
        rule.frequency,
        todayPlainDate(),
        rule.interval_count,
        rule.interval_unit,
      ),
    [
      rule.next_run_date,
      rule.day_of_month,
      rule.frequency,
      rule.interval_count,
      rule.interval_unit,
    ],
  );
  const isExactSplit = rule.split_mode === 'exact';
  const anchored = isDayOfMonthAnchored(rule.frequency, rule.interval_unit, rule.interval_count);
  const symbol = currencySymbol(currency);
  const zeroStr = formatMinor(0, currency);

  const [nextRunDate, setNextRunDate] = useState(defaultNextRunDate);
  const [amountInput, setAmountInput] = useState(() =>
    minorToInputValue(rule.amount_minor, currency),
  );
  const [dateError, setDateError] = useState('');
  const [amountError, setAmountError] = useState('');

  const linkedText =
    rule.instance_count === 1
      ? 'Keeps 1 linked expense on this same schedule.'
      : rule.instance_count > 1
        ? `Keeps all ${rule.instance_count} linked expenses on this same schedule.`
        : 'No linked expenses yet — future confirmations will appear on this schedule.';

  const trimmedDateInput = nextRunDate.trim();
  const hasValidDate = /^\d{4}-\d{2}-\d{2}$/.test(trimmedDateInput);
  const rawAnchorDay =
    trimmedDateInput === defaultNextRunDate ? rule.day_of_month : dayFromISODate(trimmedDateInput);
  const effectiveAnchorDay = rawAnchorDay >= 1 && rawAnchorDay <= 31 ? rawAnchorDay : null;
  const weekdayLabel = formatFrequencyWeekdayLabel(
    rule.frequency,
    trimmedDateInput,
    rule.interval_count,
    rule.interval_unit,
  );
  const scheduleHint = anchored
    ? hasValidDate && effectiveAnchorDay !== null
      ? `${formatFrequencyRepeatDetail(rule.frequency, effectiveAnchorDay, trimmedDateInput, rule.interval_count, rule.interval_unit)} · ${zeroStr} balance impact until confirmed.`
      : 'Choose the next due date to continue this schedule.'
    : weekdayLabel
      ? `${weekdayLabel} · ${zeroStr} balance impact until confirmed.`
      : 'Choose the next due date to continue this schedule.';

  const handleSubmit = (e: FormEvent) => {
    e.preventDefault();
    if (busy || offline) {
      return;
    }

    const trimmedDate = nextRunDate.trim();
    if (!/^\d{4}-\d{2}-\d{2}$/.test(trimmedDate)) {
      setDateError('Enter a valid next due date (YYYY-MM-DD).');
      dateInputRef.current?.focus();
      return;
    }
    setDateError('');

    const payload: ResumeRecurringPayload = {
      next_run_date: trimmedDate,
    };

    if (anchored) {
      if (trimmedDate === defaultNextRunDate && rule.day_of_month >= 1 && rule.day_of_month <= 31) {
        // Preserve original anchor day (e.g. 31st) even if the default upcoming date was clamped (e.g. Feb 28).
        payload.day_of_month = rule.day_of_month;
      } else {
        payload.day_of_month = dayFromISODate(trimmedDate);
      }
    }

    if (!isExactSplit) {
      const maxDecimals = currencyExponent(currency);
      const cleanedAmount = amountInput.trim().replace(/^[¥￥$]\s*/, '');
      const dotCount = (cleanedAmount.match(/\./g) ?? []).length;
      if (hasTooManyDecimals(amountInput, currency)) {
        setAmountError(
          maxDecimals === 0
            ? `Enter a whole ${currency} amount (no decimals).`
            : `Enter at most ${maxDecimals} decimal places.`,
        );
        amountInputRef.current?.focus();
        return;
      }
      if (dotCount > 1) {
        setAmountError('Enter a valid amount with at most one decimal point.');
        amountInputRef.current?.focus();
        return;
      }
      const parsedAmount = parseDecimalToMinor(amountInput, currency);
      if (parsedAmount === null || parsedAmount <= 0) {
        setAmountError(`Enter an expected amount greater than ${zeroStr}.`);
        amountInputRef.current?.focus();
        return;
      }
      setAmountError('');
      if (parsedAmount !== rule.amount_minor) {
        payload.amount_minor = parsedAmount;
      }
    }

    onConfirm(payload);
  };

  return (
    <form className="form-stack" noValidate onSubmit={handleSubmit}>
      {offline && (
        <div className="alert alert-warn" role="status" aria-live="polite">
          Offline — reconnect to resume recurring bills.
        </div>
      )}

      {error && (
        <div className="alert alert-danger" role="alert">
          {error}
        </div>
      )}

      <p className="hint" style={{ margin: 0, fontSize: '0.88rem', color: 'var(--color-text)' }}>
        {linkedText}
      </p>

      <div className="field">
        <label htmlFor={dateId}>Next due date</label>
        <input
          ref={dateInputRef}
          id={dateId}
          type="date"
          className="input mono"
          required
          data-initial-focus="true"
          disabled={busy || offline}
          aria-invalid={dateError ? 'true' : undefined}
          aria-describedby={dateError ? `${dateErrId} ${dateHintId}` : dateHintId}
          value={nextRunDate}
          onChange={(e) => {
            setNextRunDate(e.target.value);
            if (dateError) {
              setDateError('');
            }
          }}
        />
        {dateError && (
          <div id={dateErrId} className="error-msg error-msg-shown" role="alert">
            {dateError}
          </div>
        )}
        <p id={dateHintId} className="hint" style={{ margin: 0 }}>
          {scheduleHint}
        </p>
      </div>

      <div className="field">
        <label htmlFor={amountId}>Expected amount ({symbol})</label>
        <input
          ref={amountInputRef}
          id={amountId}
          type="text"
          inputMode={currencyInputMode(currency)}
          placeholder={currencyInputPlaceholder(currency)}
          className="input mono tabular"
          required={!isExactSplit}
          disabled={busy || offline || isExactSplit}
          aria-invalid={amountError ? 'true' : undefined}
          aria-describedby={amountError ? `${amountErrId} ${amountHintId}` : amountHintId}
          value={amountInput}
          onChange={(e) => {
            setAmountInput(e.target.value);
            if (amountError) {
              setAmountError('');
            }
          }}
        />
        {amountError && (
          <div id={amountErrId} className="error-msg error-msg-shown" role="alert">
            {amountError}
          </div>
        )}
        <p id={amountHintId} className="hint" style={{ margin: 0 }}>
          {isExactSplit
            ? 'Exact split amounts must stay unchanged when resuming. Resume first, then update exact shares via Edit Rule.'
            : 'Applies only to future occurrences — linked history stays untouched.'}
        </p>
      </div>

      <div className="form-actions">
        <button type="button" className="btn" disabled={busy} onClick={onCancel}>
          Cancel
        </button>
        <button
          type="submit"
          className="btn btn-primary"
          disabled={busy || offline}
          title={offline ? 'Requires an internet connection' : undefined}
        >
          {busy ? 'Resuming…' : 'Resume repeating'}
        </button>
      </div>
    </form>
  );
}
