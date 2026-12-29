import type { DragEvent, RefObject } from 'react';
import type { ImportDraftSummaryDTO } from '../../api/client';
import {
  parserModeBadgeClass,
  SOURCE_LABELS,
  type DiscardDraftTarget,
} from './importRowHelpers';

interface ImportUploadCardProps {
  headingId: string;
  fileInputId: string;
  fileInputRef: RefObject<HTMLInputElement | null>;
  uploadError: string;
  isDragOver: boolean;
  uploading: boolean;
  globalBusy: boolean;
  onDragOver: (e: DragEvent<HTMLDivElement>) => void;
  onDragLeave: (e: DragEvent<HTMLDivElement>) => void;
  onDrop: (e: DragEvent<HTMLDivElement>) => void;
  onFileSelected: (file: File | undefined) => void;
}

export function ImportUploadCard({
  headingId,
  fileInputId,
  fileInputRef,
  uploadError,
  isDragOver,
  uploading,
  globalBusy,
  onDragOver,
  onDragLeave,
  onDrop,
  onFileSelected,
}: ImportUploadCardProps) {
  return (
    <section className="card stack-sm" aria-labelledby={headingId}>
      <div className="flex-between">
        <div>
          <h2 id={headingId} className="import-heading">
            Statement Import
          </h2>
          <p className="hint" style={{ margin: '0.15rem 0 0' }}>
            Auto-detects USAA, Citi, US Bank, Bilt, Splitwise, generic CSV, and PDF statements.
          </p>
        </div>
        <span className="badge badge-ok">Zero-retention</span>
      </div>

      <div className="alert import-privacy-banner">
        <strong>Privacy guarantee:</strong> Uploaded CSV/PDF statements are parsed strictly in memory and immediately discarded — raw files are never saved to disk or storage.
      </div>

      {uploadError && (
        <div className="alert alert-danger" role="alert">
          {uploadError}
        </div>
      )}

      <div
        className={`receipt-dropzone import-dropzone${isDragOver ? ' is-dragover' : ''}`}
        onDragOver={onDragOver}
        onDragLeave={onDragLeave}
        onDrop={onDrop}
      >
        <div className="receipt-dropzone-icon" aria-hidden="true">
          📄
        </div>
        <p className="receipt-dropzone-title">
          Drop a CSV, PDF, or Splitwise JSON file here, or choose a file
        </p>
        <p className="hint" style={{ margin: 0 }}>
          Up to 10 MiB (CSV/PDF) or 20 MiB (Splitwise JSON). PDFs parse locally first and automatically fall back to Gemini if needed; raw files are never stored.
        </p>
        <input
          ref={fileInputRef}
          id={fileInputId}
          name="statement"
          type="file"
          accept=".csv,text/csv,application/pdf,.pdf,.json,application/json"
          className="sr-only-file-input"
          disabled={globalBusy}
          onChange={(e) => onFileSelected(e.target.files?.[0])}
        />
        <label htmlFor={fileInputId} className="btn btn-primary">
          {uploading ? 'Parsing Statement…' : 'Choose Statement File'}
        </label>
      </div>
    </section>
  );
}

interface ImportDraftsListProps {
  groupName: string;
  drafts: ImportDraftSummaryDTO[];
  draftsLoading: boolean;
  draftsError: string;
  activeDraftId: string | null;
  loadingDraftId: string | null;
  globalBusy: boolean;
  onOpenDraft: (draftId: string) => void;
  onRequestDiscard: (target: DiscardDraftTarget) => void;
}

export function ImportDraftsList({
  groupName,
  drafts,
  draftsLoading,
  draftsError,
  activeDraftId,
  loadingDraftId,
  globalBusy,
  onOpenDraft,
  onRequestDiscard,
}: ImportDraftsListProps) {
  return (
    <section className="card stack-sm" aria-label="Your private drafts">
      <div className="flex-between">
        <div>
          <h2 className="import-heading">Your Private Drafts</h2>
          <p className="hint" style={{ margin: '0.15rem 0 0' }}>
            🔒 Private to you — invisible to your partner until committed
          </p>
        </div>
        <span className="badge tabular">
          {drafts.length} {drafts.length === 1 ? 'draft' : 'drafts'}
        </span>
      </div>

      {draftsError && (
        <div className="alert alert-danger" role="alert">
          {draftsError}
        </div>
      )}

      {draftsLoading && drafts.length === 0 ? (
        <p className="hint" style={{ margin: 0 }}>
          Loading your private drafts…
        </p>
      ) : drafts.length === 0 ? (
        <div className="empty-cycle">
          No open private drafts for {groupName}. Upload a statement above to start reviewing candidate transactions.
        </div>
      ) : (
        <div className="import-draft-list">
          {drafts.map((d) => {
            const isActive = activeDraftId === d.id;
            const isLoading = loadingDraftId === d.id;
            const label = d.filename_hint || `${SOURCE_LABELS[d.source]} statement`;
            return (
              <article
                key={d.id}
                className={`import-draft-item${isActive ? ' is-active' : ''}`}
              >
                <div className="import-draft-item-main">
                  <div className="card-title-row">
                    <span>{label}</span>
                    <span className="badge badge-accent">
                      {SOURCE_LABELS[d.source]}
                    </span>
                    <span className={parserModeBadgeClass(d.parser_mode)}>
                      {d.parser_mode}
                    </span>
                    <span className="badge">🔒 Private</span>
                  </div>
                  <div className="card-meta tabular">
                    {d.uncommitted_rows} open · {d.selected_rows} selected ·{' '}
                    {d.duplicate_rows}{' '}
                    {d.duplicate_rows === 1 ? 'duplicate' : 'duplicates'}
                    {d.committed_rows > 0 ? ` · ${d.committed_rows} committed` : ''}
                  </div>
                </div>
                <div className="flex-wrap">
                  <button
                    type="button"
                    className={`btn btn-sm${isActive ? '' : ' btn-primary'}`}
                    aria-label={`${isActive ? 'Reload' : 'Open Draft'} ${label}`}
                    disabled={isLoading || globalBusy}
                    onClick={() => onOpenDraft(d.id)}
                  >
                    {isLoading ? 'Opening…' : isActive ? 'Reload' : 'Open Draft'}
                  </button>
                  <button
                    type="button"
                    className="btn btn-danger btn-sm"
                    aria-label={`Discard ${label}`}
                    disabled={globalBusy}
                    onClick={() => onRequestDiscard({ id: d.id, label })}
                  >
                    Discard
                  </button>
                </div>
              </article>
            );
          })}
        </div>
      )}
    </section>
  );
}
