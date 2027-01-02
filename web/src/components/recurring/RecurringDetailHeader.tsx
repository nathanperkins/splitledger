import { useId, type FormEvent, type RefObject } from 'react';
import type { GroupMemberDTO, RecurringRuleDTO } from '../../api/client';
import { resolveItemIcon } from '../../lib/categories';
import { formatDateWithYear } from '../../lib/dates';
import { formatMinor } from '../../lib/money';
import { formatFrequencyBadge, formatFrequencyRepeatDetail } from '../../lib/recurring';
import { UserAvatar } from '../ui/UserAvatar';
import { summarizeRuleSplit } from './recurringDetailHelpers';

interface RecurringDetailHeaderProps {
  rule: RecurringRuleDTO;
  primary: string;
  secondary: string;
  fullTitle: string;
  members: GroupMemberDTO[];
  memberNames: Map<string, string>;
  groupCategoryIcons?: Record<string, string>;
  currentUserId: string;
  currency: string;
  symbol: string;
  amountStep: string;
  amountInputMode: 'numeric' | 'decimal';
  zeroStr: string;
  offline: boolean;
  busy: boolean;
  isEditing: boolean;
  confirmedRunDate: string | null;
  dueAmountInput: string;
  dueError: string;
  dueInputRef: RefObject<HTMLInputElement | null>;
  onDueAmountChange: (value: string) => void;
  onConfirmDue: (e: FormEvent) => void;
  onOpenEdit: () => void;
  onStopRecurring: (rule: RecurringRuleDTO) => void;
  onResumeRecurring: (rule: RecurringRuleDTO) => void;
  onSkipRecurring: (rule: RecurringRuleDTO) => void;
}

export function RecurringDetailHeader({
  rule,
  primary,
  secondary,
  fullTitle,
  members,
  memberNames,
  groupCategoryIcons,
  currentUserId,
  currency,
  symbol,
  amountStep,
  amountInputMode,
  zeroStr,
  offline,
  busy,
  isEditing,
  confirmedRunDate,
  dueAmountInput,
  dueError,
  dueInputRef,
  onDueAmountChange,
  onConfirmDue,
  onOpenEdit,
  onStopRecurring,
  onResumeRecurring,
  onSkipRecurring,
}: RecurringDetailHeaderProps) {
  const dueAmountId = useId();
  const dueErrId = useId();

  return (
    <>
      <header className="detail-header recurring-detail-header">
        <div className="detail-title-block">
          <h1 id="recurring-detail-title" className="detail-title">
            <span aria-hidden="true">
              {resolveItemIcon(rule.icon, rule.category, groupCategoryIcons)}
            </span>{' '}
            {primary}
          </h1>
          {secondary && <p className="detail-subtitle">{secondary}</p>}
          <div className="card-title-row" style={{ marginTop: '0.35rem' }}>
            <span className={`badge ${rule.active ? 'badge-ok' : 'badge-warn'}`}>
              {rule.active ? 'Active' : 'Stopped'}
            </span>
            {rule.is_due && <span className="badge badge-accent">Due now</span>}
            <span className="badge">
              {formatFrequencyBadge(rule.frequency, rule.interval_count, rule.interval_unit)}
            </span>
            {rule.category && <span className="badge badge-category">{rule.category}</span>}
            {rule.tags.map((t) => (
              <span key={t} className="badge">
                #{t}
              </span>
            ))}
          </div>
          <p className="card-meta" style={{ margin: '0.4rem 0 0' }}>
            {formatFrequencyRepeatDetail(
              rule.frequency,
              rule.day_of_month,
              rule.next_run_date,
              rule.interval_count,
              rule.interval_unit,
            )}{' '}
            · Next due: {formatDateWithYear(rule.next_run_date)} ·{' '}
            <span className="avatar-inline-meta">
              <UserAvatar
                size="sm"
                user={
                  members.find((m) => m.id === rule.paid_by_user_id) ?? {
                    id: rule.paid_by_user_id,
                    name: rule.paid_by_name || 'Member',
                  }
                }
              />
              <span>
                {rule.paid_by_user_id === currentUserId
                  ? 'You pay'
                  : `Paid by ${rule.paid_by_name}`}
              </span>
            </span>
          </p>
          <p className="card-meta" style={{ margin: '0.2rem 0 0' }}>
            {summarizeRuleSplit(rule, memberNames, currency)}
          </p>
        </div>

        <div className="detail-amount-block">
          <div className="detail-total tabular">{formatMinor(rule.amount_minor, currency)}</div>
          <div className="card-meta">Expected per cycle</div>
          {rule.active && !isEditing && (
            <div className="detail-actions">
              <button
                type="button"
                className="btn btn-primary btn-sm"
                disabled={offline || busy}
                title={offline ? 'Requires an internet connection' : undefined}
                onClick={onOpenEdit}
              >
                Edit Rule
              </button>
              <button
                type="button"
                className="btn btn-danger btn-sm"
                disabled={offline || busy}
                title={offline ? 'Requires an internet connection' : undefined}
                onClick={() => onStopRecurring(rule)}
              >
                {busy ? 'Stopping…' : 'Stop repeating'}
              </button>
            </div>
          )}
          {!rule.active && !isEditing && (
            <div className="detail-actions">
              <button
                type="button"
                className="btn btn-primary btn-sm"
                disabled={offline || busy}
                title={offline ? 'Requires an internet connection' : undefined}
                onClick={() => onResumeRecurring(rule)}
              >
                {busy ? 'Resuming…' : 'Resume repeating'}
              </button>
            </div>
          )}
        </div>
      </header>

      {rule.active && rule.is_due && !isEditing && confirmedRunDate !== rule.next_run_date && (
        <form
          className="recurring-due-panel stack-sm"
          aria-label={`Confirm or skip ${fullTitle}`}
          noValidate
          onSubmit={onConfirmDue}
        >
          <div className="recurring-due-header">
            <div>
              <div className="recurring-due-title">
                Occurrence due {formatDateWithYear(rule.next_run_date)}
              </div>
              <div className="card-meta tabular">{zeroStr} impact until confirmed</div>
            </div>
          </div>

          <div className="recurring-due-controls">
            <div className="recurring-due-amount-field">
              <label htmlFor={dueAmountId} className="recurring-due-amount-label">
                Adjust ({symbol})
              </label>
              <div className="recurring-due-amount-control">
                <input
                  ref={dueInputRef}
                  id={dueAmountId}
                  name="amount_dollars"
                  type="number"
                  inputMode={amountInputMode}
                  step={amountStep}
                  min={amountStep}
                  required
                  disabled={offline || busy}
                  aria-invalid={dueError ? 'true' : undefined}
                  aria-describedby={dueError ? dueErrId : undefined}
                  className="input input-compact mono tabular recurring-due-amount-input"
                  value={dueAmountInput}
                  onChange={(e) => onDueAmountChange(e.target.value)}
                />
                {dueError && (
                  <div id={dueErrId} className="error-msg error-msg-shown" role="alert">
                    {dueError}
                  </div>
                )}
              </div>
            </div>

            <div className="recurring-due-actions">
              <button
                type="submit"
                className="btn btn-primary btn-sm"
                disabled={offline || busy}
                title={offline ? 'Requires an internet connection' : undefined}
              >
                {busy ? 'Saving…' : 'Confirm'}
              </button>
              <button
                type="button"
                className="btn btn-sm"
                disabled={offline || busy}
                title={offline ? 'Requires an internet connection' : undefined}
                onClick={() => onSkipRecurring(rule)}
              >
                Skip
              </button>
            </div>
          </div>
        </form>
      )}
    </>
  );
}
