import { useEffect, useId, useRef, useState, type DragEvent } from 'react';
import { api, type ReceiptAttachmentDTO, type ScanRefundReceiptResponse } from '../../api/client';
import { receiptPreviewUrl } from '../../lib/money';
import { MAX_RECEIPT_PAGES, validateReceiptUploadBatch } from '../../lib/refundReceiptDraft';
import { isPdfReceiptAtt } from './itemDetailHelpers';

interface RefundReceiptSectionProps {
  groupId: string;
  expenseId: string;
  attachments: ReceiptAttachmentDTO[];
  disabled?: boolean;
  onAttachmentsChange: (next: ReceiptAttachmentDTO[]) => void;
  onScanApplied: (scan: ScanRefundReceiptResponse) => void;
  onBusyChange: (busy: boolean) => void;
}

export function RefundReceiptSection({
  groupId,
  expenseId,
  attachments,
  disabled = false,
  onAttachmentsChange,
  onScanApplied,
  onBusyChange,
}: RefundReceiptSectionProps) {
  const inputId = useId();
  const hintId = useId();
  const [busy, setBusy] = useState(false);
  const [isDragOver, setIsDragOver] = useState(false);
  const [error, setError] = useState('');
  const [parserMode, setParserMode] = useState<string>('');
  const [warnings, setWarnings] = useState<string[]>([]);
  const [failedIds, setFailedIds] = useState<Record<string, boolean>>({});
  const abortRef = useRef<AbortController | null>(null);
  const busyRef = useRef(false);
  const attachmentsRef = useRef(attachments);
  attachmentsRef.current = attachments;

  useEffect(() => {
    onBusyChange(busy);
  }, [busy, onBusyChange]);

  useEffect(() => {
    return () => {
      abortRef.current?.abort();
    };
  }, []);

  const attUrl = (att: ReceiptAttachmentDTO) =>
    att.preview_url.startsWith('/api/attachments/')
      ? att.preview_url
      : receiptPreviewUrl(att.receipt_uri);

  const handleFiles = async (rawFiles: File[]) => {
    if (disabled || busyRef.current || rawFiles.length === 0) {
      return;
    }
    const existing = attachmentsRef.current;
    const check = validateReceiptUploadBatch(existing.length, rawFiles);
    if (check.error) {
      setError(check.error);
      return;
    }

    abortRef.current?.abort();
    const controller = new AbortController();
    abortRef.current = controller;
    busyRef.current = true;
    setBusy(true);
    setError('');

    try {
      if (existing.length === 0) {
        const res = await api.scanRefundReceipt(groupId, expenseId, check.valid, {
          signal: controller.signal,
        });
        if (controller.signal.aborted) {
          return;
        }
        const added: ReceiptAttachmentDTO[] =
          res.attachments.length > 0
            ? res.attachments
            : res.receipt_uri
              ? [
                  {
                    attachment_id: res.attachment_id,
                    receipt_uri: res.receipt_uri,
                    preview_url: res.preview_url,
                    content_type: res.content_type,
                    size_bytes: res.size_bytes,
                  },
                ]
              : [];
        onAttachmentsChange(added);
        setParserMode(res.parser_mode);
        setWarnings(res.warnings);
        onScanApplied(res);
      } else {
        const res = await api.attachReceipts(groupId, check.valid, {
          signal: controller.signal,
        });
        if (controller.signal.aborted) {
          return;
        }
        const added: ReceiptAttachmentDTO[] =
          res.attachments.length > 0
            ? res.attachments
            : res.receipt_uri
              ? [
                  {
                    attachment_id: res.attachment_id,
                    receipt_uri: res.receipt_uri,
                    preview_url: res.preview_url,
                    content_type: res.content_type,
                    size_bytes: res.size_bytes,
                  },
                ]
              : [];
        onAttachmentsChange([...existing, ...added]);
      }
    } catch (err) {
      if (controller.signal.aborted) {
        return;
      }
      setError(err instanceof Error ? err.message : 'Failed to upload return receipt.');
    } finally {
      if (abortRef.current === controller) {
        abortRef.current = null;
      }
      busyRef.current = false;
      setBusy(false);
    }
  };

  const handleDragOver = (e: DragEvent<HTMLDivElement>) => {
    e.preventDefault();
    if (!disabled && !busy && attachments.length < MAX_RECEIPT_PAGES) {
      setIsDragOver(true);
    }
  };

  const handleDragLeave = (e: DragEvent<HTMLDivElement>) => {
    if (!e.currentTarget.contains(e.relatedTarget as Node | null)) {
      setIsDragOver(false);
    }
  };

  const handleDrop = (e: DragEvent<HTMLDivElement>) => {
    e.preventDefault();
    setIsDragOver(false);
    const files = e.dataTransfer.files ? Array.from(e.dataTransfer.files) : [];
    if (files.length > 0) {
      void handleFiles(files);
    }
  };

  const uploadDisabled = disabled || busy;

  return (
    <div className="field refund-receipt-section">
      <div className="flex-between">
        <span className="field-label-text">Return Receipt (optional)</span>
        {attachments.length > 0 && attachments.length < MAX_RECEIPT_PAGES && (
          <div>
            <input
              id={inputId}
              type="file"
              className="sr-only-file-input"
              accept="image/jpeg,image/png,image/webp,application/pdf,.pdf"
              multiple
              disabled={uploadDisabled}
              onChange={(e) => {
                const files = e.target.files ? Array.from(e.target.files) : [];
                e.target.value = '';
                if (files.length > 0) {
                  void handleFiles(files);
                }
              }}
            />
            <label htmlFor={inputId} className="btn btn-sm">
              {busy ? 'Uploading…' : '+ Add Page'}
            </label>
          </div>
        )}
      </div>

      {error && (
        <div className="alert alert-danger" role="alert">
          {error}
        </div>
      )}

      <div className={busy ? 'hint' : 'sr-only-file-input'} role="status" aria-live="polite">
        {busy
          ? attachments.length === 0
            ? 'Scanning return receipt and extracting refund details…'
            : 'Uploading additional receipt page…'
          : ''}
      </div>

      {parserMode === 'mock' && warnings.length === 0 && (
        <div className="alert alert-warn" role="status">
          <strong>Mock mode:</strong> GEMINI_API_KEY is unset, so sample refund details were filled
          in. Review before saving.
        </div>
      )}

      {warnings.map((w, i) => (
        <div key={i} className="alert alert-warn" role="status">
          {w}
        </div>
      ))}

      {attachments.length === 0 ? (
        <div
          className={`refund-receipt-upload-zone ${isDragOver ? 'is-dragover' : ''}`}
          onDragOver={handleDragOver}
          onDragLeave={handleDragLeave}
          onDrop={handleDrop}
        >
          <span id={hintId} className="hint">
            Upload a return receipt photo or PDF to auto-fill items, amount, and date.
          </span>
          <div>
            <input
              id={inputId}
              type="file"
              className="sr-only-file-input"
              aria-describedby={hintId}
              accept="image/jpeg,image/png,image/webp,application/pdf,.pdf"
              multiple
              disabled={uploadDisabled}
              onChange={(e) => {
                const files = e.target.files ? Array.from(e.target.files) : [];
                e.target.value = '';
                if (files.length > 0) {
                  void handleFiles(files);
                }
              }}
            />
            <label htmlFor={inputId} className="btn btn-sm">
              {busy ? 'Scanning…' : 'Upload Return Receipt'}
            </label>
          </div>
        </div>
      ) : (
        <div className="refund-receipts-strip" aria-label="Uploaded return receipt pages">
          {attachments.map((att, idx) => {
            const url = attUrl(att);
            const removeLabel =
              attachments.length > 1
                ? `Remove return receipt page ${idx + 1}`
                : 'Remove return receipt';
            return (
              <div
                key={att.attachment_id}
                className={`refund-receipt-item ${isPdfReceiptAtt(att) ? 'refund-receipt-pdf' : ''}`}
              >
                {isPdfReceiptAtt(att) ? (
                  <>
                    <span aria-hidden="true">📄</span>
                    <span className="refund-receipt-pdf-label">
                      {attachments.length > 1 ? `Page ${idx + 1} · PDF` : 'PDF Receipt'}
                    </span>
                  </>
                ) : url && !failedIds[att.attachment_id] ? (
                  <img
                    src={url}
                    alt={`Return receipt preview${attachments.length > 1 ? ` page ${idx + 1}` : ''}`}
                    className="refund-receipt-thumb"
                    onError={() => setFailedIds((prev) => ({ ...prev, [att.attachment_id]: true }))}
                  />
                ) : (
                  <span className="hint">{url ? 'Image unavailable' : 'Receipt attached'}</span>
                )}
                <button
                  type="button"
                  className="btn btn-sm"
                  disabled={uploadDisabled}
                  aria-label={removeLabel}
                  onClick={() => {
                    const next = attachments.filter((_, i) => i !== idx);
                    setError('');
                    onAttachmentsChange(next);
                    if (next.length === 0) {
                      setParserMode('');
                      setWarnings([]);
                      setFailedIds({});
                    }
                  }}
                >
                  Remove
                </button>
              </div>
            );
          })}
        </div>
      )}
    </div>
  );
}
