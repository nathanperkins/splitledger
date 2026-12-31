import { type ExpenseDetailDTO, type ReceiptAttachmentDTO } from '../../api/client';
import { formatExpenseTitle } from '../../lib/expenseLabel';
import { receiptPreviewUrl } from '../../lib/money';
import { MAX_RECEIPT_PAGES } from '../../lib/refundReceiptDraft';
import { ModalDialog } from '../ui/ModalDialog';
import { isPdfReceiptAtt, normalizeReceiptAttachments } from './itemDetailHelpers';

interface ItemDetailReceiptsProps {
  detail: ExpenseDetailDTO;
  isDeleted: boolean;
  offline: boolean;
  uploadingReceipt: boolean;
  removingReceipt: boolean;
  receiptError: string;
  failedAttachmentIds: Record<string, boolean>;
  onAttachmentError: (attachmentId: string) => void;
  onOpenLightbox: (imageIndex: number) => void;
  onAttachReceipts: (files: File[]) => void;
  onRequestRemoveReceipt: (att: ReceiptAttachmentDTO, idx: number) => void;
}

export function ItemDetailReceipts({
  detail,
  isDeleted,
  offline,
  uploadingReceipt,
  removingReceipt,
  receiptError,
  failedAttachmentIds,
  onAttachmentError,
  onOpenLightbox,
  onAttachReceipts,
  onRequestRemoveReceipt,
}: ItemDetailReceiptsProps) {
  const rawAtts = normalizeReceiptAttachments(detail);
  if (rawAtts.length === 0 && isDeleted) {
    return null;
  }

  const attUrl = (att: ReceiptAttachmentDTO) =>
    att.preview_url.startsWith('/api/attachments/')
      ? att.preview_url
      : receiptPreviewUrl(att.receipt_uri);

  const imageAtts = rawAtts.filter((a) => !isPdfReceiptAtt(a));
  const singleAtt = rawAtts.length === 1 ? rawAtts[0] : undefined;
  const heading =
    rawAtts.length === 0
      ? 'Receipt'
      : singleAtt
        ? isPdfReceiptAtt(singleAtt)
          ? 'Receipt PDF'
          : 'Receipt Photo'
        : `Receipts (${rawAtts.length})`;
  const singleUrl = singleAtt ? attUrl(singleAtt) : null;
  const expenseTitle = formatExpenseTitle(detail.payee, detail.description);
  const canAddMore = !isDeleted && rawAtts.length < MAX_RECEIPT_PAGES;
  const busy = uploadingReceipt || removingReceipt;
  const uploadDisabled = offline || busy;
  const uploadInputId = 'expense-receipt-upload';
  const emptyHintId = 'expense-receipt-empty-hint';

  return (
    <section className="detail-receipt-section" aria-labelledby="detail-receipt-heading">
      <div className="flex-between detail-receipt-header">
        <h3 id="detail-receipt-heading" className="history-heading">
          {heading}
        </h3>
        <div className="detail-receipt-actions">
          {singleAtt &&
            singleUrl &&
            !isPdfReceiptAtt(singleAtt) &&
            !failedAttachmentIds[singleAtt.attachment_id] &&
            !isDeleted && (
              <a href={singleUrl} target="_blank" rel="noopener noreferrer" className="btn btn-sm">
                Open full image ↗
              </a>
            )}
          {canAddMore && rawAtts.length > 0 && (
            <span title={offline ? 'Requires an internet connection' : undefined}>
              <input
                id={uploadInputId}
                type="file"
                className="sr-only-file-input"
                accept="image/jpeg,image/png,image/webp,application/pdf,.pdf"
                multiple
                disabled={uploadDisabled}
                onChange={(e) => {
                  const files = e.target.files ? Array.from(e.target.files) : [];
                  e.target.value = '';
                  if (files.length > 0) {
                    onAttachReceipts(files);
                  }
                }}
              />
              <label htmlFor={uploadInputId} className="btn btn-sm">
                {uploadingReceipt ? 'Uploading…' : '+ Add Page'}
              </label>
            </span>
          )}
        </div>
      </div>

      {receiptError && (
        <div className="alert alert-danger" role="alert">
          {receiptError}
        </div>
      )}

      <span className={busy ? 'hint' : 'sr-only-file-input'} role="status" aria-live="polite">
        {uploadingReceipt ? 'Uploading receipt…' : removingReceipt ? 'Removing receipt…' : ''}
      </span>

      {rawAtts.length === 0 ? (
        <div className="detail-receipt-empty">
          <span id={emptyHintId} className="hint">
            No receipt attached. Photos or PDFs attach as-is without modifying amounts or splits.
          </span>
          <span title={offline ? 'Requires an internet connection' : undefined}>
            <input
              id={uploadInputId}
              type="file"
              className="sr-only-file-input"
              aria-describedby={emptyHintId}
              accept="image/jpeg,image/png,image/webp,application/pdf,.pdf"
              multiple
              disabled={uploadDisabled}
              onChange={(e) => {
                const files = e.target.files ? Array.from(e.target.files) : [];
                e.target.value = '';
                if (files.length > 0) {
                  onAttachReceipts(files);
                }
              }}
            />
            <label htmlFor={uploadInputId} className="btn btn-sm">
              {uploadingReceipt ? 'Uploading…' : 'Attach Receipt'}
            </label>
          </span>
        </div>
      ) : isDeleted ? (
        <div className="alert" role="status">
          Receipt unavailable (expense is deleted).
        </div>
      ) : (
        <div className="form-stack">
          {rawAtts.map((att, idx) => {
            const url = attUrl(att);
            const removeLabel =
              rawAtts.length > 1
                ? `Remove receipt page ${idx + 1} from ${expenseTitle}`
                : `Remove receipt from ${expenseTitle}`;
            if (!url) {
              return (
                <div key={att.attachment_id} className="detail-receipt-row">
                  <div className="alert" role="status" style={{ flex: '1 1 12rem' }}>
                    Receipt unavailable.
                  </div>
                  <button
                    type="button"
                    className="btn btn-sm"
                    disabled={uploadDisabled}
                    aria-label={removeLabel}
                    onClick={() => onRequestRemoveReceipt(att, idx)}
                  >
                    Remove
                  </button>
                </div>
              );
            }
            if (isPdfReceiptAtt(att)) {
              return (
                <div key={att.attachment_id} className="receipt-pdf-card">
                  <span className="receipt-pdf-icon" aria-hidden="true">
                    📄
                  </span>
                  <div className="receipt-pdf-meta">
                    <span className="receipt-pdf-name">
                      {rawAtts.length > 1 ? `Page ${idx + 1} · PDF` : 'PDF Receipt'}
                    </span>
                    <span className="hint">{att.attachment_id}</span>
                  </div>
                  <div className="detail-receipt-actions">
                    <a
                      href={url}
                      target="_blank"
                      rel="noopener noreferrer"
                      className="btn btn-sm"
                      aria-label={`Download PDF ↗${rawAtts.length > 1 ? ` (page ${idx + 1})` : ''} for ${expenseTitle}`}
                    >
                      Download PDF ↗
                    </a>
                    <button
                      type="button"
                      className="btn btn-sm"
                      disabled={uploadDisabled}
                      aria-label={removeLabel}
                      onClick={() => onRequestRemoveReceipt(att, idx)}
                    >
                      Remove
                    </button>
                  </div>
                </div>
              );
            }
            if (failedAttachmentIds[att.attachment_id]) {
              return (
                <div key={att.attachment_id} className="detail-receipt-row">
                  <div className="alert" role="status" style={{ flex: '1 1 12rem' }}>
                    Receipt image unavailable.
                  </div>
                  <button
                    type="button"
                    className="btn btn-sm"
                    disabled={uploadDisabled}
                    aria-label={removeLabel}
                    onClick={() => onRequestRemoveReceipt(att, idx)}
                  >
                    Remove
                  </button>
                </div>
              );
            }
            const imgIdx = imageAtts.findIndex((a) => a.attachment_id === att.attachment_id);
            return (
              <div key={att.attachment_id} className="detail-receipt-row">
                <button
                  type="button"
                  className="detail-receipt-thumb-btn"
                  aria-label={`View full receipt photo${rawAtts.length > 1 ? ` page ${idx + 1}` : ''} for ${expenseTitle}`}
                  onClick={() => onOpenLightbox(Math.max(0, imgIdx))}
                >
                  <img
                    src={url}
                    alt={`Receipt photo${rawAtts.length > 1 ? ` page ${idx + 1}` : ''} for ${expenseTitle}`}
                    className="detail-receipt-thumb"
                    onError={() => onAttachmentError(att.attachment_id)}
                  />
                </button>
                <div className="detail-receipt-row-meta">
                  <span className="hint">
                    {rawAtts.length > 1 ? `Page ${idx + 1} — ` : ''}Click thumbnail to inspect full
                    receipt photo.
                  </span>
                  <button
                    type="button"
                    className="btn btn-sm"
                    disabled={uploadDisabled}
                    aria-label={removeLabel}
                    onClick={() => onRequestRemoveReceipt(att, idx)}
                  >
                    Remove
                  </button>
                </div>
              </div>
            );
          })}
        </div>
      )}
    </section>
  );
}

