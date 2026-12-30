import type { ImportDraftDTO, SplitwiseBalancePreview } from '../../api/client';
import { formatMinor } from '../../lib/money';
import { ModalDialog } from '../ui/ModalDialog';
import type { DiscardDraftTarget, DiscardRowTarget, DraftStats } from './importRowHelpers';

interface ImportConfirmDialogsProps {
  groupName: string;
  groupCurrency?: string;
  offline: boolean;
  discardTarget: DiscardDraftTarget | null;
  discarding: boolean;
  onCloseDiscardDraft: () => void;
  onConfirmDiscardDraft: () => void;
  discardRowTarget: DiscardRowTarget | null;
  discardingRow: boolean;
  onCloseDiscardRow: () => void;
  onConfirmDiscardRow: () => void;
  confirmCommitOpen: boolean;
  committing: boolean;
  onCloseConfirmCommit: () => void;
  onConfirmCommit: () => void;
  draftStats: DraftStats | null;
  activeDraft: ImportDraftDTO | null;
  parentOptionsCount: number;
  balancePreview: SplitwiseBalancePreview | null;
  draftMemberNames: Record<string, string>;
}

export function ImportConfirmDialogs({
  groupName,
  groupCurrency,
  offline,
  discardTarget,
  discarding,
  onCloseDiscardDraft,
  onConfirmDiscardDraft,
  discardRowTarget,
  discardingRow,
  onCloseDiscardRow,
  onConfirmDiscardRow,
  confirmCommitOpen,
  committing,
  onCloseConfirmCommit,
  onConfirmCommit,
  draftStats,
  activeDraft,
  parentOptionsCount,
  balancePreview,
  draftMemberNames,
}: ImportConfirmDialogsProps) {
  return (
    <>
      {/* Discard Draft Confirmation Modal (Cancel focused by default; locked while deleting) */}
      <ModalDialog
        open={discardTarget !== null}
        dirty={discarding}
        onCloseRequest={() => {
          // Intentionally ignore Esc / backdrop / Close while DELETE is in flight.
        }}
        onClose={() => {
          if (!discarding) {
            onCloseDiscardDraft();
          }
        }}
        title="Discard private import draft?"
        subtitle={discardTarget?.label}
      >
        {discardTarget && (
          <div className="form-stack">
            <p style={{ margin: 0, fontSize: '0.9rem' }}>
              This permanently removes the private draft <strong>{discardTarget.label}</strong> and
              all uncommitted candidate rows. Expenses already committed to your ledger will not be
              affected.
            </p>
            <div className="form-actions">
              <button
                type="button"
                className="btn"
                data-initial-focus="true"
                disabled={discarding}
                onClick={onCloseDiscardDraft}
              >
                Cancel
              </button>
              <button
                type="button"
                className="btn btn-danger"
                disabled={offline || discarding}
                title={offline ? 'Requires an internet connection' : undefined}
                onClick={onConfirmDiscardDraft}
              >
                {discarding ? 'Discarding…' : 'Discard Draft'}
              </button>
            </div>
          </div>
        )}
      </ModalDialog>

      {/* Discard Row Confirmation Modal (Cancel focused by default; locked while deleting) */}
      <ModalDialog
        open={discardRowTarget !== null}
        dirty={discardingRow}
        onCloseRequest={() => {
          // Intentionally ignore Esc / backdrop / Close while DELETE is in flight.
        }}
        onClose={() => {
          if (!discardingRow) {
            onCloseDiscardRow();
          }
        }}
        title="Discard candidate row?"
        subtitle={discardRowTarget?.label}
      >
        {discardRowTarget && (
          <div className="form-stack">
            <p style={{ margin: 0, fontSize: '0.9rem' }}>
              Remove <strong>{discardRowTarget.label}</strong> from this private import draft? You
              can re-upload the statement later if needed.
            </p>
            <div className="form-actions">
              <button
                type="button"
                className="btn"
                data-initial-focus="true"
                disabled={discardingRow}
                onClick={onCloseDiscardRow}
              >
                Cancel
              </button>
              <button
                type="button"
                className="btn btn-danger"
                disabled={offline || discardingRow}
                title={offline ? 'Requires an internet connection' : undefined}
                onClick={onConfirmDiscardRow}
              >
                {discardingRow ? 'Removing…' : 'Discard Row'}
              </button>
            </div>
          </div>
        )}
      </ModalDialog>

      {/* Commit Confirmation Modal (shown for replacements, settlements, or Splitwise JSON imports) */}
      <ModalDialog
        open={confirmCommitOpen}
        dirty={committing}
        onCloseRequest={() => {
          // Ignore Esc / backdrop / Close while commit transaction is in flight.
        }}
        onClose={() => {
          if (!committing) {
            onCloseConfirmCommit();
          }
        }}
        title={
          draftStats && draftStats.selectedReplacements > 0
            ? 'Confirm import & replacements'
            : 'Confirm import commit'
        }
        subtitle={
          draftStats
            ? [
                draftStats.selectedExpenses > 0
                  ? `${draftStats.selectedExpenses} new ${draftStats.selectedExpenses === 1 ? 'expense' : 'expenses'}`
                  : '',
                draftStats.selectedReplacements > 0
                  ? `${draftStats.selectedReplacements} ${draftStats.selectedReplacements === 1 ? 'replacement' : 'replacements'}`
                  : '',
                draftStats.selectedRefunds > 0
                  ? `${draftStats.selectedRefunds} ${draftStats.selectedRefunds === 1 ? 'refund' : 'refunds'}`
                  : '',
                draftStats.selectedSettlements > 0
                  ? `${draftStats.selectedSettlements} ${draftStats.selectedSettlements === 1 ? 'settlement' : 'settlements'}`
                  : '',
              ]
                .filter(Boolean)
                .join(', ')
            : undefined
        }
      >
        {draftStats && (
          <div className="form-stack">
            <p style={{ margin: 0, fontSize: '0.9rem' }}>
              Committing will apply{' '}
              {(() => {
                const parts: string[] = [];
                if (draftStats.selectedExpenses > 0) {
                  parts.push(
                    `${draftStats.selectedExpenses} new ${draftStats.selectedExpenses === 1 ? 'expense' : 'expenses'}`,
                  );
                }
                if (draftStats.selectedReplacements > 0) {
                  parts.push(
                    `${draftStats.selectedReplacements} ${draftStats.selectedReplacements === 1 ? 'replacement' : 'replacements'}`,
                  );
                }
                if (draftStats.selectedRefunds > 0) {
                  parts.push(
                    `${draftStats.selectedRefunds} ${draftStats.selectedRefunds === 1 ? 'refund' : 'refunds'}`,
                  );
                }
                if (draftStats.selectedSettlements > 0) {
                  parts.push(
                    `${draftStats.selectedSettlements} ${draftStats.selectedSettlements === 1 ? 'settlement' : 'settlements'}`,
                  );
                }
                if (parts.length === 1) {
                  return <strong>{parts[0]}</strong>;
                }
                if (parts.length === 2) {
                  return (
                    <>
                      <strong>{parts[0]}</strong> and <strong>{parts[1]}</strong>
                    </>
                  );
                }
                return (
                  <>
                    {parts.slice(0, -1).map((p, idx) => (
                      <span key={p}>
                        {idx > 0 ? ', ' : ''}
                        <strong>{p}</strong>
                      </span>
                    ))}
                    , and <strong>{parts[parts.length - 1]}</strong>
                  </>
                );
              })()}{' '}
              to <strong>{groupName}</strong>.
            </p>
            {(draftStats.selectedSettlements > 0 ||
              (activeDraft?.parser_mode === 'splitwise_json' && parentOptionsCount > 0)) && (
              <div className="import-dup-note">
                <strong>Existing-group safety reminder:</strong>{' '}
                {draftStats.selectedSettlements > 0
                  ? `Selected settlements are committed chronologically by date alongside expenses so Settlement Line checkpoints stamp accurately. `
                  : ''}
                {parentOptionsCount > 0
                  ? `${groupName} already has recorded activity — verify none of the selected rows overlap with existing expenses or payments.`
                  : 'Verify dates and member splits before committing.'}
              </div>
            )}
            {balancePreview &&
              Object.keys(balancePreview.expected_post_import_balances).length > 0 && (
                <div className="import-info-note tabular">
                  <strong>Initial Splitwise parse net</strong> (+ owed / − owes; excludes existing
                  ledger balances, deselections, and edits):{' '}
                  {Object.entries(balancePreview.expected_post_import_balances)
                    .map(
                      ([uid, minor]) =>
                        `${balancePreview.member_names[uid] || draftMemberNames[uid] || uid}: ${minor >= 0 ? '+' : ''}${formatMinor(minor, balancePreview.currency || groupCurrency)}`,
                    )
                    .join(' · ')}
                </div>
              )}
            {(() => {
              const stubsToAdd = (activeDraft?.pending_stubs ?? []).filter((s) =>
                draftStats.selectedStubIds.has(s.id),
              );
              if (stubsToAdd.length === 0) {
                return null;
              }
              return (
                <div className="import-info-note">
                  <strong>Placeholder members to add:</strong>{' '}
                  {stubsToAdd.map((s) => s.name).join(', ')} (cannot sign in).
                </div>
              );
            })()}
            {draftStats.replacementTargets.length > 0 && (
              <div className="import-info-note">
                <strong>In-place replacements</strong> (preserves ID, history, comments, reactions,
                existing metadata — merging or overwriting any added here — receipt photo, and
                linked refunds):
                <ul style={{ margin: '0.35rem 0 0', paddingLeft: '1.15rem' }}>
                  {draftStats.replacementTargets.map((t, idx) => (
                    <li key={`${idx}-${t.targetTitle}`}>
                      <strong>{t.rowTitle}</strong> → updates <strong>{t.targetTitle}</strong>
                    </li>
                  ))}
                </ul>
              </div>
            )}
            <div className="form-actions">
              <button
                type="button"
                className="btn"
                data-initial-focus="true"
                disabled={committing}
                onClick={onCloseConfirmCommit}
              >
                Cancel
              </button>
              <button
                type="button"
                className="btn btn-primary"
                disabled={offline || committing}
                title={offline ? 'Requires an internet connection' : undefined}
                onClick={onConfirmCommit}
              >
                {committing ? 'Committing…' : 'Confirm Commit'}
              </button>
            </div>
          </div>
        )}
      </ModalDialog>
    </>
  );
}
