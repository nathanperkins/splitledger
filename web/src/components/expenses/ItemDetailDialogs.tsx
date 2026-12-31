import {
  type ExpenseDetailDTO,
  type GroupMemberDTO,
  type ReceiptAttachmentDTO,
  type RecurringRuleDTO,
  type RefundDTO,
} from '../../api/client';
import { formatRefundTitle } from '../../lib/expenseLabel';
import type { LocalRefundDraft } from '../../lib/localDrafts';
import { formatMinor, type SupportedCurrency } from '../../lib/money';
import { createLazyModule, LazyBoundary } from '../ui/LazyBoundary';
import { ConfirmDialog, DiscardChangesDialog } from '../ui/ConfirmDialog';

const addRefundDialogLazy = createLazyModule(() =>
  import('./AddRefundDialog').then((m) => ({ default: m.AddRefundDialog })),
);
const convertToRefundDialogLazy = createLazyModule(() =>
  import('./ConvertToRefundDialog').then((m) => ({ default: m.ConvertToRefundDialog })),
);
const createRecurringDialogLazy = createLazyModule(() =>
  import('../recurring/CreateRecurringDialog').then((m) => ({ default: m.CreateRecurringDialog })),
);

const AddRefundDialog = addRefundDialogLazy.Component;
const ConvertToRefundDialog = convertToRefundDialogLazy.Component;
const CreateRecurringDialog = createRecurringDialogLazy.Component;

interface ItemDetailDialogsProps {
  groupId: string;
  groupCurrency: SupportedCurrency;
  detail: ExpenseDetailDTO;
  members: GroupMemberDTO[];
  categoryList: string[];
  groupCategoryIcons?: Record<string, string>;
  suggestedTags: string[];
  currentUserId: string;
  isDeleted: boolean;
  expenseTitle: string;
  linkedRuleId: string;
  linkedRuleTitle: string;
  offline: boolean;
  offlineSummaryFallback?: boolean;
  addRefundOpen: boolean;
  onCloseAddRefund: () => void;
  onRefundCreated: () => void;
  onSaveRefundDraft?: (
    draft: LocalRefundDraft,
  ) => { ok: true } | { ok: false; error: string } | void;
  convertToRefundOpen: boolean;
  onCloseConvertToRefund: () => void;
  onMutated: () => void;
  onConvertedToRefund?: (parentExpenseId: string, refundId?: string) => void;
  onRefreshDetail: () => void;
  createRecurringOpen: boolean;
  onCloseCreateRecurring: () => void;
  onRecurringCreated: (result: {
    rule: RecurringRuleDTO;
    linkedExpense?: ExpenseDetailDTO | null;
  }) => void;
  confirmDeleteExpenseOpen: boolean;
  mutatingDelete: boolean;
  deleteExpenseError: string;
  onConfirmDeleteExpense: () => void;
  onSaveDeleteDraft?: () => void;
  onCancelDeleteExpense: () => void;
  pendingDeleteRefund: ExpenseDetailDTO['refunds'][number] | null;
  mutatingRefundIds: Set<string>;
  deleteRefundError: string;
  onConfirmDeleteRefund: (refundId: string) => void;
  onCancelDeleteRefund: () => void;
  pendingRemoveExpenseReceipt: { att: ReceiptAttachmentDTO; idx: number } | null;
  removingExpenseReceipt: boolean;
  removeExpenseReceiptError: string;
  onConfirmRemoveExpenseReceipt: () => void;
  onCancelRemoveExpenseReceipt: () => void;
  pendingRemoveRefundReceipt: { refund: RefundDTO; att: ReceiptAttachmentDTO; idx: number } | null;
  removingRefundReceipt: boolean;
  removeRefundReceiptError: string;
  onConfirmRemoveRefundReceipt: () => void;
  onCancelRemoveRefundReceipt: () => void;
  confirmUnlinkRuleOpen: boolean;
  mutatingRecurringLink: boolean;
  unlinkRuleError: string;
  onConfirmUnlinkRule: () => void;
  onCancelUnlinkRule: () => void;
  pendingDiscardAction: 'cancel' | 'back' | null;
  onKeepEditing: () => void;
  onDiscardChanges: () => void;
}

