import {
  type ExpenseDetailDTO,
  type GroupMemberDTO,
  type RecurringRuleDTO,
} from '../../api/client';
import { resolveItemIcon } from '../../lib/categories';
import { formatDateWithYear } from '../../lib/dates';
import { formatExpenseTitle, splitExpenseDisplay } from '../../lib/expenseLabel';
import {
  formatForeignBadge,
  formatFxRateSummary,
  formatMinor,
  type SupportedCurrency,
} from '../../lib/money';
import { UserAvatar } from '../ui/UserAvatar';
import { formatExpenseSettlementStatus } from './itemDetailHelpers';

interface ItemDetailHeaderProps {
  detail: ExpenseDetailDTO;
  groupCurrency: SupportedCurrency;
  members: GroupMemberDTO[];
  groupCategoryIcons?: Record<string, string>;
  recurringRules: RecurringRuleDTO[];
  currentUserId: string;
  isDeleted: boolean;
  isEditing: boolean;
  isFullyRefunded: boolean;
  convertedRefundId: string;
  metadataEntries: [string, string][];
  linkedRuleId: string;
  linkedRuleTitle: string;
  recurringPickerOpen: boolean;
  selectedRuleId: string;
  mutatingRecurringLink: boolean;
  mutatingDelete: boolean;
  offline: boolean;
  onOpenRecurring?: (ruleId: string) => void;
  onOpenRecurringPicker: (initialRuleId: string) => void;
  onCloseRecurringPicker: () => void;
  onSelectedRuleIdChange: (ruleId: string) => void;
  onLinkRule: () => void;
  onRequestUnlinkRule: () => void;
  onOpenCreateRecurring: () => void;
  onOpenConvertToRefund: () => void;
  onOpenAddRefund: () => void;
  onDuplicate?: (expense: ExpenseDetailDTO) => void;
  onStartEdit: () => void;
  onDeleteOrRestore: () => void;
  onRequestDeleteExpense: () => void;
}

