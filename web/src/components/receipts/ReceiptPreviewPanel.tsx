import type { Dispatch, RefObject, SetStateAction } from 'react';
import type {
  ReceiptAttachmentDTO,
  ScanReceiptResponse,
} from '../../api/client';
import { formatExpenseTitle } from '../../lib/expenseLabel';
import { formatMinor, receiptPreviewUrl } from '../../lib/money';
import { isPdfAttachment } from './scanReceiptHelpers';

interface ReceiptPreviewPanelProps {
  scan: ScanReceiptResponse;
  scanAttachments: ReceiptAttachmentDTO[];
  activeAtt: ReceiptAttachmentDTO | null;
  clampedPageIdx: number;
  failedPages: Record<string, boolean>;
  setFailedPages: Dispatch<SetStateAction<Record<string, boolean>>>;
  setActivePageIdx: Dispatch<SetStateAction<number>>;
  fileInputId: string;
  fileInputRef: RefObject<HTMLInputElement | null>;
  scanning: boolean;
  saving: boolean;
  payee: string;
  description: string;
  printedTotalMinor: number;
  groupCurrency: string;
  onFilesSelected: (fileList: FileList | File[] | null | undefined) => void;
}

export function ReceiptPreviewPanel({
  scan,
  scanAttachments,
  activeAtt,
  clampedPageIdx,
  failedPages,
  setFailedPages,
  setActivePageIdx,
  fileInputId,
  fileInputRef,
  scanning,
  saving,
  payee,
  description,
  printedTotalMinor,
  groupCurrency,
  onFilesSelected,
}: ReceiptPreviewPanelProps) {
  return (
    <div className="receipt-preview-panel">
      <div className="flex-between">
        <span className="hint" style={{ fontWeight: 700 }}>
          {scanAttachments.length > 1
            ? `Receipt (${scanAttachments.length} pages)`
            : activeAtt && isPdfAttachment(activeAtt)
              ? 'Receipt PDF'
              : 'Receipt Photo'}
        </span>
        <input
          ref={fileInputRef}
          id={fileInputId}
          name="receipt"
          type="file"
          accept="image/jpeg,image/png,image/webp,application/pdf,.pdf"
          multiple
          className="sr-only-file-input"
          disabled={scanning || saving}
          onChange={(e) => onFilesSelected(e.target.files)}
        />
        <label htmlFor={fileInputId} className="btn btn-sm">
          {scanning ? 'Uploading…' : 'Replace'}
        </label>
      </div>
      {(() => {
        const activeUrl =
          activeAtt && activeAtt.preview_url.startsWith('/api/attachments/')
            ? activeAtt.preview_url
            : receiptPreviewUrl(activeAtt?.receipt_uri);
        if (activeAtt && isPdfAttachment(activeAtt)) {
          return (
            <div className="receipt-pdf-card">
              <span className="receipt-pdf-icon" aria-hidden="true">
                📄
              </span>
              <div className="receipt-pdf-meta">
                <span className="receipt-pdf-name">
                  {scanAttachments.length > 1
                    ? `Page ${clampedPageIdx + 1} · PDF`
                    : 'PDF Receipt'}
                </span>
                <span className="hint">{activeAtt.attachment_id}</span>
              </div>
              {activeUrl && (
                <a
                  href={activeUrl}
                  target="_blank"
                  rel="noopener noreferrer"
                  className="btn btn-sm"
                >
                  Open / Download PDF ↗
                </a>
              )}
            </div>
          );
        }
        if (!activeUrl || (activeAtt && failedPages[activeAtt.attachment_id])) {
          return (
            <div className="receipt-preview-fallback hint">
              Preview unavailable — receipt is still attached ({activeAtt?.attachment_id ?? scan.attachment_id}).
            </div>
          );
        }
        return (
          <img
            key={activeAtt?.attachment_id ?? scan.attachment_id}
            src={activeUrl}
            alt={`Uploaded receipt${scanAttachments.length > 1 ? ` page ${clampedPageIdx + 1}` : ''} for ${formatExpenseTitle(payee, description) || scan.merchant || 'receipt'}`}
            className="receipt-preview-img"
            onError={() => {
              if (activeAtt) {
                setFailedPages((prev) => ({ ...prev, [activeAtt.attachment_id]: true }));
              }
            }}
          />
        );
      })()}
      {scanAttachments.length > 1 && (
        <div className="receipt-page-strip" role="group" aria-label="Receipt pages">
          {scanAttachments.map((att, idx) => (
            <button
              key={att.attachment_id}
              type="button"
              className="receipt-page-chip"
              aria-pressed={idx === clampedPageIdx}
              onClick={() => setActivePageIdx(idx)}
            >
              Page {idx + 1}
            </button>
          ))}
        </div>
      )}
      {printedTotalMinor > 0 && (
        <div className="receipt-printed-meta tabular">
          <span>Printed total</span>
          <strong className="mono">{formatMinor(printedTotalMinor, groupCurrency)}</strong>
        </div>
      )}
      <div className="hint">
        Parser:{' '}
        <span
          className={`badge ${
            scan.parser_mode === 'mock'
              ? 'badge-warn'
              : scan.parser_mode === 'attach_only'
                ? ''
                : 'badge-ok'
          }`}
        >
          {scan.parser_mode}
        </span>
      </div>
    </div>
  );
}
