import { useEffect, useId, useState } from 'react';
import type { GroupDetailDTO, GroupSummaryDTO } from '../../api/client';
import { formatMinor } from '../../lib/money';
import {
  DuplicateWarningBanner,
  ReplaceExpenseConfirmPanel,
} from '../expenses/DuplicateWarningBanner';
import { MetadataPairsEditor } from '../expenses/MetadataPairsEditor';
import { SplitEditor } from '../expenses/SplitEditor';
import { TagsAutocompleteInput } from '../expenses/TagsAutocompleteInput';
import { ConfirmDialog } from '../ui/ConfirmDialog';
import { ModalDialog } from '../ui/ModalDialog';
import { ReceiptItemizedEditor } from './ReceiptItemizedEditor';
import { ReceiptPreviewPanel } from './ReceiptPreviewPanel';
import { ReceiptStoredItemsEditor } from './ReceiptStoredItemsEditor';
import { ReceiptUploadStage } from './ReceiptUploadStage';
import { useScanReceiptFlow } from './useScanReceiptFlow';

interface ScanReceiptDialogProps {
  open: boolean;
  onClose: () => void;
  group: GroupDetailDTO;
  selectedGroupId?: string;
  groupSwitching?: boolean;
  groups?: GroupSummaryDTO[];
  onSelectGroup?: (groupId: string) => void;
  currentUserId: string;
  suggestedTags?: string[];
  suggestedMetadataKeys?: string[];
  initialFiles?: File[];
  onCreated: (opts?: { keepOpen?: boolean }) => void;
}

export function ScanReceiptDialog({
  open,
  onClose,
  group,
  selectedGroupId,
  groupSwitching = false,
  groups,
  onSelectGroup,
  currentUserId,
  suggestedTags = [],
  suggestedMetadataKeys = [],
  initialFiles,
  onCreated,
}: ScanReceiptDialogProps) {
  const [isDirty, setIsDirty] = useState(false);
  const [isSaving, setIsSaving] = useState(false);
  const [confirmDiscard, setConfirmDiscard] = useState(false);
  const [discardPrompt, setDiscardPrompt] = useState(
    'Discard this scanned receipt and your item assignments?',
  );

  const hasSharePayload = Boolean(initialFiles && initialFiles.length > 0);

  useEffect(() => {
    if (!open) {
      setIsDirty(false);
      setIsSaving(false);
      setConfirmDiscard(false);
      setDiscardPrompt('Discard this scanned receipt and your item assignments?');
    }
  }, [open, group.id]);

  // Preserve staged share payload when the user switches target groups inside the dialog.
  const flowKey = hasSharePayload ? 'share:files' : group.id;

  return (
    <>
      <ModalDialog
        open={open}
        onClose={() => {
          if (!isSaving) {
            onClose();
          }
        }}
        dirty={isDirty || isSaving}
        onCloseRequest={() => {
          if (!isSaving) {
            setConfirmDiscard(true);
          }
        }}
        title="Scan Receipt"
        subtitle="Upload photos or PDFs — SplitLedger parses items with Gemini and attaches every page automatically"
        xl
      >
        <ScanReceiptFlow
          key={flowKey}
          group={group}
          selectedGroupId={selectedGroupId}
          groupSwitching={groupSwitching}
          groups={groups}
          onSelectGroup={onSelectGroup}
          currentUserId={currentUserId}
          suggestedTags={suggestedTags}
          suggestedMetadataKeys={suggestedMetadataKeys}
          initialFiles={initialFiles}
          onDiscardPromptChange={setDiscardPrompt}
          onRequestClose={() => {
            if (isSaving) {
              return;
            }
            if (isDirty) {
              setConfirmDiscard(true);
            } else {
              onClose();
            }
          }}
          onDiscard={() => {
            if (!isSaving) {
              onClose();
            }
          }}
          onDirtyChange={setIsDirty}
          onSavingChange={setIsSaving}
          onCreated={onCreated}
        />
      </ModalDialog>

      <ConfirmDialog
        open={open && confirmDiscard}
        title="Discard receipt?"
        description={discardPrompt}
        cancelLabel="Keep editing"
        confirmLabel="Discard receipt"
        confirmVariant="danger"
        onCancel={() => setConfirmDiscard(false)}
        onConfirm={() => {
          if (!isSaving) {
            setConfirmDiscard(false);
            onClose();
          }
        }}
      />
    </>
  );
}

