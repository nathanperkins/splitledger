import { type ExpenseDetailDTO, type ReceiptAttachmentDTO } from '../../api/client';
import { formatExpenseTitle } from '../../lib/expenseLabel';
import { receiptPreviewUrl } from '../../lib/money';
import { ModalDialog } from '../ui/ModalDialog';
import { isPdfReceiptAtt, normalizeReceiptAttachments } from './itemDetailHelpers';

interface ItemDetailReceiptsProps {
  detail: ExpenseDetailDTO;
  isDeleted: boolean;
  failedAttachmentIds: Record<string, boolean>;
  onAttachmentError: (attachmentId: string) => void;
  onOpenLightbox: (imageIndex: number) => void;
}

export function ItemDetailReceipts({
  detail,
  isDeleted,
  failedAttachmentIds,
  onAttachmentError,
  onOpenLightbox,
}: ItemDetailReceiptsProps) {
  const rawAtts = normalizeReceiptAttachments(detail);
  if (rawAtts.length === 0) {
    return null;
  }
  const isPdfAtt = isPdfReceiptAtt;
  const attUrl = (att: ReceiptAttachmentDTO) =>
    att.preview_url.startsWith('/api/attachments/')
      ? att.preview_url
      : receiptPreviewUrl(att.receipt_uri);
  const imageAtts = rawAtts.filter((a) => !isPdfAtt(a));
  const heading =
    rawAtts.length > 1
      ? `Receipts (${rawAtts.length})`
      : isPdfAtt(rawAtts[0])
        ? 'Receipt PDF'
        : 'Receipt Photo';
  const singleUrl = rawAtts.length === 1 ? attUrl(rawAtts[0]) : null;
  return (
    <section className="detail-receipt-section" aria-labelledby="detail-receipt-heading">
      <div className="flex-between">
        <h3 id="detail-receipt-heading" className="history-heading">
          {heading}
        </h3>
        {rawAtts.length === 1 &&
          singleUrl &&
          !isPdfAtt(rawAtts[0]) &&
          !failedAttachmentIds[rawAtts[0].attachment_id] &&
          !isDeleted && (
            <a
              href={singleUrl}
              target="_blank"
              rel="noopener noreferrer"
              className="hint"
            >
              Open full image ↗
            </a>
          )}
      </div>
      {isDeleted ? (
        <div className="alert" role="status">
          Receipt unavailable (expense is deleted).
        </div>
      ) : (
        <div className="form-stack">
          {rawAtts.map((att, idx) => {
            const url = attUrl(att);
            if (!url) {
              return (
                <div key={att.attachment_id} className="alert" role="status">
                  Receipt unavailable.
                </div>
              );
            }
            if (isPdfAtt(att)) {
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
                  <a
                    href={url}
                    target="_blank"
                    rel="noopener noreferrer"
                    className="btn btn-sm"
                  >
                    Download PDF ↗
                  </a>
                </div>
              );
            }
            if (failedAttachmentIds[att.attachment_id]) {
              return (
                <div key={att.attachment_id} className="alert" role="status">
                  Receipt image unavailable.
                </div>
              );
            }
            const imgIdx = imageAtts.findIndex((a) => a.attachment_id === att.attachment_id);
            return (
              <div key={att.attachment_id} className="detail-receipt-row">
                <button
                  type="button"
                  className="detail-receipt-thumb-btn"
                  aria-label={`View full receipt photo${rawAtts.length > 1 ? ` page ${idx + 1}` : ''} for ${formatExpenseTitle(detail.payee, detail.description)}`}
                  onClick={() => onOpenLightbox(Math.max(0, imgIdx))}
                >
                  <img
                    src={url}
                    alt={`Receipt photo${rawAtts.length > 1 ? ` page ${idx + 1}` : ''} for ${formatExpenseTitle(detail.payee, detail.description)}`}
                    className="detail-receipt-thumb"
                    onError={() => onAttachmentError(att.attachment_id)}
                  />
                </button>
                <span className="hint">
                  {rawAtts.length > 1 ? `Page ${idx + 1} — ` : ''}Click thumbnail to inspect full receipt photo.
                </span>
              </div>
            );
          })}
        </div>
      )}
    </section>
  );
}

interface ItemDetailReceiptLightboxProps {
  detail: ExpenseDetailDTO;
  isDeleted: boolean;
  open: boolean;
  activeIdx: number;
  failedAttachmentIds: Record<string, boolean>;
  onClose: () => void;
  onPrev: () => void;
  onNext: (maxIdx: number) => void;
  onAttachmentError: (attachmentId: string, isSingleImage: boolean) => void;
}

export function ItemDetailReceiptLightbox({
  detail,
  isDeleted,
  open,
  activeIdx,
  failedAttachmentIds,
  onClose,
  onPrev,
  onNext,
  onAttachmentError,
}: ItemDetailReceiptLightboxProps) {
  const rawAtts = normalizeReceiptAttachments(detail);
  const imageAtts = rawAtts.filter((a) => !isPdfReceiptAtt(a));
  if (imageAtts.length === 0) {
    return null;
  }
  const safeIdx = Math.min(activeIdx, imageAtts.length - 1);
  const activeImg = imageAtts[safeIdx];
  const previewUrl = activeImg.preview_url.startsWith('/api/attachments/')
    ? activeImg.preview_url
    : receiptPreviewUrl(activeImg.receipt_uri);
  const activeFailed = !previewUrl || Boolean(failedAttachmentIds[activeImg.attachment_id]);
  return (
    <ModalDialog
      open={open && !isDeleted && (imageAtts.length > 1 || !activeFailed)}
      onClose={onClose}
      title={
        imageAtts.length > 1
          ? `Receipt Photo (Image ${safeIdx + 1} of ${imageAtts.length})`
          : 'Receipt Photo'
      }
      subtitle={formatExpenseTitle(detail.payee, detail.description)}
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
            alt={`Full receipt photo${imageAtts.length > 1 ? ` ${safeIdx + 1} of ${imageAtts.length}` : ''} for ${formatExpenseTitle(detail.payee, detail.description)}`}
            className="detail-receipt-full-img"
            onError={() => onAttachmentError(activeImg.attachment_id, imageAtts.length <= 1)}
          />
        )}
        <div className="form-actions">
          {imageAtts.length > 1 && (
            <div className="flex-wrap" style={{ marginInlineEnd: 'auto' }}>
              <button
                type="button"
                className="btn"
                disabled={safeIdx <= 0}
                onClick={onPrev}
              >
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
            <a
              href={previewUrl}
              target="_blank"
              rel="noopener noreferrer"
              className="btn"
            >
              Open in new tab ↗
            </a>
          )}
          <button
            type="button"
            className="btn btn-primary"
            onClick={onClose}
          >
            Done
          </button>
        </div>
      </div>
    </ModalDialog>
  );
}
