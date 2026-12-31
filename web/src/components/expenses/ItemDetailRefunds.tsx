import { type ExpenseDetailDTO, type ReceiptAttachmentDTO, type RefundDTO } from '../../api/client';
import { formatDateWithYear } from '../../lib/dates';
import { formatExpenseTitle, formatRefundTitle } from '../../lib/expenseLabel';
import {
  formatMinor,
  formatSignedMinor,
  receiptPreviewUrl,
  type SupportedCurrency,
} from '../../lib/money';
import { MAX_RECEIPT_PAGES } from '../../lib/refundReceiptDraft';
import { CopyLinkButton } from '../ui/CopyLinkButton';
import { isPdfReceiptAtt, normalizeReceiptAttachments } from './itemDetailHelpers';

interface ItemDetailRefundsProps {
  groupId: string;
  expenseId: string;
  detail: ExpenseDetailDTO;
  groupCurrency: SupportedCurrency;
  currentUserId: string;
  memberNameById: Record<string, string>;
  focusRefundId?: string;
  offline: boolean;
  mutatingRefundIds: Set<string>;
  uploadingRefundReceiptIds: Set<string>;
  refundReceiptErrors: Record<string, string>;
  failedAttachmentIds: Record<string, boolean>;
  onAttachmentError: (attachmentId: string) => void;
  onOpenRefundLightbox: (refund: RefundDTO, imageIndex: number) => void;
  onAttachRefundReceipts: (refund: RefundDTO, files: File[]) => void;
  onRequestRemoveRefundReceipt: (refund: RefundDTO, att: ReceiptAttachmentDTO, idx: number) => void;
  onConfirmRefund: (refundId: string) => void;
  onRequestDeleteRefund: (refund: RefundDTO) => void;
}

