import { useEffect, useRef, useState } from 'react';
import {
  type ExpenseDetailDTO,
  type GroupDetailDTO,
  type GroupMemberDTO,
  type LedgerResponse,
  type RecurringRuleDTO,
  type RefundDTO,
} from '../../api/client';
import { formatExpenseTitle, formatRefundTitle } from '../../lib/expenseLabel';
import type {
  LocalDeleteExpenseDraft,
  LocalEditExpenseDraft,
  LocalRefundDraft,
} from '../../lib/localDrafts';
import { normalizeCurrency } from '../../lib/money';
import {
  removeOfflineExpenseDetail,
  saveOfflineExpenseDetail,
} from '../../lib/offlineExpenseCache';
import type { TextSuggestionsData } from '../../lib/textSuggestions';
import { CopyLinkButton } from '../ui/CopyLinkButton';
import { buildDeleteExpenseDraftRecord } from './editExpenseDraftHelpers';
import { ItemDetailDialogs } from './ItemDetailDialogs';
import { ItemDetailEditForm } from './ItemDetailEditForm';
import { ItemDetailHeader } from './ItemDetailHeader';
import { isPdfReceiptAtt, normalizeReceiptAttachments } from './itemDetailHelpers';
import { ItemDetailLineItems } from './ItemDetailLineItems';
import { ItemDetailReceiptLightbox, ItemDetailReceipts } from './ItemDetailReceipts';
import { ItemDetailRefunds } from './ItemDetailRefunds';
import { ItemDetailSocial } from './ItemDetailSocial';
import { useExpenseDetailLoader } from './useExpenseDetailLoader';
import { useItemDetailActions } from './useItemDetailActions';
import { useItemDetailEdit } from './useItemDetailEdit';

interface ItemDetailViewProps {
  groupId: string;
  groupCurrency?: string;
  expenseId: string;
  focusRefundId?: string;
  members: GroupMemberDTO[];
  groupCategories: string[];
  groupCategoryIcons?: Record<string, string>;
  groupDefaultSplitMode?: GroupDetailDTO['default_split_mode'];
  groupDefaultSplitConfig?: GroupDetailDTO['default_split_config'];
  groupDefaultSplitLabel?: string;
  suggestedTags?: string[];
  suggestedMetadataKeys?: string[];
  textSuggestions?: TextSuggestionsData;
  recurringRules?: RecurringRuleDTO[];
  currentUserId: string;
  currentUserName: string;
  backLabel?: string;
  onBack: () => void;
  onDuplicate?: (expense: ExpenseDetailDTO) => void;
  onOpenRecurring?: (ruleId: string) => void;
  onConvertedToRefund?: (parentExpenseId: string, refundId?: string) => void;
  onMutated: () => void;
  refreshTick?: number;
  onEditingChange?: (editing: boolean) => void;
  offline?: boolean;
  cachedLedger?: LedgerResponse | null;
  reviewingEditDraft?: LocalEditExpenseDraft | null;
  onClearReviewingEditDraft?: () => void;
  onSaveRefundDraft?: (
    draft: LocalRefundDraft,
  ) => { ok: true } | { ok: false; error: string } | void;
  onSaveEditDraft?: (
    draft: LocalEditExpenseDraft,
  ) => { ok: true } | { ok: false; error: string } | void;
  onSaveDeleteDraft?: (
    draft: LocalDeleteExpenseDraft,
  ) => { ok: true } | { ok: false; error: string } | void;
  onDraftPosted?: (draftId: string) => void;
}

