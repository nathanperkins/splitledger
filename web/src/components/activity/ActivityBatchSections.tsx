import { useEffect, useRef, useState } from 'react';
import { api, type SettlementDTO } from '../../api/client';
import { formatDateWithYear } from '../../lib/dates';
import { formatMinor, formatNum } from '../../lib/money';
import type { CheckpointItem } from './activityFormatters';
import type {
  BulkEditChangeChip,
  ImportBatchPreviewItem,
  RecurringBulkLinkPreviewItem,
} from './activityParsers';

interface ImportBatchItemsSectionProps {
  groupId: string;
  batchCurrency: string;
  batchDraftId: string | null;
  previewBatchItems: ImportBatchPreviewItem[];
  previewBatchTotalItems: number;
  previewBatchTruncated: boolean;
  settlementsById: Map<string, SettlementDTO>;
  checkpointsBySettlementId: Map<string, CheckpointItem[]>;
  onOpenExpense: (expenseId: string) => void;
  onOpenSettlement: (checkpointId: string) => void;
  onViewLedger: () => void;
}

export function ImportBatchItemsSection({
  groupId,
  batchCurrency,
  batchDraftId,
  previewBatchItems,
  previewBatchTotalItems,
  previewBatchTruncated,
  settlementsById,
  checkpointsBySettlementId,
  onOpenExpense,
  onOpenSettlement,
  onViewLedger,
}: ImportBatchItemsSectionProps) {
  const [pagedBatchItems, setPagedBatchItems] = useState<ImportBatchPreviewItem[] | null>(null);
  const [pagedBatchTotal, setPagedBatchTotal] = useState<number | null>(null);
  const [pagedBatchHasMore, setPagedBatchHasMore] = useState(false);
  const [batchLoadingMore, setBatchLoadingMore] = useState(false);
  const [batchLoadError, setBatchLoadError] = useState('');
  const batchAbortRef = useRef<AbortController | null>(null);

  useEffect(() => {
    setPagedBatchItems(null);
    setPagedBatchTotal(null);
    setPagedBatchHasMore(false);
    setBatchLoadingMore(false);
    setBatchLoadError('');
    return () => {
      batchAbortRef.current?.abort();
      batchAbortRef.current = null;
    };
  }, [groupId, batchDraftId]);

  const batchItems = pagedBatchItems ?? previewBatchItems;
  const batchTotalItems = pagedBatchTotal ?? previewBatchTotalItems;
  const batchItemsTruncated =
    pagedBatchItems !== null ? pagedBatchHasMore : previewBatchTruncated;

  const handleLoadMoreBatchItems = () => {
    if (!batchDraftId || batchLoadingMore) {
      return;
    }
    batchAbortRef.current?.abort();
    const controller = new AbortController();
    batchAbortRef.current = controller;
    setBatchLoadingMore(true);
    setBatchLoadError('');

    // First click replaces the newest-first after_json preview with canonical
    // row_date ASC, row_index ASC pages starting at offset 0 (limit 100 so count grows immediately).
    const isInitialExpand = pagedBatchItems === null;
    const offset = isInitialExpand ? 0 : pagedBatchItems.length;
    const limit = isInitialExpand && previewBatchItems.length > 0 ? 100 : 50;

    api
      .listImportBatchItems(groupId, batchDraftId, { limit, offset }, controller.signal)
      .then((res) => {
        if (controller.signal.aborted) {
          return;
        }
        const mapped: ImportBatchPreviewItem[] = res.items.map((item) => ({
          entityType: item.entity_type,
          id: item.id,
          expenseId: item.expense_id,
          action: item.action,
          title: item.title,
          date: item.date,
          amountMinor: item.amount_minor,
          currency: item.currency || batchCurrency,
          status: item.status,
          deleted: item.deleted,
        }));
        setPagedBatchItems((prev) =>
          isInitialExpand || !prev ? mapped : [...prev, ...mapped],
        );
        setPagedBatchTotal(res.total_count);
        setPagedBatchHasMore(res.has_more);
        setBatchLoadingMore(false);
      })
      .catch((err) => {
        if (controller.signal.aborted) {
          return;
        }
        setBatchLoadError(
          err instanceof Error ? err.message : 'Failed to load more imported items.',
        );
        setBatchLoadingMore(false);
      });
  };

  if (batchItems.length === 0 && !batchItemsTruncated) {
    return null;
  }

  return (
    <div className="activity-batch-items-wrap">
      <div className="activity-detail-heading">
        Imported Items ({formatNum(batchTotalItems)})
      </div>
      {batchItems.length > 0 && (
        <ul className="activity-batch-items">
          {batchItems.map((item, idx) => {
            const typeLabel =
              item.action === 'replaced' ? 'updated' : item.entityType;
            const checkpointId =
              item.entityType === 'settlement' && item.id
                ? checkpointsBySettlementId.get(item.id)?.[0]?.id ?? null
                : null;
            const isOpenSettlement =
              item.entityType === 'settlement' &&
              !checkpointId &&
              Boolean(item.id && settlementsById.has(item.id));
            const amountLabel =
              item.amountMinor !== null
                ? formatMinor(item.amountMinor, item.currency)
                : '—';
            const renderContent = (clickable: boolean) => (
              <>
                <span className="activity-batch-item-main">
                  <span className="activity-batch-item-date">
                    {item.date ? formatDateWithYear(item.date) : '—'}
                  </span>
                  <span className="badge">{typeLabel}</span>
                  {item.deleted && (
                    <span className="badge badge-danger">Deleted</span>
                  )}
                  {!item.deleted && item.status === 'missing' && (
                    <span className="badge">Removed</span>
                  )}
                  <span className="activity-batch-item-title">{item.title}</span>
                </span>
                <span className="activity-batch-item-trail">
                  <span className="activity-batch-item-amount mono tabular">
                    {amountLabel}
                  </span>
                  {clickable && (
                    <span className="activity-batch-item-chevron" aria-hidden="true">
                      ›
                    </span>
                  )}
                </span>
              </>
            );
            const itemKey = `${item.entityType}-${item.id || 'idx'}-${idx}`;
            if (item.entityType === 'expense' && item.id && item.status !== 'missing') {
              return (
                <li key={itemKey}>
                  <button
                    type="button"
                    className="activity-batch-item activity-batch-item-btn"
                    onClick={() => onOpenExpense(item.id)}
                  >
                    {renderContent(true)}
                  </button>
                </li>
              );
            }
            if (item.entityType === 'refund' && item.expenseId && item.status !== 'missing') {
              return (
                <li key={itemKey}>
                  <button
                    type="button"
                    className="activity-batch-item activity-batch-item-btn"
                    onClick={() => onOpenExpense(item.expenseId!)}
                  >
                    {renderContent(true)}
                  </button>
                </li>
              );
            }
            if (checkpointId) {
              return (
                <li key={itemKey}>
                  <button
                    type="button"
                    className="activity-batch-item activity-batch-item-btn"
                    onClick={() => onOpenSettlement(checkpointId)}
                  >
                    {renderContent(true)}
                  </button>
                </li>
              );
            }
            if (isOpenSettlement) {
              return (
                <li key={itemKey}>
                  <button
                    type="button"
                    className="activity-batch-item activity-batch-item-btn"
                    onClick={onViewLedger}
                  >
                    {renderContent(true)}
                  </button>
                </li>
              );
            }
            return (
              <li key={itemKey}>
                <div className="activity-batch-item">{renderContent(false)}</div>
              </li>
            );
          })}
        </ul>
      )}
      {batchLoadError && (
        <div className="alert alert-danger" role="alert" style={{ marginTop: '0.5rem' }}>
          {batchLoadError}
        </div>
      )}
      {batchItemsTruncated && (
        <div className="activity-batch-load-more">
          {batchDraftId ? (
            <button
              type="button"
              className="btn btn-sm"
              disabled={batchLoadingMore}
              onClick={handleLoadMoreBatchItems}
            >
              {batchLoadingMore
                ? 'Loading more items…'
                : `Show more (loaded ${formatNum(batchItems.length)} of ${formatNum(batchTotalItems)})`}
            </button>
          ) : (
            <p className="activity-batch-more muted">
              …and {formatNum(batchTotalItems - batchItems.length)} more{' '}
              {batchTotalItems - batchItems.length === 1 ? 'item' : 'items'}
            </p>
          )}
        </div>
      )}
    </div>
  );
}

