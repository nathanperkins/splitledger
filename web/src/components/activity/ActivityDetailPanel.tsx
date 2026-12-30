import type { ActivityLogDTO, SettlementDTO } from '../../api/client';
import type { ExpenseDiffLine } from '../../lib/expenseDiff';
import type { CheckpointItem } from './activityFormatters';
import { buildActivityDetailModel } from './activityDetailBuilder';
import {
  BulkEditChipsSection,
  BulkEditItemsSection,
  ImportBatchItemsSection,
  RecurringBulkItemsSection,
} from './ActivityBatchSections';

export function renderDiffLineItem(line: ExpenseDiffLine) {
  const showPrefix = line.text.startsWith(`${line.label}: `);
  return (
    <li
      key={line.key}
      className={`edit-diff-item${line.financial ? ' edit-diff-item-financial' : ''}`}
    >
      {showPrefix ? (
        <>
          <span className="edit-diff-label">{line.label}:</span> <span>{line.value}</span>
        </>
      ) : (
        <span>{line.text}</span>
      )}
    </li>
  );
}

export interface ActivityDetailPanelProps {
  groupId: string;
  activity: ActivityLogDTO;
  panelId: string;
  groupCurrency?: string;
  memberNames: Map<string, string>;
  totalMemberCount: number;
  settlementsById: Map<string, SettlementDTO>;
  checkpointsBySettlementId: Map<string, CheckpointItem[]>;
  onOpenExpense: (expenseId: string) => void;
  onOpenSettlement: (checkpointId: string) => void;
  onViewLedger: () => void;
  onViewRecurring: () => void;
  onOpenRecurring?: (ruleId: string) => void;
}

export function ActivityDetailPanel({
  groupId,
  activity,
  panelId,
  groupCurrency = 'USD',
  memberNames,
  totalMemberCount,
  settlementsById,
  checkpointsBySettlementId,
  onOpenExpense,
  onOpenSettlement,
  onViewLedger,
  onViewRecurring,
  onOpenRecurring,
}: ActivityDetailPanelProps) {
  const model = buildActivityDetailModel({
    activity,
    groupCurrency,
    memberNames,
    totalMemberCount,
    settlementsById,
    checkpointsBySettlementId,
  });

  return (
    <div id={panelId} className="activity-detail-panel">
      <div className="activity-detail-heading">{model.heading}</div>

      {model.expenseDiffLines.length > 0 && (
        <ul className="edit-diff-list">{model.expenseDiffLines.map(renderDiffLineItem)}</ul>
      )}

      {model.diffs.length > 0 && (
        <div className="activity-diff-list">
          {model.diffs.map((d) => (
            <div key={d.key} className="activity-diff-row">
              <span className="activity-detail-label">{d.label}</span>
              <div className="activity-diff-values">
                <span className="activity-diff-before">{d.before}</span>
                <span className="muted" aria-hidden="true">
                  →
                </span>
                <span className="activity-diff-after">{d.after}</span>
              </div>
            </div>
          ))}
        </div>
      )}

      {model.rows.length > 0 && (
        <dl className="activity-detail-grid">
          {model.rows.map((row) => (
            <div key={row.key} className="activity-detail-row">
              <dt className="activity-detail-label">{row.label}</dt>
              <dd className={`activity-detail-value ${row.mono ? 'mono tabular' : ''}`}>
                {row.value}
              </dd>
            </div>
          ))}
        </dl>
      )}

      {model.isImportBatch &&
        (model.previewBatchItems.length > 0 || model.previewBatchTruncated) && (
          <ImportBatchItemsSection
            groupId={groupId}
            batchCurrency={model.batchCurrency}
            batchDraftId={model.batchDraftId}
            previewBatchItems={model.previewBatchItems}
            previewBatchTotalItems={model.previewBatchTotalItems}
            previewBatchTruncated={model.previewBatchTruncated}
            settlementsById={settlementsById}
            checkpointsBySettlementId={checkpointsBySettlementId}
            onOpenExpense={onOpenExpense}
            onOpenSettlement={onOpenSettlement}
            onViewLedger={onViewLedger}
          />
        )}

      {model.isRecurringBulkOp && model.bulkLinkItems.length > 0 && (
        <RecurringBulkItemsSection
          isRecurringBulkUnlink={model.isRecurringBulkUnlink}
          bulkLinkItems={model.bulkLinkItems}
          bulkLinkCount={model.bulkLinkCount}
          onOpenExpense={onOpenExpense}
        />
      )}

      {model.isBulkEdited && model.bulkEditChips.length > 0 && (
        <BulkEditChipsSection bulkEditChips={model.bulkEditChips} />
      )}

      {model.isBulkEdited && model.bulkEditItems.length > 0 && (
        <BulkEditItemsSection
          bulkEditItems={model.bulkEditItems}
          bulkEditCount={model.bulkEditCount}
          onOpenExpense={onOpenExpense}
        />
      )}

      {model.isDefaultSplit && (
        <p className="hint" style={{ margin: 0 }}>
          Applies only to future expenses — existing open and settled items are never altered.
        </p>
      )}

      {(model.isRecurring || model.isSettlement) && (
        <div className="activity-detail-actions">
          {model.sourceExpenseId && (
            <button
              type="button"
              className="btn btn-sm"
              aria-label={`View Expense for ${activity.summary}`}
              onClick={() => onOpenExpense(model.sourceExpenseId!)}
            >
              View Expense
            </button>
          )}
          {model.isRecurring && model.targetRecurringRuleId && onOpenRecurring && (
            <button
              type="button"
              className="btn btn-primary btn-sm"
              aria-label={`Open recurring rule for ${activity.summary}`}
              onClick={() => onOpenRecurring(model.targetRecurringRuleId!)}
            >
              Open Recurring Rule
            </button>
          )}
          {model.isRecurring && (
            <button
              type="button"
              className="btn btn-sm"
              aria-label={`View Recurring Bills for ${activity.summary}`}
              onClick={onViewRecurring}
            >
              View Recurring Bills
            </button>
          )}
          {model.isSettlement && (
            <>
              {(checkpointsBySettlementId.get(activity.entity_id)?.[0]?.id ?? '') && (
                <button
                  type="button"
                  className="btn btn-primary btn-sm"
                  aria-label={`View Settlement for ${activity.summary}`}
                  onClick={() => {
                    const cpId = checkpointsBySettlementId.get(activity.entity_id)?.[0]?.id;
                    if (cpId) {
                      onOpenSettlement(cpId);
                    }
                  }}
                >
                  View Settlement
                </button>
              )}
              <button
                type="button"
                className="btn btn-sm"
                aria-label={`View on Ledger for ${activity.summary}`}
                onClick={onViewLedger}
              >
                View on Ledger
              </button>
            </>
          )}
        </div>
      )}
    </div>
  );
}