interface ItemDetailReceiptLightboxProps {
  attachments: ReceiptAttachmentDTO[];
  subtitle: string;
  disabled?: boolean;
  open: boolean;
  activeIdx: number;
  failedAttachmentIds: Record<string, boolean>;
  onClose: () => void;
  onPrev: () => void;
  onNext: (maxIdx: number) => void;
  onAttachmentError: (attachmentId: string, isSingleImage: boolean) => void;
}

export function ItemDetailReceiptLightbox({
  attachments,
  subtitle,
  disabled = false,
  open,
  activeIdx,
  failedAttachmentIds,
  onClose,
  onPrev,
  onNext,
  onAttachmentError,
}: ItemDetailReceiptLightboxProps) {
  const imageAtts = attachments.filter((a) => !isPdfReceiptAtt(a));
  if (imageAtts.length === 0) {
    return null;
  }
  const safeIdx = Math.min(activeIdx, imageAtts.length - 1);
  const activeImg = imageAtts[safeIdx];
  if (!activeImg) {
    return null;
  }
  const previewUrl = activeImg.preview_url.startsWith('/api/attachments/')
    ? activeImg.preview_url
    : receiptPreviewUrl(activeImg.receipt_uri);
  const activeFailed = !previewUrl || Boolean(failedAttachmentIds[activeImg.attachment_id]);
  return (
    <ModalDialog
      open={open && !disabled && (imageAtts.length > 1 || !activeFailed)}
      onClose={onClose}
      title={
        imageAtts.length > 1
          ? `Receipt Photo (Image ${safeIdx + 1} of ${imageAtts.length})`
          : 'Receipt Photo'
      }
      subtitle={subtitle}
      xl
    >
      <div className="form-stack">
        {activeFailed || !previewUrl ? (
          <div className="alert" role="status">
            Receipt image unavailable for image {safeIdx + 1}.
          </div>
        ) : (
          <img
            key={activeImg.attachment_id}
            src={previewUrl}
            alt={`Full receipt photo${imageAtts.length > 1 ? ` ${safeIdx + 1} of ${imageAtts.length}` : ''} for ${subtitle}`}
            className="detail-receipt-full-img"
            onError={() => onAttachmentError(activeImg.attachment_id, imageAtts.length <= 1)}
          />
        )}
        <div className="form-actions">
          {imageAtts.length > 1 && (
            <div className="flex-wrap" style={{ marginInlineEnd: 'auto' }}>
              <button type="button" className="btn" disabled={safeIdx <= 0} onClick={onPrev}>
                ← Prev
              </button>
              <span className="hint mono" aria-live="polite">
                Image {safeIdx + 1} of {imageAtts.length}
              </span>
              <button
                type="button"
                className="btn"
                disabled={safeIdx >= imageAtts.length - 1}
                onClick={() => onNext(imageAtts.length - 1)}
              >
                Next →
              </button>
            </div>
          )}
          {!activeFailed && previewUrl && (
            <a href={previewUrl} target="_blank" rel="noopener noreferrer" className="btn">
              Open in new tab ↗
            </a>
          )}
          <button type="button" className="btn btn-primary" onClick={onClose}>
            Done
          </button>
        </div>
      </div>
    </ModalDialog>
  );
}