function ScanReceiptFlow({
  group,
  selectedGroupId,
  groupSwitching,
  groups,
  onSelectGroup,
  currentUserId,
  suggestedTags,
  suggestedMetadataKeys,
  initialFiles,
  onDiscardPromptChange,
  onRequestClose,
  onDiscard,
  onDirtyChange,
  onSavingChange,
  onCreated,
}: {
  group: GroupDetailDTO;
  selectedGroupId?: string;
  groupSwitching: boolean;
  groups?: GroupSummaryDTO[];
  onSelectGroup?: (groupId: string) => void;
  currentUserId: string;
  suggestedTags: string[];
  suggestedMetadataKeys: string[];
  initialFiles?: File[];
  onDiscardPromptChange: (prompt: string) => void;
  onRequestClose: () => void;
  onDiscard: () => void;
  onDirtyChange: (dirty: boolean) => void;
  onSavingChange: (saving: boolean) => void;
  onCreated: (opts?: { keepOpen?: boolean }) => void;
}) {
  const fileInputId = useId();
  const idPrefix = useId();
  const groupSelectId = useId();

  const flow = useScanReceiptFlow({
    group,
    groupSwitching,
    groups,
    onSelectGroup,
    currentUserId,
    initialFiles,
    onDiscardPromptChange,
    onDiscard,
    onDirtyChange,
    onSavingChange,
    onCreated,
  });

  const {
    validation,
    warnings,
    scan,
    replaceState,
    saving,
    scanning,
    isQueueActive,
    queueIndex,
    totalQueueLen,
    currentQueueName,
    groupCurrency,
    curSym,
    curStep,
    curInputMode,
    curPlaceholder,
  } = flow;

  if (replaceState && scan) {
    return (
      <div className="form-stack">
        <ReplaceExpenseConfirmPanel
          existing={replaceState.existing}
          incoming={replaceState.incoming}
          preview={replaceState.preview}
          previewError={replaceState.previewError}
          submitError={replaceState.submitError}
          submitting={saving}
          receiptOption={
            replaceState.existing.receipt_uri
              ? {
                  kind: 'keep_existing',
                  replace: flow.replaceReceiptPhoto,
                  onToggle: flow.setReplaceReceiptPhoto,
                }
              : { kind: 'attach_new' }
          }
          onBack={flow.handleBackFromReplace}
          onConfirm={flow.handleConfirmReplace}
        />
      </div>
    );
  }

  if (!scan) {
    return (
      <ReceiptUploadStage
        group={group}
        selectedGroupId={selectedGroupId}
        groupSwitching={groupSwitching}
        groups={groups}
        onSelectGroup={onSelectGroup}
        showGroupPicker={flow.showGroupPicker}
        groupSelectId={groupSelectId}
        fileInputId={fileInputId}
        fileInputRef={flow.fileInputRef}
        isQueueActive={isQueueActive}
        queueFiles={flow.queueFiles}
        queueIndex={queueIndex}
        totalQueueLen={totalQueueLen}
        currentQueueName={currentQueueName}
        stagedFiles={flow.stagedFiles}
        setStagedFiles={flow.setStagedFiles}
        multiMode={flow.multiMode}
        setMultiMode={flow.setMultiMode}
        scanning={scanning}
        scanError={flow.scanError}
        setScanError={flow.setScanError}
        isDragOver={flow.isDragOver}
        showMockHint={flow.showMockHint}
        onFilesSelected={flow.handleFilesSelected}
        onStartStaged={flow.handleStartStaged}
        onScanFiles={(files) => void flow.scanFiles(files)}
        onAdvanceQueue={flow.advanceQueue}
        onDragOver={flow.handleDragOver}
        onDragLeave={flow.handleDragLeave}
        onDrop={flow.handleDrop}
        onRequestClose={onRequestClose}
      />
    );
  }

  return (
    <form className="form-stack" onSubmit={flow.handleSave}>
      {isQueueActive && (
        <div className="alert" role="status" aria-live="polite">
          <strong>
            Receipt {queueIndex + 1} of {totalQueueLen}
          </strong>
          {currentQueueName ? ` — ${currentQueueName}` : ''}
        </div>
      )}

      {scan.parser_mode === 'attach_only' && (
        <div className="alert alert-warn" role="status">
          <strong>Photo attached:</strong>{' '}
          {warnings.attachOnlyWarning ||
            'Enter details manually below. Line items are optional and can be added for reference or single-item refunds.'}
        </div>
      )}

      {scan.parser_mode === 'mock' && (
        <div className="alert alert-warn" role="status">
          <strong>Mock mode:</strong>{' '}
          {(
            warnings.mockWarning ??
            'GEMINI_API_KEY is not configured — showing sample extracted receipt items. Review and edit before saving.'
          ).replace(/^mock mode:\s*/i, '')}
        </div>
      )}

      {validation.mismatchDiffMinor !== 0 && (
        <div className="alert alert-warn" role="status">
          <strong>Total mismatch:</strong> Items + tax + tip (
          <span className="mono tabular">
            {formatMinor(
              validation.isItemizedMode && validation.allocation
                ? validation.allocation.grandTotalMinor
                : (validation.itemsComputedTotal ?? 0),
              groupCurrency,
            )}
          </span>
          ) differ from printed total (
          <span className="mono tabular">
            {formatMinor(validation.printedTotalMinor, groupCurrency)}
          </span>
          ) by{' '}
          <strong className="mono tabular">
            {formatMinor(Math.abs(validation.mismatchDiffMinor), groupCurrency)}
          </strong>
          . Please verify before saving.
        </div>
      )}

      {warnings.extraWarnings.map((w) => (
        <div key={w} className="alert alert-warn" role="status">
          {w}
        </div>
      ))}

      {flow.scanError && (
        <div className="alert alert-danger" role="alert">
          {flow.scanError}
        </div>
      )}
      {flow.submitError && (
        <div className="alert alert-danger" role="alert">
          {flow.submitError}
        </div>
      )}

      <div className="receipt-scan-layout">
        <ReceiptPreviewPanel
          scan={scan}
          scanAttachments={flow.scanAttachments}
          activeAtt={flow.activeAtt}
          clampedPageIdx={flow.clampedPageIdx}
          failedPages={flow.failedPages}
          setFailedPages={flow.setFailedPages}
          setActivePageIdx={flow.setActivePageIdx}
          fileInputId={fileInputId}
          fileInputRef={flow.fileInputRef}
          scanning={scanning}
          saving={saving}
          payee={flow.payee}
          description={flow.description}
          printedTotalMinor={validation.printedTotalMinor}
          groupCurrency={groupCurrency}
          onFilesSelected={flow.handleFilesSelected}
        />

        <div className="form-stack">
          <div className="form-row-2">
            <div className="field">
              <label htmlFor={`${idPrefix}-payee`}>Payee (optional)</label>
              <input
                ref={flow.payeeInputRef}
                id={`${idPrefix}-payee`}
                name="payee"
                type="text"
                className="input"
                maxLength={120}
                disabled={saving || scanning}
                data-initial-focus="true"
                placeholder="e.g. Trader Joe's"
                value={flow.payee}
                onChange={(e) => flow.setPayee(e.target.value)}
              />
            </div>

            <div className="field">
              <label htmlFor={`${idPrefix}-description`}>Description (optional)</label>
              <input
                id={`${idPrefix}-description`}
                name="description"
                type="text"
                className="input"
                maxLength={200}
                disabled={saving || scanning}
                placeholder="e.g. Weekly groceries"
                value={flow.description}
                onChange={(e) => flow.setDescription(e.target.value)}
              />
            </div>
          </div>

          <div className="form-row-2">
            <div className="field">
              <label htmlFor={`${idPrefix}-date`}>Receipt Date</label>
              <input
                id={`${idPrefix}-date`}
                name="expense_date"
                type="date"
                className="input"
                required
                disabled={saving || scanning}
                aria-invalid="false"
                value={flow.expenseDate}
                onChange={(e) => flow.setExpenseDate(e.target.value)}
              />
            </div>

            {!validation.isItemizedMode && (
              <div className="field">
                <label htmlFor={`${idPrefix}-amount`}>Total Amount ({curSym})</label>
                <input
                  id={`${idPrefix}-amount`}
                  name="amount"
                  type="number"
                  inputMode={curInputMode}
                  step={curStep}
                  min={curStep}
                  className="input mono tabular"
                  required
                  disabled={saving || scanning}
                  placeholder={curPlaceholder}
                  value={flow.amountDollars}
                  onChange={(e) => flow.setAmountDollars(e.target.value)}
                />
              </div>
            )}
          </div>

          <div className="form-row-2">
            <div className="field">
              <label htmlFor={`${idPrefix}-paid-by`}>Paid by</label>
              <select
                id={`${idPrefix}-paid-by`}
                name="paid_by_user_id"
                className="input"
                disabled={saving || scanning}
                value={flow.paidBy}
                onChange={(e) => flow.setPaidBy(e.target.value)}
              >
                {group.members.map((m) => (
                  <option key={m.id} value={m.id}>
                    {m.name}
                    {m.id === currentUserId ? ' (You)' : ''}
                  </option>
                ))}
              </select>
            </div>

            <div className="field">
              <label htmlFor={`${idPrefix}-category`}>Category</label>
              <select
                id={`${idPrefix}-category`}
                name="category"
                className="input"
                disabled={saving || scanning}
                value={flow.category}
                onChange={(e) => {
                  const nextCat = e.target.value;
                  flow.setCategory(nextCat);
                  const trimmed = (nextCat || scan?.suggested_category || '').trim();
                  if (trimmed) {
                    flow.setItems((prev) =>
                      prev.some(
                        (r) => (r.category ?? '').trim().toLowerCase() === trimmed.toLowerCase(),
                      )
                        ? prev.map((r) =>
                            (r.category ?? '').trim().toLowerCase() === trimmed.toLowerCase()
                              ? { ...r, category: '' }
                              : r,
                          )
                        : prev,
                    );
                  }
                }}
              >
                <option value="">Auto (suggest)</option>
                {group.categories.map((cat) => (
                  <option key={cat} value={cat}>
                    {cat}
                  </option>
                ))}
              </select>
            </div>
          </div>

          <div className="field">
            <TagsAutocompleteInput
              id={`${idPrefix}-tags`}
              name="tags"
              label="Suggested Tags"
              value={flow.tagsText}
              availableTags={suggestedTags}
              placeholder="groceries, dining"
              disabled={saving || scanning}
              onChange={flow.setTagsText}
            />
          </div>

          <MetadataPairsEditor
            pairs={flow.metadataPairs}
            onChange={flow.setMetadataPairs}
            existingKeys={suggestedMetadataKeys}
            idPrefix={`${idPrefix}-meta`}
            disabled={saving || scanning}
          />

          <SplitEditor
            members={group.members}
            draft={flow.splitDraft}
            onChange={flow.handleSplitDraftChange}
            amountMinor={validation.parsedAmountMinor}
            currency={groupCurrency}
            paidByUserId={flow.paidBy}
            idPrefix={`${idPrefix}-split`}
            hideItemizedBody
          />

          {validation.isItemizedMode ? (
            <ReceiptItemizedEditor
              group={group}
              scan={scan}
              memberIds={flow.memberIds}
              groupCurrency={groupCurrency}
              curSym={curSym}
              curStep={curStep}
              curInputMode={curInputMode}
              idPrefix={idPrefix}
              category={flow.category}
              items={flow.items}
              setItems={flow.setItems}
              autoSwitchNote={flow.autoSwitchNote}
              setAutoSwitchNote={flow.setAutoSwitchNote}
              taxDollars={flow.taxDollars}
              setTaxDollars={flow.setTaxDollars}
              tipDollars={flow.tipDollars}
              setTipDollars={flow.setTipDollars}
              parsedItems={validation.parsedItems}
              parsedTaxMinor={validation.parsedTaxMinor}
              parsedTipMinor={validation.parsedTipMinor}
              validationError={validation.validationError}
              allocation={validation.allocation}
              saving={saving}
              scanning={scanning}
              onAddBlankItem={flow.addBlankItem}
              onAddBlankProportionalItem={flow.addBlankProportionalItem}
              onToggleMember={flow.toggleMember}
              onToggleSharedAll={flow.toggleSharedAll}
            />
          ) : (
            <ReceiptStoredItemsEditor
              group={group}
              scan={scan}
              splitMode={flow.splitDraft.mode}
              groupCurrency={groupCurrency}
              curSym={curSym}
              curStep={curStep}
              curInputMode={curInputMode}
              idPrefix={idPrefix}
              category={flow.category}
              items={flow.items}
              setItems={flow.setItems}
              autoSwitchNote={flow.autoSwitchNote}
              setAutoSwitchNote={flow.setAutoSwitchNote}
              taxDollars={flow.taxDollars}
              setTaxDollars={flow.setTaxDollars}
              tipDollars={flow.tipDollars}
              setTipDollars={flow.setTipDollars}
              parsedItems={validation.parsedItems}
              parsedTaxMinor={validation.parsedTaxMinor}
              parsedTipMinor={validation.parsedTipMinor}
              itemValidationError={validation.itemValidationError}
              saving={saving}
              scanning={scanning}
              onAddBlankItem={flow.addBlankItem}
              onAddBlankProportionalItem={flow.addBlankProportionalItem}
            />
          )}
        </div>
      </div>

      <DuplicateWarningBanner
        matches={flow.dupCheck.matches}
        currency={groupCurrency}
        confirmLabel="Save Anyway"
        blockedOnSubmit={flow.dupCheck.blockedOnSubmit}
        onReplace={flow.handleRequestReplace}
        replacingId={flow.replacingId}
        disabled={saving || scanning}
      />

      <div className="form-actions">
        {isQueueActive ? (
          <>
            <button type="button" className="btn" disabled={saving} onClick={onRequestClose}>
              Cancel Queue
            </button>
            <button
              type="button"
              className="btn"
              disabled={saving || scanning || flow.replacingId !== null}
              onClick={() => flow.advanceQueue('skipped')}
            >
              Skip
            </button>
          </>
        ) : (
          <button type="button" className="btn" disabled={saving} onClick={onRequestClose}>
            Cancel
          </button>
        )}
        <button
          type="submit"
          className="btn btn-primary"
          disabled={saving || scanning || flow.replacingId !== null}
        >
          {saving
            ? flow.dupCheck.checking
              ? 'Checking…'
              : 'Saving…'
            : flow.dupCheck.hasMatches
              ? 'Save Anyway'
              : isQueueActive && queueIndex + 1 < totalQueueLen
                ? validation.effectiveTotalMinor
                  ? `Save & Next (${formatMinor(validation.effectiveTotalMinor, groupCurrency)})`
                  : 'Save & Next'
                : validation.effectiveTotalMinor
                  ? `Save Expense (${formatMinor(validation.effectiveTotalMinor, groupCurrency)})`
                  : 'Save Expense'}
        </button>
      </div>
    </form>
  );
}
