import type {
  ActivityLogDTO,
  GroupMemberDTO,
  SettlementDTO,
} from '../../api/client';
import {
  buildExpenseDiffLines,
  partitionExpenseDiffLines,
} from '../../lib/expenseDiff';
import {
  actionBadgeClass,
  formatActivityAgentLabel,
  formatActivityGroupSummary,
  type ActivityFeedGroupEntry,
} from '../../lib/activityGrouping';
import { DateBadge } from '../ui/DateBadge';
import { UserAvatar } from '../ui/UserAvatar';
import { parseJsonRecord, type CheckpointItem } from './activityFormatters';
import {
  extractParentExpenseId,
  isImportBatchActivity,
  isRefundActivity,
} from './activityParsers';
import { ActivityDetailPanel, renderDiffLineItem } from './ActivityDetailPanel';

interface ActivityRowProps {
  activity: ActivityLogDTO;
  isNested?: boolean;
  groupId: string;
  groupCurrency: string;
  memberNames: Map<string, string>;
  membersById: Map<string, GroupMemberDTO>;
  totalMemberCount: number;
  settlementsById: Map<string, SettlementDTO>;
  checkpointsBySettlementId: Map<string, CheckpointItem[]>;
  restoringIds: Set<string>;
  expandedIds: Set<string>;
  showAllChangesIds: Set<string>;
  offline: boolean;
  onRestoreClick: (activity: ActivityLogDTO) => Promise<void>;
  onToggleExpanded: (id: string) => void;
  onToggleShowAllChanges: (id: string) => void;
  onOpenExpense: (expenseId: string) => void;
  onOpenSettlement: (checkpointId: string) => void;
  onViewLedger: () => void;
  onViewRecurring: () => void;
  onOpenRecurring?: (ruleId: string) => void;
}

