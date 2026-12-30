import type { Dispatch, DragEvent, RefObject, SetStateAction } from 'react';
import type { GroupDetailDTO, GroupSummaryDTO } from '../../api/client';
import {
  formatFileSize,
  isPdfFile,
  MAX_RECEIPT_FILES,
} from './scanReceiptHelpers';

interface ReceiptUploadStageProps {
  group: GroupDetailDTO;
  selectedGroupId?: string;
  groupSwitching: boolean;
  groups?: GroupSummaryDTO[];
  onSelectGroup?: (groupId: string) => void;
  showGroupPicker: boolean;
  groupSelectId: string;
  fileInputId: string;
  fileInputRef: RefObject<HTMLInputElement | null>;
  isQueueActive: boolean;
  queueFiles: File[];
  queueIndex: number;
  totalQueueLen: number;
  currentQueueName: string;
  stagedFiles: File[];
  setStagedFiles: Dispatch<SetStateAction<File[]>>;
  multiMode: 'multipage' | 'queue';
  setMultiMode: Dispatch<SetStateAction<'multipage' | 'queue'>>;
  scanning: boolean;
  scanError: string;
  setScanError: Dispatch<SetStateAction<string>>;
  isDragOver: boolean;
  showMockHint: boolean;
  onFilesSelected: (fileList: FileList | File[] | null | undefined) => void;
  onStartStaged: () => void;
  onScanFiles: (files: File[]) => void;
  onAdvanceQueue: (action: 'saved' | 'skipped') => void;
  onDragOver: (e: DragEvent<HTMLDivElement>) => void;
  onDragLeave: (e: DragEvent<HTMLDivElement>) => void;
  onDrop: (e: DragEvent<HTMLDivElement>) => void;
  onRequestClose: () => void;
}