interface RecurringBulkItemsSectionProps {
  isRecurringBulkUnlink: boolean;
  bulkLinkItems: RecurringBulkLinkPreviewItem[];
  bulkLinkCount: number;
  onOpenExpense: (expenseId: string) => void;
}

export function RecurringBulkItemsSection({
  isRecurringBulkUnlink,
  bulkLinkItems,
  bulkLinkCount,
  onOpenExpense,
}: RecurringBulkItemsSectionProps) {
  return (
    <div className="activity-batch-items-wrap">
      <div className="activity-detail-heading">
        {isRecurringBulkUnlink ? 'Unlinked Expenses' : 'Linked Expenses'} ({formatNum(bulkLinkCount)})
      </div>
      <ul className="activity-batch-items">
        {bulkLinkItems.map((item, idx) => {
          const amountLabel =
            item.amountMinor !== null
              ? formatMinor(item.amountMinor, item.currency)
              : '—';
          return (
            <li key={`${item.expenseId}-${idx}`}>
              <button
                type="button"
                className="activity-batch-item activity-batch-item-btn"
                onClick={() => onOpenExpense(item.expenseId)}
              >
                <span className="activity-batch-item-main">
                  <span className="activity-batch-item-date">
                    {item.expenseDate ? formatDateWithYear(item.expenseDate) : '—'}
                  </span>
                  <span className="activity-batch-item-title">{item.title}</span>
                  {item.previousRecurringRuleId && (
                    <span className="badge badge-warn">
                      from {item.previousRecurringRuleTitle || 'another rule'}
                    </span>
                  )}
                </span>
                <span className="activity-batch-item-trail">
                  <span className="activity-batch-item-amount mono tabular">
                    {amountLabel}
                  </span>
                  <span className="activity-batch-item-chevron" aria-hidden="true">
                    ›
                  </span>
                </span>
              </button>
            </li>
          );
        })}
      </ul>
    </div>
  );
}