export function ActivityRow({
  activity: a,
  isNested = false,
  groupId,
  groupCurrency,
  memberNames,
  membersById,
  totalMemberCount,
  settlementsById,
  checkpointsBySettlementId,
  restoringIds,
  expandedIds,
  showAllChangesIds,
  offline,
  onRestoreClick,
  onToggleExpanded,
  onToggleShowAllChanges,
  onOpenExpense,
  onOpenSettlement,
  onViewLedger,
  onViewRecurring,
  onOpenRecurring,
}: ActivityRowProps) {
  const badgeClass = actionBadgeClass(a.action);
  const isRestoring = restoringIds.has(a.id);
  const isExpanded = expandedIds.has(a.id);
  const panelId = `activity-details-${a.id}`;
  const isRefund = isRefundActivity(a);
  const isBulkEdited = a.entity_type === 'expense' && a.action === 'bulk_edited';
  const isExpense = a.entity_type === 'expense' && !isRefund && !isBulkEdited;
  const isExpenseEdited = isExpense && a.action === 'edited';
  const isImportBatch = isImportBatchActivity(a);
  const hasAuditJson = Boolean(
    (a.before_json && a.before_json.trim()) ||
      (a.after_json && a.after_json.trim()),
  );
  const inlineDiffLines = isExpenseEdited
    ? buildExpenseDiffLines(a.before_json, a.after_json, {
        members: memberNames,
        groupCurrency,
        headline: a.summary,
      })
    : [];
  const inlineDiffPartition =
    inlineDiffLines.length > 0 ? partitionExpenseDiffLines(inlineDiffLines) : null;
  const showAllChanges = showAllChangesIds.has(a.id);
  const diffMoreId = `activity-diff-more-${a.id}`;
  const refundParentId = isRefund
    ? extractParentExpenseId(
        a,
        parseJsonRecord(a.before_json),
        parseJsonRecord(a.after_json),
      )
    : null;
  const agentLabel = formatActivityAgentLabel(a);
  const rowLeadContent = (
    <span className="activity-lead">
      <DateBadge date={a.created_at} />
      <span className="activity-main">
        <span className="flex-wrap">
          <span className={`badge ${badgeClass}`}>
            {a.action.replaceAll('_', ' ')}
          </span>
          <span className="activity-summary">{a.summary}</span>
        </span>
        <span className="activity-meta">
          by{' '}
          <span className="avatar-inline-meta">
            <UserAvatar
              size="sm"
              user={
                membersById.get(a.actor_user_id) ?? {
                  id: a.actor_user_id,
                  name: a.actor_name || 'Member',
                }
              }
            />
            <span>{a.actor_name || 'Member'}</span>
          </span>
          {agentLabel && (
            <span
              className="badge activity-agent-badge"
              title={agentLabel}
            >
              {agentLabel}
            </span>
          )}
        </span>
      </span>
    </span>
  );

  return (
    <article className={`activity-row${isNested ? ' activity-row-nested' : ''}`}>
      {isImportBatch ? (
        <button
          type="button"
          className="activity-top activity-batch-toggle"
          aria-expanded={isExpanded}
          aria-controls={panelId}
          aria-label={`${isExpanded ? 'Hide' : 'View'} details for ${a.summary}`}
          onClick={() => onToggleExpanded(a.id)}
        >
          {rowLeadContent}
          <span className="btn btn-sm" aria-hidden="true">
            {isExpanded ? 'Hide' : 'Details'}
          </span>
        </button>
      ) : (
        <div className="activity-top">
          {rowLeadContent}
          <div className="activity-actions">
            {a.can_restore && (
              <button
                type="button"
                className="btn btn-primary btn-sm"
                aria-label={`Undo ${a.summary}`}
                disabled={offline || isRestoring}
                title={offline ? 'Requires an internet connection' : undefined}
                onClick={() => void onRestoreClick(a)}
              >
                {isRestoring ? 'Restoring…' : 'Undo'}
              </button>
            )}
            {isExpense && (
              <>
                <button
                  type="button"
                  className="btn btn-sm"
                  aria-label={`View expense for ${a.summary}`}
                  onClick={() => onOpenExpense(a.entity_id)}
                >
                  View
                </button>
                {hasAuditJson && (
                  <button
                    type="button"
                    className="btn btn-ghost btn-sm"
                    aria-expanded={isExpanded}
                    aria-controls={panelId}
                    aria-label={`Details for ${a.summary}`}
                    onClick={() => onToggleExpanded(a.id)}
                  >
                    {isExpanded ? 'Hide' : 'Details'}
                  </button>
                )}
              </>
            )}
            {isRefund && (
              <>
                {refundParentId && (
                  <button
                    type="button"
                    className="btn btn-sm"
                    aria-label={`View Expense for ${a.summary}`}
                    onClick={() => onOpenExpense(refundParentId)}
                  >
                    View Expense
                  </button>
                )}
                <button
                  type="button"
                  className="btn btn-ghost btn-sm"
                  aria-expanded={isExpanded}
                  aria-controls={panelId}
                  aria-label={`Details for ${a.summary}`}
                  onClick={() => onToggleExpanded(a.id)}
                >
                  {isExpanded ? 'Hide' : 'Details'}
                </button>
              </>
            )}
            {!isExpense && !isRefund && (
              <button
                type="button"
                className="btn btn-sm"
                aria-expanded={isExpanded}
                aria-controls={panelId}
                aria-label={`View details for ${a.summary}`}
                onClick={() => onToggleExpanded(a.id)}
              >
                {isExpanded ? 'Hide' : 'View'}
              </button>
            )}
          </div>
        </div>
      )}
      {!isExpanded && inlineDiffPartition && (
        <div className="activity-inline-diffs">
          <ul id={diffMoreId} className="edit-diff-list">
            {inlineDiffPartition.visible.map(renderDiffLineItem)}
            {showAllChanges &&
              inlineDiffPartition.hidden.map(renderDiffLineItem)}
          </ul>
          {inlineDiffPartition.hidden.length > 0 && (
            <button
              type="button"
              className="edit-diff-toggle"
              aria-expanded={showAllChanges}
              aria-controls={diffMoreId}
              onClick={() => onToggleShowAllChanges(a.id)}
            >
              {showAllChanges ? (
                <>
                  Hide extra changes <span aria-hidden="true">▴</span>
                </>
              ) : (
                <>
                  Show {inlineDiffPartition.hidden.length} more{' '}
                  {inlineDiffPartition.hidden.length === 1 ? 'change' : 'changes'}{' '}
                  <span aria-hidden="true">▾</span>
                </>
              )}
            </button>
          )}
        </div>
      )}
      {isExpanded && (
        <ActivityDetailPanel
          groupId={groupId}
          activity={a}
          panelId={panelId}
          groupCurrency={groupCurrency}
          memberNames={memberNames}
          totalMemberCount={totalMemberCount}
          settlementsById={settlementsById}
          checkpointsBySettlementId={checkpointsBySettlementId}
          onOpenExpense={onOpenExpense}
          onOpenSettlement={onOpenSettlement}
          onViewLedger={onViewLedger}
          onViewRecurring={onViewRecurring}
          onOpenRecurring={onOpenRecurring}
        />
      )}
    </article>
  );
}