export function ItemDetailHeader({
  detail,
  groupCurrency,
  members,
  groupCategoryIcons,
  recurringRules,
  currentUserId,
  isDeleted,
  isEditing,
  isFullyRefunded,
  convertedRefundId,
  metadataEntries,
  linkedRuleId,
  linkedRuleTitle,
  recurringPickerOpen,
  selectedRuleId,
  mutatingRecurringLink,
  mutatingDelete,
  offline,
  onOpenRecurring,
  onOpenRecurringPicker,
  onCloseRecurringPicker,
  onSelectedRuleIdChange,
  onLinkRule,
  onRequestUnlinkRule,
  onOpenCreateRecurring,
  onOpenConvertToRefund,
  onOpenAddRefund,
  onDuplicate,
  onStartEdit,
  onDeleteOrRestore,
  onRequestDeleteExpense,
}: ItemDetailHeaderProps) {
  const fxBadge = formatForeignBadge(
    detail.original_amount_minor,
    detail.original_currency,
    detail.amount_minor,
    groupCurrency,
  );
  const fxSummary = formatFxRateSummary(
    detail.original_currency,
    groupCurrency,
    detail.fx_rate,
    detail.fx_rate_date,
    detail.fx_source,
  );

  return (
    <header className="detail-header">
      <div style={{ minInlineSize: 0, flex: '1 1 16rem' }}>
        {(() => {
          const titleParts = splitExpenseDisplay(detail.payee, detail.description);
          return (
            <>
              {titleParts.secondary && (
                <div className="detail-payee">{titleParts.secondary}</div>
              )}
              <div className="flex-wrap">
                <h2 className="detail-title">
                  <span aria-hidden="true">
                    {resolveItemIcon(detail.icon, detail.category, groupCategoryIcons)}
                  </span>{' '}
                  {titleParts.primary}
                </h2>
                {isDeleted && <span className="badge badge-danger">Deleted</span>}
                {detail.split_mode === 'personal' && (
                  <span className="badge">Personal</span>
                )}
                {detail.category_breakdown && detail.category_breakdown.length > 1 ? (
                  detail.category_breakdown.map((sl) => (
                    <span
                      key={sl.category}
                      className="badge badge-category tabular"
                    >
                      {resolveItemIcon('', sl.category, groupCategoryIcons)} {sl.category}{' '}
                      {formatMinor(sl.amount_minor, detail.currency || groupCurrency)}
                    </span>
                  ))
                ) : detail.category ? (
                  <span className="badge badge-category">{detail.category}</span>
                ) : null}
                {detail.tags.map((t) => (
                  <span key={t} className="badge">
                    #{t}
                  </span>
                ))}
              </div>
            </>
          );
        })()}
        <p className="card-meta" style={{ margin: '0.35rem 0 0' }}>
          {formatDateWithYear(detail.expense_date)} ·{' '}
          <span className="avatar-inline-meta">
            <UserAvatar
              size="sm"
              user={
                members.find((m) => m.id === detail.paid_by_user_id) ?? {
                  id: detail.paid_by_user_id,
                  name: detail.paid_by_name || 'Member',
                }
              }
            />
            <span>
              {detail.paid_by_user_id === currentUserId
                ? 'You paid'
                : `${detail.paid_by_name} paid`}
            </span>
          </span>{' '}
          · {detail.split_mode === 'personal' ? 'Personal · No balance impact' : detail.split_mode}
          {formatExpenseSettlementStatus(detail)}
        </p>
        {metadataEntries.length > 0 && (
          <dl className="metadata-list" aria-label="Expense metadata">
            {metadataEntries
              .slice()
              .sort(([a], [b]) => a.localeCompare(b))
              .map(([k, v]) => (
                <div key={k} className="metadata-pill">
                  <dt className="metadata-pill-key mono">{k}</dt>
                  <dd className="metadata-pill-val">{v}</dd>
                </div>
              ))}
          </dl>
        )}
        {(Boolean(linkedRuleId) || !isDeleted) && (
          <div className="item-recurring-bar">
            {linkedRuleId && !recurringPickerOpen ? (
              <>
                {onOpenRecurring ? (
                  <button
                    type="button"
                    className="chip item-recurring-pill"
                    onClick={() => onOpenRecurring(linkedRuleId)}
                  >
                    <span aria-hidden="true">🔁</span> Recurring: {linkedRuleTitle}
                  </button>
                ) : (
                  <span className="badge badge-accent">
                    <span aria-hidden="true">🔁</span> Recurring: {linkedRuleTitle}
                  </span>
                )}
                {!isDeleted && recurringRules.length > 0 && (
                  <button
                    type="button"
                    className="btn btn-ghost btn-sm"
                    disabled={offline || mutatingRecurringLink}
                    title={offline ? 'Requires an internet connection' : undefined}
                    onClick={() => onOpenRecurringPicker(linkedRuleId)}
                  >
                    Change
                  </button>
                )}
                {!isDeleted && (
                  <button
                    type="button"
                    className="btn btn-ghost btn-sm"
                    disabled={offline || mutatingRecurringLink}
                    title={offline ? 'Requires an internet connection' : undefined}
                    onClick={onRequestUnlinkRule}
                  >
                    {mutatingRecurringLink ? 'Unlinking…' : 'Unlink'}
                  </button>
                )}
                {!isDeleted && detail.refunds.length === 0 && (
                  <button
                    type="button"
                    className="btn btn-ghost btn-sm"
                    disabled={offline}
                    title={offline ? 'Requires an internet connection' : undefined}
                    onClick={onOpenConvertToRefund}
                  >
                    <span aria-hidden="true">↩</span> Convert to refund
                  </button>
                )}
              </>
            ) : !linkedRuleId && !recurringPickerOpen ? (
                <>
                  {recurringRules.length > 0 && (
                    <button
                      type="button"
                      className="btn btn-ghost btn-sm"
                      disabled={offline}
                      title={offline ? 'Requires an internet connection' : undefined}
                      onClick={() => onOpenRecurringPicker(recurringRules[0]?.id ?? '')}
                    >
                      <span aria-hidden="true">🔁</span> Link to recurring bill
                    </button>
                  )}
                  <button
                    type="button"
                    className="btn btn-ghost btn-sm"
                    disabled={offline}
                    title={offline ? 'Requires an internet connection' : undefined}
                    onClick={onOpenCreateRecurring}
                  >
                    <span aria-hidden="true">🔁</span> Make recurring
                  </button>
                  {detail.refunds.length === 0 && (
                    <button
                      type="button"
                      className="btn btn-ghost btn-sm"
                      disabled={offline}
                      title={offline ? 'Requires an internet connection' : undefined}
                      onClick={onOpenConvertToRefund}
                    >
                      <span aria-hidden="true">↩</span> Convert to refund
                    </button>
                  )}
                </>
              ) : (
                <div className="item-recurring-picker">
                  <label htmlFor="item-recurring-select" className="visually-hidden">
                    Select recurring bill
                  </label>
                  <select
                    id="item-recurring-select"
                    className="input input-compact"
                    disabled={offline}
                    value={selectedRuleId || recurringRules[0]?.id || ''}
                    onChange={(e) => onSelectedRuleIdChange(e.target.value)}
                  >
                    {recurringRules.map((r) => (
                      <option key={r.id} value={r.id}>
                        {formatExpenseTitle(r.payee, r.description)} ({formatMinor(r.amount_minor, groupCurrency)})
                        {!r.active ? ' [Stopped]' : ''}
                      </option>
                    ))}
                  </select>
                  <button
                    type="button"
                    className="btn btn-primary btn-sm"
                    disabled={offline || mutatingRecurringLink}
                    title={offline ? 'Requires an internet connection' : undefined}
                    onClick={onLinkRule}
                  >
                    {mutatingRecurringLink ? 'Linking…' : 'Link'}
                  </button>
                  <button
                    type="button"
                    className="btn btn-sm"
                    disabled={mutatingRecurringLink}
                    onClick={onCloseRecurringPicker}
                  >
                    Cancel
                  </button>
                </div>
              )}
            </div>
        )}
      </div>

      <div className="detail-amount-block">
        <div className="detail-total tabular">
          {formatMinor(detail.amount_minor, groupCurrency)}
        </div>
        {fxBadge && (
          <div className="detail-fx-meta">
            <span className="badge badge-fx tabular">{fxBadge}</span>
            {fxSummary && <span className="card-meta mono">{fxSummary}</span>}
          </div>
        )}
        <div className="card-meta tabular">
          {detail.splits
            .map((s) => `${s.user_name} ${formatMinor(s.owed_minor, groupCurrency)}`)
            .join(' · ')}
        </div>
        {detail.latest_snapshot && (
          <div className="card-meta tabular">
            Settled baseline: {formatMinor(detail.latest_snapshot.total_minor, groupCurrency)}
          </div>
        )}

        {!isEditing && !(isDeleted && convertedRefundId) && (
          <div className="detail-actions">
            {!isDeleted && !isFullyRefunded && (
              <button
                type="button"
                className="btn btn-sm"
                disabled={offline}
                title={offline ? 'Requires an internet connection' : undefined}
                onClick={onOpenAddRefund}
              >
                Add Refund
              </button>
            )}
            {!isDeleted && onDuplicate && (
              <button
                type="button"
                className="btn btn-sm"
                onClick={() => onDuplicate(detail)}
              >
                Duplicate
              </button>
            )}
            {!isDeleted && (
              <button
                type="button"
                className="btn btn-sm"
                disabled={offline}
                title={offline ? 'Requires an internet connection' : undefined}
                onClick={onStartEdit}
              >
                Edit
              </button>
            )}
            <button
              type="button"
              className={`btn btn-sm ${isDeleted ? 'btn-primary' : 'btn-danger'}`}
              disabled={offline || mutatingDelete}
              title={offline ? 'Requires an internet connection' : undefined}
              onClick={() => {
                if (isDeleted) {
                  onDeleteOrRestore();
                } else {
                  onRequestDeleteExpense();
                }
              }}
            >
              {mutatingDelete
                ? 'Working…'
                : isDeleted
                  ? 'Restore'
                  : 'Delete'}
            </button>
          </div>
        )}
      </div>
    </header>
  );
}