export function ReceiptUploadStage({
  group,
  selectedGroupId,
  groupSwitching,
  groups,
  onSelectGroup,
  showGroupPicker,
  groupSelectId,
  fileInputId,
  fileInputRef,
  isQueueActive,
  queueFiles,
  queueIndex,
  totalQueueLen,
  currentQueueName,
  stagedFiles,
  setStagedFiles,
  multiMode,
  setMultiMode,
  scanning,
  scanError,
  setScanError,
  isDragOver,
  showMockHint,
  onFilesSelected,
  onStartStaged,
  onScanFiles,
  onAdvanceQueue,
  onDragOver,
  onDragLeave,
  onDrop,
  onRequestClose,
}: ReceiptUploadStageProps) {
  const activeStagedCount = stagedFiles.length;
  return (
    <div className="form-stack">
      {showGroupPicker && groups && onSelectGroup && (
        <div className="field">
          <label htmlFor={groupSelectId}>Target group</label>
          <select
            id={groupSelectId}
            className="input"
            value={selectedGroupId ?? group.id}
            disabled={scanning || groupSwitching}
            onChange={(e) => onSelectGroup(e.target.value)}
          >
            {groups.map((g) => (
              <option key={g.id} value={g.id}>
                {g.icon ? `${g.icon} ` : ''}
                {g.name}
              </option>
            ))}
          </select>
          {groupSwitching && (
            <span className="hint" role="status" aria-live="polite">
              Loading group…
            </span>
          )}
        </div>
      )}

      {isQueueActive && (
        <div className="alert" role="status" aria-live="polite">
          <strong>
            Receipt {queueIndex + 1} of {totalQueueLen}
          </strong>
          {currentQueueName ? ` — ${currentQueueName}` : ''}
        </div>
      )}

      {scanError && (
        <div className="alert alert-danger" role="alert">
          {scanError}
        </div>
      )}

      {activeStagedCount > 0 ? (
        <div className="form-stack">
          <p className="hint" style={{ margin: 0 }}>
            <strong>
              {activeStagedCount} file{activeStagedCount === 1 ? '' : 's'} selected.
            </strong>{' '}
            {activeStagedCount > 1 ? 'Choose how to scan them:' : 'Ready to scan.'}
          </p>
          <ul className="receipt-staging-list" aria-label="Selected receipt files">
            {stagedFiles.map((file, idx) => (
              <li key={`${file.name}-${file.size}-${idx}`} className="receipt-staging-item">
                <div className="receipt-staging-meta">
                  <span className="badge">{isPdfFile(file) ? 'PDF' : 'Image'}</span>
                  <span className="receipt-staging-name" title={file.name}>
                    {file.name}
                  </span>
                  <span className="hint mono">{formatFileSize(file.size)}</span>
                </div>
                <button
                  type="button"
                  className="btn btn-sm btn-ghost"
                  aria-label={`Remove ${file.name}`}
                  disabled={scanning}
                  onClick={() => {
                    setStagedFiles((prev) => {
                      const next = prev.filter((_, i) => i !== idx);
                      if (next.length > 1 && next.every(isPdfFile)) {
                        setMultiMode('queue');
                      }
                      return next;
                    });
                  }}
                >
                  Remove
                </button>
              </li>
            ))}
          </ul>

          {activeStagedCount > 1 && (
            <fieldset className="receipt-mode-picker fieldset-plain">
              <legend className="visually-hidden">Multi-file scan mode</legend>
              <label className="receipt-mode-option">
                <input
                  type="radio"
                  name="multi-receipt-mode"
                  value="multipage"
                  checked={multiMode === 'multipage'}
                  disabled={scanning}
                  onChange={() => setMultiMode('multipage')}
                />
                <span>
                  <strong>One multi-page receipt</strong>
                  <br />
                  <span className="hint">
                    Combine all files into one expense — best for long receipts split across photos.
                  </span>
                </span>
              </label>
              <label className="receipt-mode-option">
                <input
                  type="radio"
                  name="multi-receipt-mode"
                  value="queue"
                  checked={multiMode === 'queue'}
                  disabled={scanning}
                  onChange={() => setMultiMode('queue')}
                />
                <span>
                  <strong>Separate receipts (queue)</strong>
                  <br />
                  <span className="hint">
                    Review and save each file as its own expense one by one.
                  </span>
                </span>
              </label>
            </fieldset>
          )}

          <div className="form-actions">
            <button
              type="button"
              className="btn"
              disabled={scanning}
              onClick={() => {
                setStagedFiles([]);
                setScanError('');
              }}
            >
              Cancel
            </button>
            <button
              type="button"
              className="btn btn-primary"
              disabled={scanning || groupSwitching}
              onClick={onStartStaged}
            >
              {scanning ? 'Scanning…' : groupSwitching ? 'Loading group…' : 'Start Scan'}
            </button>
          </div>
        </div>
      ) : (
        <>
          <div
            className={`receipt-dropzone${isDragOver ? ' is-dragover' : ''}`}
            onDragOver={onDragOver}
            onDragLeave={onDragLeave}
            onDrop={onDrop}
          >
            <div className="receipt-dropzone-icon" aria-hidden="true">
              🧾
            </div>
            <p className="receipt-dropzone-title">
              Drop receipt photos or PDFs here, or choose files
            </p>
            <p className="hint" style={{ margin: 0 }}>
              JPEG, PNG, WebP, or PDF up to 10 MiB each (up to {MAX_RECEIPT_FILES} files / 14 MiB total).
            </p>
            <input
              ref={fileInputRef}
              id={fileInputId}
              name="receipt"
              type="file"
              accept="image/jpeg,image/png,image/webp,application/pdf,.pdf"
              multiple
              className="sr-only-file-input"
              disabled={scanning}
              data-initial-focus="true"
              onChange={(e) => onFilesSelected(e.target.files)}
            />
            <label htmlFor={fileInputId} className="btn btn-primary">
              {scanning ? 'Scanning Receipt…' : 'Choose Photos or PDFs'}
            </label>
          </div>

          {showMockHint && (
            <p className="hint" style={{ margin: 0, textAlign: 'center' }}>
              Offline mock mode: returns sample extracted line items for review.
            </p>
          )}

          {scanning && (
            <div className="alert" role="status" aria-live="polite">
              Uploading receipt and extracting line items…
            </div>
          )}

          <div className="form-actions">
            {isQueueActive ? (
              <>
                <button type="button" className="btn" onClick={onRequestClose}>
                  Cancel Queue
                </button>
                {!scanning && (
                  <button
                    type="button"
                    className="btn"
                    onClick={() => onAdvanceQueue('skipped')}
                  >
                    Skip
                  </button>
                )}
                {!scanning && queueFiles[queueIndex] && (
                  <button
                    type="button"
                    className="btn btn-primary"
                    onClick={() => {
                      if (queueFiles[queueIndex]) {
                        onScanFiles([queueFiles[queueIndex]]);
                      }
                    }}
                  >
                    Retry Scan
                  </button>
                )}
              </>
            ) : (
              <button type="button" className="btn" onClick={onRequestClose}>
                Cancel
              </button>
            )}
          </div>
        </>
      )}
    </div>
  );
}