export function ItemDetailRefunds({
  groupId,
  expenseId,
  detail,
  groupCurrency,
  currentUserId,
  memberNameById,
  focusRefundId,
  offline,
  mutatingRefundIds,
  uploadingRefundReceiptIds,
  refundReceiptErrors,
  failedAttachmentIds,
  onAttachmentError,
  onOpenRefundLightbox,
  onAttachRefundReceipts,
  onRequestRemoveRefundReceipt,
  onConfirmRefund,
  onRequestDeleteRefund,
}: ItemDetailRefundsProps) {
  if (detail.refunds.length === 0) {
    return null;
  }

  const expenseTitle = formatExpenseTitle(detail.payee, detail.description);
  const attUrl = (att: ReceiptAttachmentDTO) =>
    att.preview_url.startsWith('/api/attachments/')
      ? att.preview_url
      : receiptPreviewUrl(att.receipt_uri);

  return (
    <section className="stack-sm" aria-labelledby="linked-refunds-heading">
      <h3 id="linked-refunds-heading" className="history-heading">
        Linked Refunds ({detail.refunds.length})
      </h3>
      <div className="stack-sm">
        {detail.refunds.map((ref) => {
          const isPending = ref.status === 'pending';
          const refTitle = formatRefundTitle(ref.description, expenseTitle);
          const creditList = Object.entries(ref.credited_by_user)
            .filter(([, c]) => c > 0)
            .sort(([a], [b]) => a.localeCompare(b))
            .map(([uid, c]) => `${memberNameById[uid] ?? uid} ${formatMinor(c, groupCurrency)}`);
          const atts = normalizeReceiptAttachments(ref);
          const imageAtts = atts.filter((a) => !isPdfReceiptAtt(a));
          const isUploading = uploadingRefundReceiptIds.has(ref.id);
          const isBusy = isUploading || mutatingRefundIds.has(ref.id);
          const uploadDisabled = offline || isBusy;
          const uploadInputId = `refund-receipt-upload-${ref.id}`;
          const refError = refundReceiptErrors[ref.id];

          return (
            <div
              key={ref.id}
              id={`refund-${ref.id}`}
              data-highlighted={focusRefundId === ref.id ? 'true' : undefined}
              className={`refund-detail-card ${
                isPending ? 'refund-detail-pending' : 'refund-detail-confirmed'
              }`}
            >
              <div className="card-main">
                <div className="card-left">
                  <div className="card-title-row">
                    <span>↩ {refTitle}</span>
                    <span className={`badge ${isPending ? 'badge-warn' : 'badge-ok'}`}>
                      {isPending ? 'Pending credit' : 'Confirmed'}
                    </span>
                    <span className="badge">{ref.mode}</span>
                    {ref.is_settled && <span className="badge">Settled</span>}
                  </div>
                  <div className="card-meta">
                    {formatDateWithYear(ref.refund_date)} · Received by{' '}
                    {ref.received_by_user_id === currentUserId
                      ? 'you'
                      : ref.received_by_name || memberNameById[ref.received_by_user_id] || 'Member'}
                    {ref.note ? ` · ${ref.note}` : ''}
                  </div>
                  {ref.refunded_items.length > 0 && (
                    <div className="card-meta tabular">
                      Items:{' '}
                      {ref.refunded_items
                        .map(
                          (ri) =>
                            `${ri.quantity}× ${ri.name || 'Item'} (${formatMinor(ri.amount_minor, groupCurrency)})`,
                        )
                        .join(', ')}
                    </div>
                  )}
                  {creditList.length > 0 && (
                    <div className="card-meta tabular">Credited: {creditList.join(' · ')}</div>
                  )}
                </div>

                <div className="card-right">
                  <div className={`card-amount tabular ${isPending ? 'muted' : 'tone-pos'}`}>
                    -{formatMinor(ref.amount_minor, groupCurrency)}
                  </div>
                  <div
                    className={`card-net tabular ${
                      isPending
                        ? 'muted'
                        : ref.user_net_minor > 0
                          ? 'tone-pos'
                          : ref.user_net_minor < 0
                            ? 'tone-neg'
                            : 'muted'
                    }`}
                  >
                    {isPending
                      ? `${formatMinor(0, groupCurrency)} impact`
                      : `You: ${formatSignedMinor(ref.user_net_minor, groupCurrency)}`}
                  </div>
                </div>
              </div>

              {refError && (
                <div className="alert alert-danger" role="alert">
                  {refError}
                </div>
              )}

              <span
                className={isUploading ? 'hint' : 'sr-only-file-input'}
                role="status"
                aria-live="polite"
              >
                {isUploading ? 'Uploading receipt…' : ''}
              </span>

              {atts.length > 0 && (
                <div className="refund-receipts-strip" aria-label={`Receipts for ${refTitle}`}>
                  {atts.map((att, idx) => {
                    const url = attUrl(att);
                    const removeLabel =
                      atts.length > 1
                        ? `Remove receipt page ${idx + 1} from ${refTitle}`
                        : `Remove receipt from ${refTitle}`;
                    if (!url) {
                      return (
                        <div key={att.attachment_id} className="refund-receipt-item">
                          <span className="hint">Receipt unavailable</span>
                          {!ref.deleted_at && (
                            <button
                              type="button"
                              className="btn btn-sm"
                              disabled={uploadDisabled}
                              aria-label={removeLabel}
                              onClick={() => onRequestRemoveRefundReceipt(ref, att, idx)}
                            >
                              Remove
                            </button>
                          )}
                        </div>
                      );
                    }
                    if (isPdfReceiptAtt(att)) {
                      return (
                        <div
                          key={att.attachment_id}
                          className="refund-receipt-item refund-receipt-pdf"
                        >
                          <span aria-hidden="true">📄</span>
                          <span className="refund-receipt-pdf-label">
                            {atts.length > 1 ? `Page ${idx + 1} · PDF` : 'PDF Receipt'}
                          </span>
                          <a
                            href={url}
                            target="_blank"
                            rel="noopener noreferrer"
                            className="btn btn-sm"
                            aria-label={`Download PDF ↗${atts.length > 1 ? ` (page ${idx + 1})` : ''} for ${refTitle}`}
                          >
                            Download PDF ↗
                          </a>
                          {!ref.deleted_at && (
                            <button
                              type="button"
                              className="btn btn-sm"
                              disabled={uploadDisabled}
                              aria-label={removeLabel}
                              onClick={() => onRequestRemoveRefundReceipt(ref, att, idx)}
                            >
                              Remove
                            </button>
                          )}
                        </div>
                      );
                    }
                    if (failedAttachmentIds[att.attachment_id]) {
                      return (
                        <div key={att.attachment_id} className="refund-receipt-item">
                          <span className="hint">Image unavailable</span>
                          {!ref.deleted_at && (
                            <button
                              type="button"
                              className="btn btn-sm"
                              disabled={uploadDisabled}
                              aria-label={removeLabel}
                              onClick={() => onRequestRemoveRefundReceipt(ref, att, idx)}
                            >
                              Remove
                            </button>
                          )}
                        </div>
                      );
                    }
                    const imgIdx = imageAtts.findIndex(
                      (a) => a.attachment_id === att.attachment_id,
                    );
                    return (
                      <div key={att.attachment_id} className="refund-receipt-item">
                        <button
                          type="button"
                          className="refund-receipt-thumb-btn"
                          aria-label={`View full receipt photo${atts.length > 1 ? ` page ${idx + 1}` : ''} for ${refTitle}`}
                          onClick={() => onOpenRefundLightbox(ref, Math.max(0, imgIdx))}
                        >
                          <img
                            src={url}
                            alt={`Receipt photo${atts.length > 1 ? ` page ${idx + 1}` : ''} for ${refTitle}`}
                            className="refund-receipt-thumb"
                            onError={() => onAttachmentError(att.attachment_id)}
                          />
                        </button>
                        {!ref.deleted_at && (
                          <button
                            type="button"
                            className="btn btn-sm"
                            disabled={uploadDisabled}
                            aria-label={removeLabel}
                            onClick={() => onRequestRemoveRefundReceipt(ref, att, idx)}
                          >
                            Remove
                          </button>
                        )}
                      </div>
                    );
                  })}
                </div>
              )}

              <div className="refund-detail-actions">
                {!ref.deleted_at && atts.length < MAX_RECEIPT_PAGES && (
                  <span title={offline ? 'Requires an internet connection' : undefined}>
                    <input
                      id={uploadInputId}
                      type="file"
                      className="sr-only-file-input"
                      aria-label={`${atts.length > 0 ? 'Add receipt page' : 'Attach receipt'} for ${refTitle}`}
                      accept="image/jpeg,image/png,image/webp,application/pdf,.pdf"
                      multiple
                      disabled={uploadDisabled}
                      onChange={(e) => {
                        const files = e.target.files ? Array.from(e.target.files) : [];
                        e.target.value = '';
                        if (files.length > 0) {
                          onAttachRefundReceipts(ref, files);
                        }
                      }}
                    />
                    <label htmlFor={uploadInputId} className="btn btn-sm">
                      {isUploading
                        ? 'Uploading…'
                        : atts.length > 0
                          ? '+ Add receipt'
                          : 'Attach receipt'}
                    </label>
                  </span>
                )}
                <CopyLinkButton
                  target={{
                    kind: 'expense',
                    groupId,
                    expenseId,
                    refundId: ref.id,
                  }}
                  ariaLabel={`Copy link to refund ${refTitle}`}
                />
                {!ref.is_settled && isPending && (
                  <button
                    type="button"
                    className="btn btn-primary btn-sm"
                    disabled={uploadDisabled}
                    title={offline ? 'Requires an internet connection' : undefined}
                    onClick={() => onConfirmRefund(ref.id)}
                  >
                    {mutatingRefundIds.has(ref.id) ? 'Working…' : 'Confirm credit'}
                  </button>
                )}
                {!ref.is_settled && (
                  <button
                    type="button"
                    className="btn btn-danger btn-sm"
                    disabled={uploadDisabled}
                    title={offline ? 'Requires an internet connection' : undefined}
                    onClick={() => onRequestDeleteRefund(ref)}
                  >
                    Delete
                  </button>
                )}
              </div>
            </div>
          );
        })}
      </div>
    </section>
  );
}