export function ItemDetailView({
  groupId,
  groupCurrency: groupCurrencyProp,
  expenseId,
  focusRefundId,
  members,
  groupCategories,
  groupCategoryIcons,
  groupDefaultSplitMode,
  groupDefaultSplitConfig,
  groupDefaultSplitLabel,
  suggestedTags = [],
  suggestedMetadataKeys = [],
  textSuggestions,
  recurringRules = [],
  currentUserId,
  currentUserName,
  backLabel = 'Back to Ledger',
  onBack,
  onDuplicate,
  onOpenRecurring,
  onConvertedToRefund,
  onMutated,
  refreshTick = 0,
  onEditingChange,
  offline = false,
  cachedLedger = null,
  reviewingEditDraft = null,
  onClearReviewingEditDraft,
  onSaveRefundDraft,
  onSaveEditDraft,
  onSaveDeleteDraft,
  onDraftPosted,
}: ItemDetailViewProps) {
  const [detail, setDetail] = useState<ExpenseDetailDTO | null>(null);
  const [offlineSource, setOfflineSource] = useState<'cache' | 'summary' | null>(null);
  const [loading, setLoading] = useState(true);
  const [loadError, setLoadError] = useState('');
  const [actionError, setActionError] = useState('');
  const [draftSavedNotice, setDraftSavedNotice] = useState('');
  const lastScrolledRefundRef = useRef<string | null>(null);
  const appliedReviewDraftKeyRef = useRef<string | null>(null);
  const refreshSeqRef = useRef(0);

  // Guard async handlers against stale groupId/expenseId switches or unmounts.
  const contextKey = `${groupId}:${expenseId}`;
  const activeKeyRef = useRef(contextKey);
  activeKeyRef.current = contextKey;

  const groupCurrency = normalizeCurrency(detail?.currency ?? groupCurrencyProp);
  const linkedRuleId = detail?.recurring_rule_id ?? '';

  const [addRefundOpen, setAddRefundOpen] = useState(false);
  const [convertToRefundOpen, setConvertToRefundOpen] = useState(false);
  const [lightboxTarget, setLightboxTarget] = useState<
    { kind: 'expense' } | { kind: 'refund'; refundId: string } | null
  >(null);
  const [receiptModalIdx, setReceiptModalIdx] = useState(0);
  const [failedAttachmentIds, setFailedAttachmentIds] = useState<Record<string, boolean>>({});
  const [createRecurringOpen, setCreateRecurringOpen] = useState(false);

  const edit = useItemDetailEdit({
    groupId,
    groupCurrencyProp,
    groupCurrency,
    expenseId,
    contextKey,
    activeKeyRef,
    detail,
    setDetail,
    members,
    currentUserId,
    offline,
    offlineSummaryFallback: offlineSource === 'summary',
    reviewingEditDraft,
    onClearReviewingEditDraft,
    onSaveEditDraft: onSaveEditDraft
      ? (draft) => {
          const res = onSaveEditDraft(draft);
          if (!res || res.ok) {
            setDraftSavedNotice(
              'Edit draft saved — open Drafts on the ledger to review and post when ready.',
            );
          }
          return res;
        }
      : undefined,
    onDraftPosted,
    setActionError,
    onMutated,
    onBack,
    onEditingChange,
  });

  const actions = useItemDetailActions({
    groupId,
    expenseId,
    contextKey,
    activeKeyRef,
    refreshSeqRef,
    detail,
    setDetail,
    linkedRuleId,
    recurringRules,
    offline,
    setActionError,
    closeEditMode: edit.closeEditMode,
    onMutated,
  });

  // Persist live/mutated details cleanly after commit (never inside a React setState updater).
  useEffect(() => {
    if (!detail || detail.id !== expenseId || detail.group_id !== groupId) {
      return;
    }
    if (detail.deleted_at) {
      removeOfflineExpenseDetail(currentUserId, groupId, detail.id);
    } else if (!offline && offlineSource === null) {
      saveOfflineExpenseDetail(currentUserId, groupId, detail);
    }
  }, [detail, currentUserId, groupId, expenseId, offline, offlineSource]);

  const { resetActionState } = actions;
  const { resetEditState, isEditingRef, openEditFromDraft } = edit;

  useExpenseDetailLoader({
    groupId,
    expenseId,
    currentUserId,
    offline,
    cachedLedger,
    members,
    groupCurrencyProp,
    refreshTick,
    activeKeyRef,
    refreshSeqRef,
    isEditingRef,
    setDetail,
    setOfflineSource,
    setLoading,
    setLoadError,
    resetActionState,
    resetEditState,
    onResetViewState: () => {
      setDraftSavedNotice('');
      setAddRefundOpen(false);
      setConvertToRefundOpen(false);
      setCreateRecurringOpen(false);
      setReceiptModalIdx(0);
      setLightboxTarget(null);
      setFailedAttachmentIds({});
      setActionError('');
    },
  });

  useEffect(() => {
    if (!focusRefundId) {
      lastScrolledRefundRef.current = null;
      return;
    }
    if (!detail) {
      return;
    }
    const targetKey = `${detail.id}:${focusRefundId}`;
    if (lastScrolledRefundRef.current === targetKey) {
      return;
    }
    if (!detail.refunds.some((r) => r.id === focusRefundId)) {
      return;
    }
    const el = document.getElementById(`refund-${focusRefundId}`);
    if (!el) {
      return;
    }
    lastScrolledRefundRef.current = targetKey;
    const prefersReduced =
      typeof window !== 'undefined' &&
      window.matchMedia?.('(prefers-reduced-motion: reduce)').matches;
    el.scrollIntoView({ behavior: prefersReduced ? 'auto' : 'smooth', block: 'center' });
  }, [focusRefundId, detail]);

  useEffect(() => {
    if (
      !reviewingEditDraft ||
      !detail ||
      loading ||
      reviewingEditDraft.expenseId !== detail.id ||
      reviewingEditDraft.groupId !== groupId
    ) {
      return;
    }
    const reviewKey = `${reviewingEditDraft.id}:${reviewingEditDraft.updatedAt}:${detail.id}`;
    if (appliedReviewDraftKeyRef.current === reviewKey) {
      return;
    }
    appliedReviewDraftKeyRef.current = reviewKey;
    openEditFromDraft(detail, reviewingEditDraft);
  }, [reviewingEditDraft, detail, loading, groupId, openEditFromDraft]);

  const attachmentKey = detail
    ? [
        detail.deleted_at ?? '',
        detail.receipt_uri ?? '',
        (detail.receipt_attachments ?? []).map((a) => a.receipt_uri).join(','),
        detail.refunds
          .map(
            (r) =>
              `${r.id}:${r.deleted_at ?? ''}:${r.receipt_uri ?? ''}:${(r.receipt_attachments ?? []).map((a) => a.receipt_uri).join(',')}`,
          )
          .join('|'),
      ].join('::')
    : '';

  useEffect(() => {
    setFailedAttachmentIds({});
  }, [attachmentKey]);

  useEffect(() => {
    if (!lightboxTarget || !detail) {
      return;
    }
    if (lightboxTarget.kind === 'expense') {
      const hasImages = normalizeReceiptAttachments(detail).some((a) => !isPdfReceiptAtt(a));
      if (detail.deleted_at || !hasImages) {
        setLightboxTarget(null);
      }
      return;
    }
    const targetRefund = detail.refunds.find((r) => r.id === lightboxTarget.refundId);
    const hasImages = targetRefund
      ? normalizeReceiptAttachments(targetRefund).some((a) => !isPdfReceiptAtt(a))
      : false;
    if (!targetRefund || targetRefund.deleted_at || !hasImages) {
      setLightboxTarget(null);
    }
  }, [detail, lightboxTarget]);

  if (loading) {
    return (
      <section className="card detail-card">
        <button type="button" className="btn btn-sm" onClick={onBack}>
          ← {backLabel}
        </button>
        <p className="muted">Loading expense details…</p>
      </section>
    );
  }

  if (loadError || !detail) {
    return (
      <section className="card detail-card">
        <button type="button" className="btn btn-sm" onClick={onBack}>
          ← {backLabel}
        </button>
        <div className="alert alert-danger" role="alert">
          {loadError || 'Expense not found.'}
        </div>
      </section>
    );
  }

  const isDeleted = Boolean(detail.deleted_at);
  const convertedRefundId = (detail.metadata?.converted_to_refund_id ?? '').trim();
  const convertedParentExpenseId = (detail.metadata?.converted_to_parent_expense_id ?? '').trim();
  const hasFullRefund = detail.refunds.some((r) => r.mode === 'full');
  const totalRefundedMinor = detail.refunds.reduce((sum, r) => sum + r.amount_minor, 0);
  const isFullyRefunded =
    hasFullRefund || (detail.amount_minor > 0 && totalRefundedMinor >= detail.amount_minor);
  const metadataEntries = Object.entries(detail.metadata).filter(
    ([k]) => k !== 'converted_to_refund_id' && k !== 'converted_to_parent_expense_id',
  );
  const memberNameById = Object.fromEntries(members.map((m) => [m.id, m.name]));

  const categoryList = groupCategories.length > 0 ? groupCategories : ['Other'];
  const isArchivedCategory =
    Boolean(detail.category) &&
    !categoryList.some((c) => c.toLowerCase() === detail.category.toLowerCase());
  const expenseTitle = formatExpenseTitle(detail.payee, detail.description);
  const linkedRule = linkedRuleId
    ? (recurringRules.find((r) => r.id === linkedRuleId) ??
      (actions.lastLinkedRule?.id === linkedRuleId ? actions.lastLinkedRule : undefined))
    : undefined;
  const linkedRuleTitle = linkedRule
    ? formatExpenseTitle(linkedRule.payee, linkedRule.description)
    : 'Recurring rule';

  return (
    <div className="stack-md">
      <div className="detail-nav">
        <button
          type="button"
          className="btn btn-sm"
          disabled={edit.saving}
          onClick={edit.handleRequestBack}
        >
          ← {backLabel}
        </button>
        <CopyLinkButton
          target={{ kind: 'expense', groupId, expenseId }}
          ariaLabel={`Copy link to expense ${formatExpenseTitle(detail.payee, detail.description)}`}
        />
      </div>

      <article className="card detail-card">
        <ItemDetailHeader
          detail={detail}
          groupCurrency={groupCurrency}
          members={members}
          groupCategoryIcons={groupCategoryIcons}
          recurringRules={recurringRules}
          currentUserId={currentUserId}
          isDeleted={isDeleted}
          isEditing={edit.isEditing}
          isFullyRefunded={isFullyRefunded}
          convertedRefundId={convertedRefundId}
          metadataEntries={metadataEntries}
          linkedRuleId={linkedRuleId}
          linkedRuleTitle={linkedRuleTitle}
          recurringPickerOpen={actions.recurringPickerOpen}
          selectedRuleId={actions.selectedRuleId}
          mutatingRecurringLink={actions.mutatingRecurringLink}
          mutatingDelete={actions.mutatingDelete}
          offline={offline}
          onOpenRecurring={onOpenRecurring}
          onOpenRecurringPicker={(initialRuleId) => {
            actions.setSelectedRuleId(initialRuleId);
            actions.setRecurringPickerOpen(true);
          }}
          onCloseRecurringPicker={() => actions.setRecurringPickerOpen(false)}
          onSelectedRuleIdChange={actions.setSelectedRuleId}
          onLinkRule={() => void actions.handleLinkRule()}
          onRequestUnlinkRule={() => {
            actions.setUnlinkRuleError('');
            actions.setConfirmUnlinkRuleOpen(true);
          }}
          onOpenCreateRecurring={() => setCreateRecurringOpen(true)}
          onOpenConvertToRefund={() => setConvertToRefundOpen(true)}
          onOpenAddRefund={() => setAddRefundOpen(true)}
          onDuplicate={onDuplicate}
          onStartEdit={edit.startEdit}
          onDeleteOrRestore={() => void actions.handleDeleteOrRestore()}
          onRequestDeleteExpense={() => {
            actions.setDeleteExpenseError('');
            actions.setConfirmDeleteExpenseOpen(true);
          }}
        />

        {offline && (
          <div className="alert alert-warn" role="status" aria-live="polite">
            {offlineSource === 'summary'
              ? 'Offline (cached summary) — full line items, comments, and receipts require a connection. You can still draft an edit, refund, or delete.'
              : 'Offline (cached details) — comments, reactions, and receipts require a connection. You can still draft an edit, refund, or delete.'}
          </div>
        )}

        {draftSavedNotice && (
          <div className="alert alert-ok" role="status" aria-live="polite">
            {draftSavedNotice}
          </div>
        )}

        {isDeleted && convertedRefundId && (
          <div className="alert" role="status">
            This expense was converted into a linked refund (
            <span className="mono">{convertedRefundId}</span>) and cannot be restored.
            {convertedParentExpenseId && (
              <>
                {' '}
                <a
                  href={`/groups/${encodeURIComponent(groupId)}/expenses/${encodeURIComponent(convertedParentExpenseId)}?refund=${encodeURIComponent(convertedRefundId)}`}
                  className="convert-refund-parent-link"
                  onClick={(e) => {
                    if (
                      onConvertedToRefund &&
                      !e.metaKey &&
                      !e.ctrlKey &&
                      !e.shiftKey &&
                      !e.altKey
                    ) {
                      e.preventDefault();
                      onConvertedToRefund(convertedParentExpenseId, convertedRefundId);
                    }
                  }}
                >
                  View linked refund on parent expense →
                </a>
              </>
            )}
          </div>
        )}

        {actionError && (
          <div className="alert alert-danger" role="alert">
            {actionError}
          </div>
        )}

        {edit.isEditing && (
          <ItemDetailEditForm
            detail={detail}
            groupCurrency={groupCurrency}
            members={members}
            categoryList={categoryList}
            isArchivedCategory={isArchivedCategory}
            groupCategoryIcons={groupCategoryIcons}
            groupDefaultSplitMode={groupDefaultSplitMode}
            groupDefaultSplitConfig={groupDefaultSplitConfig}
            groupDefaultSplitLabel={groupDefaultSplitLabel}
            suggestedTags={suggestedTags}
            suggestedMetadataKeys={suggestedMetadataKeys}
            textSuggestions={textSuggestions}
            currentUserId={currentUserId}
            offline={offline}
            saving={edit.saving}
            actionError={actionError}
            setActionError={setActionError}
            editPayee={edit.editPayee}
            setEditPayee={edit.setEditPayee}
            editDesc={edit.editDesc}
            setEditDesc={edit.setEditDesc}
            editMissingName={edit.editMissingName}
            setEditMissingName={edit.setEditMissingName}
            editPayeeRef={edit.editPayeeRef}
            editDate={edit.editDate}
            setEditDate={edit.setEditDate}
            editCurrency={edit.editCurrency}
            onEditCurrencyChange={edit.handleEditCurrencyChange}
            editManualRate={edit.editManualRate}
            setEditManualRate={edit.setEditManualRate}
            editDollars={edit.editDollars}
            setEditDollars={edit.setEditDollars}
            editPaidBy={edit.editPaidBy}
            setEditPaidBy={edit.setEditPaidBy}
            editCategory={edit.editCategory}
            setEditCategory={edit.setEditCategory}
            editIcon={edit.editIcon}
            setEditIcon={edit.setEditIcon}
            editTags={edit.editTags}
            setEditTags={edit.setEditTags}
            editMetadataPairs={edit.editMetadataPairs}
            setEditMetadataPairs={edit.setEditMetadataPairs}
            editSplit={edit.editSplit}
            setEditSplit={edit.setEditSplit}
            editIsForeign={edit.editIsForeign}
            editFx={edit.editFx}
            isItemized={edit.isItemized}
            itemizedTotal={edit.itemizedTotal}
            editInputAmountMinor={edit.editInputAmountMinor}
            editAmountMinor={edit.editAmountMinor}
            editDiffersFromSnapshot={edit.editDiffersFromSnapshot}
            revertNotice={edit.revertNotice}
            draftReviewNotice={edit.draftReviewNotice}
            draftReviewNoticeIsConflict={edit.draftReviewNoticeIsConflict}
            isReviewingDraft={Boolean(reviewingEditDraft)}
            preview={edit.preview}
            previewNote={edit.previewNote}
            onRevertToSettled={edit.handleRevertToSettled}
            onSubmit={edit.handleSaveEdit}
            onSaveDraft={onSaveEditDraft ? edit.handleSaveEditDraft : undefined}
            onRequestCancel={edit.handleRequestCancelEdit}
            aiReviewPanel={edit.aiReviewPanel}
          />
        )}

        <ItemDetailReceipts
          detail={detail}
          isDeleted={isDeleted}
          offline={offline}
          uploadingReceipt={actions.uploadingExpenseReceipt}
          removingReceipt={actions.removingExpenseReceipt}
          receiptError={actions.expenseReceiptError}
          failedAttachmentIds={failedAttachmentIds}
          onAttachmentError={(attachmentId) =>
            setFailedAttachmentIds((prev) => ({
              ...prev,
              [attachmentId]: true,
            }))
          }
          onOpenLightbox={(imageIndex) => {
            setReceiptModalIdx(imageIndex);
            setLightboxTarget({ kind: 'expense' });
          }}
          onAttachReceipts={(files) => void actions.handleAttachExpenseReceipts(files)}
          onRequestRemoveReceipt={(att, idx) => {
            actions.setRemoveExpenseReceiptError('');
            actions.setPendingRemoveExpenseReceipt({ att, idx });
          }}
        />

        <ItemDetailLineItems
          detail={detail}
          groupCurrency={groupCurrency}
          groupCategoryIcons={groupCategoryIcons}
          memberNameById={memberNameById}
        />

        <ItemDetailRefunds
          groupId={groupId}
          expenseId={expenseId}
          detail={detail}
          groupCurrency={groupCurrency}
          currentUserId={currentUserId}
          memberNameById={memberNameById}
          focusRefundId={focusRefundId}
          offline={offline}
          mutatingRefundIds={actions.mutatingRefundIds}
          uploadingRefundReceiptIds={actions.uploadingRefundReceiptIds}
          refundReceiptErrors={actions.refundReceiptErrors}
          failedAttachmentIds={failedAttachmentIds}
          onAttachmentError={(attachmentId) =>
            setFailedAttachmentIds((prev) => ({
              ...prev,
              [attachmentId]: true,
            }))
          }
          onOpenRefundLightbox={(refund: RefundDTO, imageIndex: number) => {
            setReceiptModalIdx(imageIndex);
            setLightboxTarget({ kind: 'refund', refundId: refund.id });
          }}
          onAttachRefundReceipts={(refund, files) =>
            void actions.handleAttachRefundReceipts(refund, files)
          }
          onRequestRemoveRefundReceipt={(refund, att, idx) => {
            actions.setRemoveRefundReceiptError('');
            actions.setPendingRemoveRefundReceipt({ refund, att, idx });
          }}
          onConfirmRefund={actions.handleConfirmRefund}
          onRequestDeleteRefund={(ref) => {
            actions.setDeleteRefundError('');
            actions.setPendingDeleteRefund(ref);
          }}
        />

        <ItemDetailSocial
          detail={detail}
          members={members}
          memberNameById={memberNameById}
          groupCurrency={groupCurrency}
          currentUserName={currentUserName}
          offline={offline}
          commentText={actions.commentText}
          onCommentTextChange={actions.setCommentText}
          postingComment={actions.postingComment}
          onPostComment={actions.handlePostComment}
          onToggleReaction={actions.handleToggleReaction}
        />
      </article>

      <ItemDetailDialogs
        groupId={groupId}
        groupCurrency={groupCurrency}
        detail={detail}
        members={members}
        categoryList={categoryList}
        groupCategoryIcons={groupCategoryIcons}
        suggestedTags={suggestedTags}
        currentUserId={currentUserId}
        isDeleted={isDeleted}
        expenseTitle={expenseTitle}
        linkedRuleId={linkedRuleId}
        linkedRuleTitle={linkedRuleTitle}
        offline={offline}
        offlineSummaryFallback={offlineSource === 'summary'}
        addRefundOpen={addRefundOpen}
        onCloseAddRefund={() => setAddRefundOpen(false)}
        onSaveRefundDraft={
          onSaveRefundDraft
            ? (draft) => {
                const res = onSaveRefundDraft(draft);
                if (!res || res.ok) {
                  setAddRefundOpen(false);
                  setDraftSavedNotice(
                    'Refund draft saved — open Drafts on the ledger to review and post when ready.',
                  );
                }
                return res;
              }
            : undefined
        }
        onRefundCreated={() => {
          setAddRefundOpen(false);
          if (!offline) {
            onMutated();
            void actions.refreshDetail();
          }
        }}
        convertToRefundOpen={convertToRefundOpen}
        onCloseConvertToRefund={() => setConvertToRefundOpen(false)}
        onMutated={onMutated}
        onConvertedToRefund={onConvertedToRefund}
        onRefreshDetail={() => void actions.refreshDetail()}
        createRecurringOpen={createRecurringOpen}
        onCloseCreateRecurring={() => setCreateRecurringOpen(false)}
        onRecurringCreated={({ rule, linkedExpense }) => {
          setCreateRecurringOpen(false);
          if (linkedExpense) {
            actions.setLastLinkedRule(rule);
            setDetail(linkedExpense);
          } else {
            void actions.refreshDetail();
          }
          onMutated();
        }}
        confirmDeleteExpenseOpen={actions.confirmDeleteExpenseOpen}
        mutatingDelete={actions.mutatingDelete}
        deleteExpenseError={actions.deleteExpenseError}
        onConfirmDeleteExpense={actions.handleDeleteOrRestore}
        onSaveDeleteDraft={
          onSaveDeleteDraft
            ? () => {
                const record = buildDeleteExpenseDraftRecord({
                  groupId,
                  expense: detail,
                  currency: groupCurrency,
                  fromOfflineSummary: offlineSource === 'summary',
                });
                const res = onSaveDeleteDraft(record);
                if (res && !res.ok) {
                  actions.setDeleteExpenseError(res.error);
                  return;
                }
                actions.setConfirmDeleteExpenseOpen(false);
                actions.setDeleteExpenseError('');
                setDraftSavedNotice(
                  'Delete draft saved — open Drafts on the ledger to review and confirm when ready.',
                );
              }
            : undefined
        }
        onCancelDeleteExpense={() => {
          actions.setConfirmDeleteExpenseOpen(false);
          actions.setDeleteExpenseError('');
        }}
        pendingDeleteRefund={actions.pendingDeleteRefund}
        mutatingRefundIds={actions.mutatingRefundIds}
        deleteRefundError={actions.deleteRefundError}
        onConfirmDeleteRefund={(refundId) => void actions.handleDeleteRefund(refundId)}
        onCancelDeleteRefund={() => {
          actions.setPendingDeleteRefund(null);
          actions.setDeleteRefundError('');
        }}
        pendingRemoveExpenseReceipt={actions.pendingRemoveExpenseReceipt}
        removingExpenseReceipt={actions.removingExpenseReceipt}
        removeExpenseReceiptError={actions.removeExpenseReceiptError}
        onConfirmRemoveExpenseReceipt={() => void actions.handleConfirmRemoveExpenseReceipt()}
        onCancelRemoveExpenseReceipt={() => {
          actions.setPendingRemoveExpenseReceipt(null);
          actions.setRemoveExpenseReceiptError('');
        }}
        pendingRemoveRefundReceipt={actions.pendingRemoveRefundReceipt}
        removingRefundReceipt={actions.removingRefundReceipt}
        removeRefundReceiptError={actions.removeRefundReceiptError}
        onConfirmRemoveRefundReceipt={() => void actions.handleConfirmRemoveRefundReceipt()}
        onCancelRemoveRefundReceipt={() => {
          actions.setPendingRemoveRefundReceipt(null);
          actions.setRemoveRefundReceiptError('');
        }}
        confirmUnlinkRuleOpen={actions.confirmUnlinkRuleOpen}
        mutatingRecurringLink={actions.mutatingRecurringLink}
        unlinkRuleError={actions.unlinkRuleError}
        onConfirmUnlinkRule={actions.handleUnlinkRule}
        onCancelUnlinkRule={() => {
          actions.setConfirmUnlinkRuleOpen(false);
          actions.setUnlinkRuleError('');
        }}
        pendingDiscardAction={edit.pendingDiscardAction}
        onKeepEditing={() => edit.setPendingDiscardAction(null)}
        onDiscardChanges={() => {
          const action = edit.pendingDiscardAction;
          edit.closeEditMode();
          if (action === 'back') {
            onBack();
          }
        }}
      />

      {(() => {
        const activeRefund =
          lightboxTarget?.kind === 'refund'
            ? detail.refunds.find((r) => r.id === lightboxTarget.refundId)
            : undefined;
        const activeLightbox =
          lightboxTarget?.kind === 'expense'
            ? {
                attachments: normalizeReceiptAttachments(detail),
                subtitle: expenseTitle,
                disabled: isDeleted,
              }
            : activeRefund
              ? {
                  attachments: normalizeReceiptAttachments(activeRefund),
                  subtitle: formatRefundTitle(activeRefund.description, expenseTitle),
                  disabled: Boolean(activeRefund.deleted_at),
                }
              : null;
        return (
          <ItemDetailReceiptLightbox
            attachments={activeLightbox?.attachments ?? []}
            subtitle={activeLightbox?.subtitle ?? expenseTitle}
            disabled={activeLightbox?.disabled ?? true}
            open={activeLightbox !== null}
            activeIdx={receiptModalIdx}
            failedAttachmentIds={failedAttachmentIds}
            onClose={() => setLightboxTarget(null)}
            onPrev={() => setReceiptModalIdx((i) => Math.max(0, i - 1))}
            onNext={(maxIdx) => setReceiptModalIdx((i) => Math.min(maxIdx, i + 1))}
            onAttachmentError={(attachmentId, isSingleImage) => {
              setFailedAttachmentIds((prev) => ({
                ...prev,
                [attachmentId]: true,
              }));
              if (isSingleImage) {
                setLightboxTarget(null);
              }
            }}
          />
        );
      })()}
    </div>
  );
}