interface ActivityGroupCardProps extends Omit<ActivityRowProps, 'activity' | 'isNested'> {
  entry: ActivityFeedGroupEntry;
  isGroupExpanded: boolean;
  onToggleGroupExpanded: (groupKey: string) => void;
}

export function ActivityGroupCard({
  entry,
  isGroupExpanded,
  onToggleGroupExpanded,
  ...rowProps
}: ActivityGroupCardProps) {
  const groupListId = `activity-group-items-${entry.items[0].id}`;
  const groupSummary = formatActivityGroupSummary(entry);
  const groupAgentLabel = formatActivityAgentLabel(entry);

  return (
    <article
      className="activity-row activity-group-card"
      data-activity-count={entry.count}
    >
      <div className="activity-top">
        <span className="activity-lead">
          <DateBadge date={entry.newest_created_at} rangeStart={entry.oldest_created_at} />
          <span className="activity-main">
            <span className="flex-wrap">
              <span className={`badge ${entry.badge_class}`}>
                {entry.count}× {entry.action_label}
              </span>
              <span className="activity-summary">{groupSummary}</span>
            </span>
            <span className="activity-meta">
              by{' '}
              <span className="avatar-inline-meta">
                <UserAvatar
                  size="sm"
                  user={
                    rowProps.membersById.get(entry.actor_user_id) ?? {
                      id: entry.actor_user_id,
                      name: entry.actor_name,
                    }
                  }
                />
                <span>{entry.actor_name}</span>
              </span>
              {groupAgentLabel && (
                <span
                  className="badge activity-agent-badge"
                  title={groupAgentLabel}
                >
                  {groupAgentLabel}
                </span>
              )}
            </span>
            {entry.shared_highlight && (
              <span className="activity-group-highlight">
                {entry.shared_highlight}
              </span>
            )}
          </span>
        </span>
        <div className="activity-actions">
          <button
            type="button"
            className="btn btn-sm activity-group-toggle"
            aria-expanded={isGroupExpanded}
            aria-controls={groupListId}
            aria-label={`${isGroupExpanded ? 'Hide' : `Show ${entry.count}`} items for ${groupSummary}`}
            onClick={() => onToggleGroupExpanded(entry.key)}
          >
            {isGroupExpanded ? 'Hide items' : `Show ${entry.count} items`}
          </button>
        </div>
      </div>
      {isGroupExpanded && (
        <div
          id={groupListId}
          className="activity-group-children"
          role="list"
          aria-label={`${entry.count} grouped activity items`}
        >
          {entry.items.map((child) => (
            <div key={child.id} className="activity-group-child" role="listitem">
              <ActivityRow {...rowProps} activity={child} isNested />
            </div>
          ))}
        </div>
      )}
    </article>
  );
}