export function BulkEditChipsSection({ bulkEditChips }: { bulkEditChips: BulkEditChangeChip[] }) {
  return (
    <div className="activity-change-chips-wrap">
      <div className="activity-detail-heading">Applied Changes</div>
      <div className="activity-change-chips">
        {bulkEditChips.map((chip) => {
          const toneClass =
            chip.tone === 'ok'
              ? ' badge-ok'
              : chip.tone === 'warn'
                ? ' badge-warn'
                : chip.tone === 'danger'
                  ? ' badge-danger'
                  : chip.tone === 'accent'
                    ? ' badge-accent'
                    : '';
          return (
            <span key={chip.key} className={`badge${toneClass}`}>
              {chip.label}
            </span>
          );
        })}
      </div>
    </div>
  );
}

interface BulkEditItemsSectionProps {
  bulkEditItems: RecurringBulkLinkPreviewItem[];
  bulkEditCount: number;
  onOpenExpense: (expenseId: string) => void;
}

export function BulkEditItemsSection({
  bulkEditItems,
  bulkEditCount,
  onOpenExpense,
}: BulkEditItemsSectionProps) {
  return (
    <div className="activity-batch-items-wrap">
      <div className="activity-detail-heading">
        Updated Expenses ({formatNum(bulkEditCount)})
      </div>
      <ul className="activity-batch-items">
        {bulkEditItems.map((item, idx) => {
          const amountLabel =
            item.amountMinor !== null
              ? formatMinor(item.amountMinor, item.currency)
              : '—';
          return (
            <li key={`${item.expenseId}-${idx}`}>
              <button
                type="button"
                className="activity-batch-item activity-batch-item-btn"
                onClick={() => onOpenExpense(item.expenseId)}
              >
                <span className="activity-batch-item-main">
                  <span className="activity-batch-item-date">
                    {item.expenseDate ? formatDateWithYear(item.expenseDate) : '—'}
                  </span>
                  <span className="activity-batch-item-title">{item.title}</span>
                </span>
                <span className="activity-batch-item-trail">
                  <span className="activity-batch-item-amount mono tabular">
                    {amountLabel}
                  </span>
                  <span className="activity-batch-item-chevron" aria-hidden="true">
                    ›
                  </span>
                </span>
              </button>
            </li>
          );
        })}
      </ul>
    </div>
  );
}