export function ItemDetailDialogs({
  groupId,
  groupCurrency,
  detail,
  members,
  categoryList,
  groupCategoryIcons,
  suggestedTags,
  currentUserId,
  isDeleted,
  expenseTitle,
  linkedRuleId,
  linkedRuleTitle,
  offline,
  offlineSummaryFallback = false,
  addRefundOpen,
  onCloseAddRefund,
  onRefundCreated,
  onSaveRefundDraft,
  convertToRefundOpen,
  onCloseConvertToRefund,
  onMutated,
  onConvertedToRefund,
  onRefreshDetail,
  createRecurringOpen,
  onCloseCreateRecurring,
  onRecurringCreated,
  confirmDeleteExpenseOpen,
  mutatingDelete,
  deleteExpenseError,
  onConfirmDeleteExpense,
  onSaveDeleteDraft,
  onCancelDeleteExpense,
  pendingDeleteRefund,
  mutatingRefundIds,
  deleteRefundError,
  onConfirmDeleteRefund,
  onCancelDeleteRefund,
  pendingRemoveExpenseReceipt,
  removingExpenseReceipt,
  removeExpenseReceiptError,
  onConfirmRemoveExpenseReceipt,
  onCancelRemoveExpenseReceipt,
  pendingRemoveRefundReceipt,
  removingRefundReceipt,
  removeRefundReceiptError,
  onConfirmRemoveRefundReceipt,
  onCancelRemoveRefundReceipt,
  confirmUnlinkRuleOpen,
  mutatingRecurringLink,
  unlinkRuleError,
  onConfirmUnlinkRule,
  onCancelUnlinkRule,
  pendingDiscardAction,
  onKeepEditing,
  onDiscardChanges,
}: ItemDetailDialogsProps) {
  return (
    <>
      {addRefundOpen && (
        <LazyBoundary
          dialogTitle="Add Refund"
          loadingLabel="Loading refund form…"
          errorLabel="the refund dialog"
          onReset={addRefundDialogLazy.reset}
          onCloseDialog={onCloseAddRefund}
        >
          <AddRefundDialog
            open={addRefundOpen}
            onClose={onCloseAddRefund}
            groupId={groupId}
            expense={detail}
            members={members}
            currentUserId={currentUserId}
            offline={offline}
            offlineSummaryFallback={offlineSummaryFallback}
            onSaveDraft={onSaveRefundDraft}
            onCreated={onRefundCreated}
          />
        </LazyBoundary>
      )}

      {convertToRefundOpen && !isDeleted && detail.refunds.length === 0 && (
        <LazyBoundary
          dialogTitle="Convert to Refund"
          loadingLabel="Loading refund conversion…"
          errorLabel="the refund conversion dialog"
          onReset={convertToRefundDialogLazy.reset}
          onCloseDialog={onCloseConvertToRefund}
        >
          <ConvertToRefundDialog
            open={convertToRefundOpen && !isDeleted && detail.refunds.length === 0}
            onClose={onCloseConvertToRefund}
            groupId={groupId}
            expense={detail}
            members={members}
            onConverted={(result) => {
              onCloseConvertToRefund();
              onMutated();
              if (onConvertedToRefund) {
                onConvertedToRefund(result.parent_expense_id, result.refund_id || undefined);
              } else {
                onRefreshDetail();
              }
            }}
          />
        </LazyBoundary>
      )}

      {createRecurringOpen && (
        <LazyBoundary
          dialogTitle="Make Recurring"
          loadingLabel="Loading recurring bill form…"
          errorLabel="the recurring bill dialog"
          onReset={createRecurringDialogLazy.reset}
          onCloseDialog={onCloseCreateRecurring}
        >
          <CreateRecurringDialog
            open={createRecurringOpen}
            onClose={onCloseCreateRecurring}
            groupId={groupId}
            groupCurrency={groupCurrency}
            members={members}
            groupCategories={categoryList}
            groupCategoryIcons={groupCategoryIcons}
            suggestedTags={suggestedTags}
            currentUserId={currentUserId}
            sourceExpense={detail}
            onCreated={onRecurringCreated}
          />
        </LazyBoundary>
      )}

      <ConfirmDialog
        open={confirmDeleteExpenseOpen && !isDeleted}
        title={offline ? 'Save delete draft?' : 'Delete expense?'}
        description={
          <>
            {offline ? 'Stage deletion of ' : 'Delete '}
            <strong>{expenseTitle}</strong> ({formatMinor(detail.amount_minor, groupCurrency)})?{' '}
            {offline
              ? 'Nothing is deleted until you review live status and confirm online.'
              : detail.latest_snapshot || detail.settlement_status === 'settled'
                ? 'Because this expense is already settled, deleting it will create an adjustment/reversal in the open cycle.'
                : detail.settlement_status === 'partially_settled'
                  ? 'Because this expense is partially settled, deleting it will create an adjustment/reversal in the open cycle.'
                  : 'This will remove the expense and update group balances.'}{' '}
            {!offline && 'You can restore it afterwards.'}
          </>
        }
        confirmLabel={offline ? 'Save Delete Draft' : 'Delete Expense'}
        confirmVariant="danger"
        busy={mutatingDelete}
        busyLabel="Deleting…"
        secondaryLabel={!offline && onSaveDeleteDraft ? 'Save as Draft' : undefined}
        onSecondary={!offline ? onSaveDeleteDraft : undefined}
        error={deleteExpenseError}
        onConfirm={offline && onSaveDeleteDraft ? onSaveDeleteDraft : onConfirmDeleteExpense}
        onCancel={onCancelDeleteExpense}
      />

      <ConfirmDialog
        open={pendingDeleteRefund !== null}
        title="Delete refund?"
        description={
          pendingDeleteRefund ? (
            <>
              Delete{' '}
              <strong>{formatRefundTitle(pendingDeleteRefund.description, expenseTitle)}</strong> (
              {formatMinor(pendingDeleteRefund.amount_minor, groupCurrency)})?{' '}
              {pendingDeleteRefund.status === 'pending'
                ? 'This will remove the pending refund from this expense.'
                : 'This will remove the refund credit from the group balance.'}{' '}
              You can restore it from the Activity Log undo if needed.
            </>
          ) : null
        }
        confirmLabel="Delete Refund"
        confirmVariant="danger"
        busy={pendingDeleteRefund ? mutatingRefundIds.has(pendingDeleteRefund.id) : false}
        busyLabel="Deleting…"
        confirmDisabled={offline}
        confirmDisabledTitle="Requires an internet connection"
        error={deleteRefundError}
        onConfirm={() => {
          if (pendingDeleteRefund) {
            onConfirmDeleteRefund(pendingDeleteRefund.id);
          }
        }}
        onCancel={onCancelDeleteRefund}
      />

      <ConfirmDialog
        open={pendingRemoveExpenseReceipt !== null && !isDeleted}
        title="Remove receipt?"
        description={
          pendingRemoveExpenseReceipt ? (
            <>
              Remove receipt page {pendingRemoveExpenseReceipt.idx + 1} from{' '}
              <strong>{expenseTitle}</strong>? Amounts, splits, and balances will not change.
            </>
          ) : null
        }
        confirmLabel="Remove Receipt"
        confirmVariant="danger"
        busy={removingExpenseReceipt}
        busyLabel="Removing…"
        confirmDisabled={offline}
        confirmDisabledTitle="Requires an internet connection"
        error={removeExpenseReceiptError}
        onConfirm={onConfirmRemoveExpenseReceipt}
        onCancel={onCancelRemoveExpenseReceipt}
      />

      <ConfirmDialog
        open={pendingRemoveRefundReceipt !== null}
        title="Remove refund receipt?"
        description={
          pendingRemoveRefundReceipt ? (
            <>
              Remove receipt page {pendingRemoveRefundReceipt.idx + 1} from{' '}
              <strong>
                {formatRefundTitle(pendingRemoveRefundReceipt.refund.description, expenseTitle)}
              </strong>
              ? Refund amounts, balances, and snapshots will not change.
            </>
          ) : null
        }
        confirmLabel="Remove Receipt"
        confirmVariant="danger"
        busy={removingRefundReceipt}
        busyLabel="Removing…"
        confirmDisabled={offline}
        confirmDisabledTitle="Requires an internet connection"
        error={removeRefundReceiptError}
        onConfirm={onConfirmRemoveRefundReceipt}
        onCancel={onCancelRemoveRefundReceipt}
      />

      <ConfirmDialog
        open={confirmUnlinkRuleOpen && Boolean(linkedRuleId) && !isDeleted}
        title="Unlink recurring bill?"
        description={
          <>
            Unlink <strong>{expenseTitle}</strong> from <strong>{linkedRuleTitle}</strong>? The
            expense itself and group balances are untouched, and you can re-link it later.
          </>
        }
        confirmLabel="Unlink"
        confirmVariant="danger"
        busy={mutatingRecurringLink}
        busyLabel="Unlinking…"
        confirmDisabled={offline}
        confirmDisabledTitle="Requires an internet connection"
        error={unlinkRuleError}
        onConfirm={onConfirmUnlinkRule}
        onCancel={onCancelUnlinkRule}
      />

      <DiscardChangesDialog
        open={pendingDiscardAction !== null}
        onKeepEditing={onKeepEditing}
        onDiscard={onDiscardChanges}
      />
    </>
  );
}
