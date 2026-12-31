import {
  useCallback,
  useEffect,
  useRef,
  useState,
  type Dispatch,
  type FormEvent,
  type MutableRefObject,
  type SetStateAction,
} from 'react';
import {
  api,
  type ExpenseDetailDTO,
  type ReceiptAttachmentDTO,
  type RecurringRuleDTO,
  type RefundDTO,
} from '../../api/client';
import { validateReceiptUploadBatch } from '../../lib/refundReceiptDraft';
import { normalizeReceiptAttachments } from './itemDetailHelpers';

interface UseItemDetailActionsParams {
  groupId: string;
  expenseId: string;
  contextKey: string;
  activeKeyRef: MutableRefObject<string>;
  refreshSeqRef: MutableRefObject<number>;
  detail: ExpenseDetailDTO | null;
  setDetail: Dispatch<SetStateAction<ExpenseDetailDTO | null>>;
  linkedRuleId: string;
  recurringRules: RecurringRuleDTO[];
  offline: boolean;
  setActionError: (msg: string) => void;
  closeEditMode: () => void;
  onMutated: () => void;
}

export function useItemDetailActions({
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
  closeEditMode,
  onMutated,
}: UseItemDetailActionsParams) {
  const actionEpochRef = useRef(0);
  const expenseUploadAbortRef = useRef<AbortController | null>(null);
  const refundUploadAbortsRef = useRef<Map<string, AbortController>>(new Map());
  const [commentText, setCommentText] = useState('');
  const [postingComment, setPostingComment] = useState(false);
  const [mutatingDelete, setMutatingDelete] = useState(false);
  const mutatingDeleteRef = useRef(false);
  const [confirmDeleteExpenseOpen, setConfirmDeleteExpenseOpen] = useState(false);
  const [deleteExpenseError, setDeleteExpenseError] = useState('');
  const [mutatingRefundIds, setMutatingRefundIds] = useState<Set<string>>(() => new Set());
  const mutatingRefundIdsRef = useRef<Set<string>>(new Set());
  const [pendingDeleteRefund, setPendingDeleteRefund] = useState<
    ExpenseDetailDTO['refunds'][number] | null
  >(null);
  const [deleteRefundError, setDeleteRefundError] = useState('');
  const [recurringPickerOpen, setRecurringPickerOpen] = useState(false);
  const [lastLinkedRule, setLastLinkedRule] = useState<RecurringRuleDTO | null>(null);
  const [selectedRuleId, setSelectedRuleId] = useState('');
  const [mutatingRecurringLink, setMutatingRecurringLink] = useState(false);
  const mutatingRecurringLinkRef = useRef(false);
  const [confirmUnlinkRuleOpen, setConfirmUnlinkRuleOpen] = useState(false);
  const [unlinkRuleError, setUnlinkRuleError] = useState('');
  const [uploadingExpenseReceipt, setUploadingExpenseReceipt] = useState(false);
  const uploadingExpenseReceiptRef = useRef(false);
  const [removingExpenseReceipt, setRemovingExpenseReceipt] = useState(false);
  const removingExpenseReceiptRef = useRef(false);
  const [expenseReceiptError, setExpenseReceiptError] = useState('');
  const [pendingRemoveExpenseReceipt, setPendingRemoveExpenseReceipt] = useState<{
    att: ReceiptAttachmentDTO;
    idx: number;
  } | null>(null);
  const [removeExpenseReceiptError, setRemoveExpenseReceiptError] = useState('');
  const [uploadingRefundReceiptIds, setUploadingRefundReceiptIds] = useState<Set<string>>(
    () => new Set(),
  );
  const uploadingRefundReceiptIdsRef = useRef<Set<string>>(new Set());
  const [refundReceiptErrors, setRefundReceiptErrors] = useState<Record<string, string>>({});
  const [pendingRemoveRefundReceipt, setPendingRemoveRefundReceipt] = useState<{
    refund: RefundDTO;
    att: ReceiptAttachmentDTO;
    idx: number;
  } | null>(null);
  const [removingRefundReceipt, setRemovingRefundReceipt] = useState(false);
  const removingRefundReceiptRef = useRef(false);
  const [removeRefundReceiptError, setRemoveRefundReceiptError] = useState('');

  const abortAllUploads = useCallback(() => {
    expenseUploadAbortRef.current?.abort();
    expenseUploadAbortRef.current = null;
    refundUploadAbortsRef.current.forEach((ctrl) => ctrl.abort());
    refundUploadAbortsRef.current.clear();
  }, []);

  useEffect(() => abortAllUploads, [abortAllUploads]);

  const resetActionState = useCallback(() => {
    actionEpochRef.current += 1;
    abortAllUploads();
    mutatingRefundIdsRef.current.clear();
    setMutatingRefundIds(new Set());
    mutatingDeleteRef.current = false;
    setMutatingDelete(false);
    mutatingRecurringLinkRef.current = false;
    setMutatingRecurringLink(false);
    uploadingExpenseReceiptRef.current = false;
    setUploadingExpenseReceipt(false);
    removingExpenseReceiptRef.current = false;
    setRemovingExpenseReceipt(false);
    setExpenseReceiptError('');
    setPendingRemoveExpenseReceipt(null);
    setRemoveExpenseReceiptError('');
    uploadingRefundReceiptIdsRef.current.clear();
    setUploadingRefundReceiptIds(new Set());
    setRefundReceiptErrors({});
    setPendingRemoveRefundReceipt(null);
    removingRefundReceiptRef.current = false;
    setRemovingRefundReceipt(false);
    setRemoveRefundReceiptError('');
    setConfirmDeleteExpenseOpen(false);
    setDeleteExpenseError('');
    setPendingDeleteRefund(null);
    setDeleteRefundError('');
    setConfirmUnlinkRuleOpen(false);
    setUnlinkRuleError('');
    setRecurringPickerOpen(false);
    setLastLinkedRule(null);
    setSelectedRuleId('');
    setPostingComment(false);
    setCommentText('');
  }, [abortAllUploads]);

  const handleDeleteOrRestore = async () => {
    if (!detail || mutatingDeleteRef.current) {
      return;
    }
    const isRestoring = Boolean(detail.deleted_at);
    const keyAtStart = contextKey;
    const epochAtStart = actionEpochRef.current;
    const isCurrent = () =>
      activeKeyRef.current === keyAtStart && actionEpochRef.current === epochAtStart;
    mutatingDeleteRef.current = true;
    setMutatingDelete(true);
    setActionError('');
    if (!isRestoring) {
      setDeleteExpenseError('');
    }
    try {
      const updated = isRestoring
        ? await api.restoreExpense(groupId, expenseId)
        : await api.deleteExpense(groupId, expenseId);
      if (!isCurrent()) {
        return;
      }
      setDetail(updated);
      closeEditMode();
      setConfirmDeleteExpenseOpen(false);
      onMutated();
    } catch (err) {
      if (isCurrent()) {
        const msg = err instanceof Error ? err.message : 'Action failed.';
        if (isRestoring) {
          setActionError(msg);
        } else {
          setDeleteExpenseError(msg);
        }
      }
    } finally {
      if (isCurrent()) {
        mutatingDeleteRef.current = false;
        setMutatingDelete(false);
      }
    }
  };

  const handlePostComment = async (e: FormEvent) => {
    e.preventDefault();
    if (offline) {
      setActionError("You're offline — reconnect to post a comment.");
      return;
    }
    const body = commentText.trim();
    if (!body) {
      return;
    }
    const keyAtStart = contextKey;
    const epochAtStart = actionEpochRef.current;
    const isCurrent = () =>
      activeKeyRef.current === keyAtStart && actionEpochRef.current === epochAtStart;
    setPostingComment(true);
    setActionError('');
    try {
      await api.createComment(groupId, expenseId, body);
      if (!isCurrent()) {
        return;
      }
      // Clear input strictly once POST succeeded so refresh errors cannot cause duplicate posts.
      setCommentText('');
      onMutated();
      try {
        const refreshed = await api.getExpense(groupId, expenseId);
        if (isCurrent()) {
          setDetail(refreshed);
        }
      } catch {
        if (isCurrent()) {
          setActionError('Comment posted, but failed to refresh timeline. Reload to view latest.');
        }
      }
    } catch (err) {
      if (isCurrent()) {
        setActionError(err instanceof Error ? err.message : 'Failed to post comment.');
      }
    } finally {
      if (isCurrent()) {
        setPostingComment(false);
      }
    }
  };

  const handleToggleReaction = async (
    entityType: 'expense' | 'comment',
    entityId: string,
    emoji: string,
    currentlyReacted: boolean,
  ) => {
    const keyAtStart = contextKey;
    const epochAtStart = actionEpochRef.current;
    const isCurrent = () =>
      activeKeyRef.current === keyAtStart && actionEpochRef.current === epochAtStart;
    try {
      const res = currentlyReacted
        ? await api.removeReaction(groupId, entityType, entityId, emoji)
        : await api.addReaction(groupId, entityType, entityId, emoji);
      if (!isCurrent()) {
        return;
      }
      setDetail((prev) => {
        if (!prev) {
          return prev;
        }
        if (entityType === 'expense') {
          return { ...prev, reactions: res.reactions };
        }
        return {
          ...prev,
          comments: prev.comments.map((c) =>
            c.id === entityId ? { ...c, reactions: res.reactions } : c,
          ),
        };
      });
      onMutated();
    } catch (err) {
      if (isCurrent()) {
        setActionError(err instanceof Error ? err.message : 'Failed to update reaction.');
      }
    }
  };

  const refreshDetail = async () => {
    const keyAtStart = contextKey;
    const seq = ++refreshSeqRef.current;
    try {
      const refreshed = await api.getExpense(groupId, expenseId);
      if (activeKeyRef.current === keyAtStart && refreshSeqRef.current === seq) {
        setDetail(refreshed);
      }
    } catch (err) {
      if (activeKeyRef.current === keyAtStart && refreshSeqRef.current === seq) {
        setActionError(err instanceof Error ? err.message : 'Failed to refresh expense details.');
      }
    }
  };

  const handleConfirmRefund = async (refundId: string) => {
    if (
      mutatingRefundIdsRef.current.has(refundId) ||
      uploadingRefundReceiptIdsRef.current.has(refundId) ||
      removingRefundReceiptRef.current
    ) {
      return;
    }
    const keyAtStart = contextKey;
    const epochAtStart = actionEpochRef.current;
    const isCurrent = () =>
      activeKeyRef.current === keyAtStart && actionEpochRef.current === epochAtStart;
    mutatingRefundIdsRef.current.add(refundId);
    setMutatingRefundIds(new Set(mutatingRefundIdsRef.current));
    setActionError('');
    try {
      await api.updateRefund(groupId, refundId, { status: 'confirmed' });
      if (!isCurrent()) {
        return;
      }
      onMutated();
      await refreshDetail();
    } catch (err) {
      if (isCurrent()) {
        setActionError(err instanceof Error ? err.message : 'Failed to confirm refund.');
      }
    } finally {
      if (isCurrent()) {
        mutatingRefundIdsRef.current.delete(refundId);
        setMutatingRefundIds(new Set(mutatingRefundIdsRef.current));
      }
    }
  };

  const handleDeleteRefund = async (refundId: string) => {
    if (
      mutatingRefundIdsRef.current.has(refundId) ||
      uploadingRefundReceiptIdsRef.current.has(refundId) ||
      removingRefundReceiptRef.current
    ) {
      return;
    }
    const keyAtStart = contextKey;
    const epochAtStart = actionEpochRef.current;
    const isCurrent = () =>
      activeKeyRef.current === keyAtStart && actionEpochRef.current === epochAtStart;
    mutatingRefundIdsRef.current.add(refundId);
    setMutatingRefundIds(new Set(mutatingRefundIdsRef.current));
    setActionError('');
    setDeleteRefundError('');
    try {
      await api.deleteRefund(groupId, refundId);
      if (!isCurrent()) {
        return;
      }
      setPendingDeleteRefund(null);
      onMutated();
      await refreshDetail();
    } catch (err) {
      if (isCurrent()) {
        setDeleteRefundError(err instanceof Error ? err.message : 'Failed to delete refund.');
      }
    } finally {
      if (isCurrent()) {
        mutatingRefundIdsRef.current.delete(refundId);
        setMutatingRefundIds(new Set(mutatingRefundIdsRef.current));
      }
    }
  };

  const handleLinkRule = async () => {
    if (!detail) {
      return;
    }
    const targetId = selectedRuleId || recurringRules[0]?.id;
    if (!targetId || mutatingRecurringLinkRef.current) {
      return;
    }
    const keyAtStart = contextKey;
    const epochAtStart = actionEpochRef.current;
    const isCurrent = () =>
      activeKeyRef.current === keyAtStart && actionEpochRef.current === epochAtStart;
    mutatingRecurringLinkRef.current = true;
    setActionError('');
    setMutatingRecurringLink(true);
    try {
      const res = await api.attachExpenseToRecurring(groupId, targetId, detail.id);
      if (!isCurrent()) {
        return;
      }
      setLastLinkedRule(res.rule);
      setDetail(res.expense);
      setRecurringPickerOpen(false);
      onMutated();
    } catch (err) {
      if (!isCurrent()) {
        return;
      }
      setActionError(
        err instanceof Error ? err.message : 'Failed to link expense to recurring bill.',
      );
    } finally {
      if (isCurrent()) {
        mutatingRecurringLinkRef.current = false;
        setMutatingRecurringLink(false);
      }
    }
  };

  const handleUnlinkRule = async () => {
    if (!detail || !linkedRuleId || mutatingRecurringLinkRef.current) {
      return;
    }
    const keyAtStart = contextKey;
    const epochAtStart = actionEpochRef.current;
    const isCurrent = () =>
      activeKeyRef.current === keyAtStart && actionEpochRef.current === epochAtStart;
    mutatingRecurringLinkRef.current = true;
    setActionError('');
    setUnlinkRuleError('');
    setMutatingRecurringLink(true);
    try {
      const res = await api.detachExpenseFromRecurring(groupId, linkedRuleId, detail.id);
      if (!isCurrent()) {
        return;
      }
      setLastLinkedRule(null);
      setDetail(res.expense);
      setRecurringPickerOpen(false);
      setConfirmUnlinkRuleOpen(false);
      onMutated();
    } catch (err) {
      if (!isCurrent()) {
        return;
      }
      setUnlinkRuleError(
        err instanceof Error ? err.message : 'Failed to unlink expense from recurring bill.',
      );
    } finally {
      if (isCurrent()) {
        mutatingRecurringLinkRef.current = false;
        setMutatingRecurringLink(false);
      }
    }
  };

  const handleAttachExpenseReceipts = async (files: File[]) => {
    if (
      !detail ||
      offline ||
      uploadingExpenseReceiptRef.current ||
      removingExpenseReceiptRef.current
    ) {
      return;
    }
    const existingUris = normalizeReceiptAttachments(detail).map((a) => a.receipt_uri);
    const check = validateReceiptUploadBatch(existingUris.length, files);
    if (check.error) {
      setExpenseReceiptError(check.error);
      return;
    }
    const keyAtStart = contextKey;
    const epochAtStart = actionEpochRef.current;
    const isCurrent = () =>
      activeKeyRef.current === keyAtStart && actionEpochRef.current === epochAtStart;
    expenseUploadAbortRef.current?.abort();
    const controller = new AbortController();
    expenseUploadAbortRef.current = controller;
    uploadingExpenseReceiptRef.current = true;
    setUploadingExpenseReceipt(true);
    setExpenseReceiptError('');
    try {
      const scanRes = await api.attachReceipts(groupId, check.valid, { signal: controller.signal });
      if (!isCurrent() || controller.signal.aborted) {
        return;
      }
      const newUris =
        scanRes.attachments.length > 0
          ? scanRes.attachments.map((a) => a.receipt_uri)
          : scanRes.receipt_uri
            ? [scanRes.receipt_uri]
            : [];
      if (newUris.length === 0) {
        setExpenseReceiptError('No receipt files were stored. Please try again.');
        return;
      }
      const merged = [...existingUris, ...newUris];
      const updated = await api.updateExpense(groupId, expenseId, { receipt_uris: merged });
      if (!isCurrent()) {
        return;
      }
      setDetail(updated);
      onMutated();
    } catch (err) {
      if (isCurrent() && !controller.signal.aborted) {
        setExpenseReceiptError(err instanceof Error ? err.message : 'Failed to attach receipt.');
      }
    } finally {
      if (expenseUploadAbortRef.current === controller) {
        expenseUploadAbortRef.current = null;
      }
      if (isCurrent()) {
        uploadingExpenseReceiptRef.current = false;
        setUploadingExpenseReceipt(false);
      }
    }
  };

  const handleConfirmRemoveExpenseReceipt = async () => {
    if (
      !detail ||
      !pendingRemoveExpenseReceipt ||
      offline ||
      removingExpenseReceiptRef.current ||
      uploadingExpenseReceiptRef.current
    ) {
      return;
    }
    const existingUris = normalizeReceiptAttachments(detail).map((a) => a.receipt_uri);
    const remaining = existingUris.filter((u) => u !== pendingRemoveExpenseReceipt.att.receipt_uri);
    const keyAtStart = contextKey;
    const epochAtStart = actionEpochRef.current;
    const isCurrent = () =>
      activeKeyRef.current === keyAtStart && actionEpochRef.current === epochAtStart;
    removingExpenseReceiptRef.current = true;
    setRemovingExpenseReceipt(true);
    setRemoveExpenseReceiptError('');
    try {
      const updated = await api.updateExpense(groupId, expenseId, { receipt_uris: remaining });
      if (!isCurrent()) {
        return;
      }
      setDetail(updated);
      setPendingRemoveExpenseReceipt(null);
      setExpenseReceiptError('');
      onMutated();
    } catch (err) {
      if (isCurrent()) {
        setRemoveExpenseReceiptError(
          err instanceof Error ? err.message : 'Failed to remove receipt.',
        );
      }
    } finally {
      if (isCurrent()) {
        removingExpenseReceiptRef.current = false;
        setRemovingExpenseReceipt(false);
      }
    }
  };

  const handleAttachRefundReceipts = async (refund: RefundDTO, files: File[]) => {
    if (
      offline ||
      uploadingRefundReceiptIdsRef.current.has(refund.id) ||
      mutatingRefundIdsRef.current.has(refund.id) ||
      removingRefundReceiptRef.current
    ) {
      return;
    }
    const existingUris = normalizeReceiptAttachments(refund).map((a) => a.receipt_uri);
    const check = validateReceiptUploadBatch(existingUris.length, files);
    if (check.error) {
      setRefundReceiptErrors((prev) => ({ ...prev, [refund.id]: check.error! }));
      return;
    }
    const keyAtStart = contextKey;
    const epochAtStart = actionEpochRef.current;
    const isCurrent = () =>
      activeKeyRef.current === keyAtStart && actionEpochRef.current === epochAtStart;
    refundUploadAbortsRef.current.get(refund.id)?.abort();
    const controller = new AbortController();
    refundUploadAbortsRef.current.set(refund.id, controller);
    uploadingRefundReceiptIdsRef.current.add(refund.id);
    setUploadingRefundReceiptIds(new Set(uploadingRefundReceiptIdsRef.current));
    setRefundReceiptErrors((prev) => ({ ...prev, [refund.id]: '' }));
    try {
      const scanRes = await api.attachReceipts(groupId, check.valid, { signal: controller.signal });
      if (!isCurrent() || controller.signal.aborted) {
        return;
      }
      const newUris =
        scanRes.attachments.length > 0
          ? scanRes.attachments.map((a) => a.receipt_uri)
          : scanRes.receipt_uri
            ? [scanRes.receipt_uri]
            : [];
      if (newUris.length === 0) {
        setRefundReceiptErrors((prev) => ({
          ...prev,
          [refund.id]: 'No receipt files were stored. Please try again.',
        }));
        return;
      }
      const updated = await api.updateRefund(groupId, refund.id, {
        receipt_uris: [...existingUris, ...newUris],
      });
      if (!isCurrent()) {
        return;
      }
      setDetail((prev) =>
        prev
          ? {
              ...prev,
              refunds: prev.refunds.map((r) => (r.id === updated.id ? updated : r)),
            }
          : prev,
      );
      onMutated();
    } catch (err) {
      if (isCurrent() && !controller.signal.aborted) {
        setRefundReceiptErrors((prev) => ({
          ...prev,
          [refund.id]: err instanceof Error ? err.message : 'Failed to attach refund receipt.',
        }));
      }
    } finally {
      if (refundUploadAbortsRef.current.get(refund.id) === controller) {
        refundUploadAbortsRef.current.delete(refund.id);
      }
      if (isCurrent()) {
        uploadingRefundReceiptIdsRef.current.delete(refund.id);
        setUploadingRefundReceiptIds(new Set(uploadingRefundReceiptIdsRef.current));
      }
    }
  };

  const handleConfirmRemoveRefundReceipt = async () => {
    if (!pendingRemoveRefundReceipt || offline || removingRefundReceiptRef.current) {
      return;
    }
    const { refund, att } = pendingRemoveRefundReceipt;
    if (
      uploadingRefundReceiptIdsRef.current.has(refund.id) ||
      mutatingRefundIdsRef.current.has(refund.id)
    ) {
      return;
    }
    const existingUris = normalizeReceiptAttachments(refund).map((a) => a.receipt_uri);
    const remaining = existingUris.filter((u) => u !== att.receipt_uri);
    const keyAtStart = contextKey;
    const epochAtStart = actionEpochRef.current;
    const isCurrent = () =>
      activeKeyRef.current === keyAtStart && actionEpochRef.current === epochAtStart;
    removingRefundReceiptRef.current = true;
    setRemovingRefundReceipt(true);
    setRemoveRefundReceiptError('');
    try {
      const updated = await api.updateRefund(groupId, refund.id, { receipt_uris: remaining });
      if (!isCurrent()) {
        return;
      }
      setDetail((prev) =>
        prev
          ? {
              ...prev,
              refunds: prev.refunds.map((r) => (r.id === updated.id ? updated : r)),
            }
          : prev,
      );
      setPendingRemoveRefundReceipt(null);
      setRefundReceiptErrors((prev) => ({ ...prev, [refund.id]: '' }));
      onMutated();
    } catch (err) {
      if (isCurrent()) {
        setRemoveRefundReceiptError(
          err instanceof Error ? err.message : 'Failed to remove refund receipt.',
        );
      }
    } finally {
      if (isCurrent()) {
        removingRefundReceiptRef.current = false;
        setRemovingRefundReceipt(false);
      }
    }
  };

  return {
    commentText,
    setCommentText,
    postingComment,
    mutatingDelete,
    confirmDeleteExpenseOpen,
    setConfirmDeleteExpenseOpen,
    deleteExpenseError,
    setDeleteExpenseError,
    mutatingRefundIds,
    pendingDeleteRefund,
    setPendingDeleteRefund,
    deleteRefundError,
    setDeleteRefundError,
    recurringPickerOpen,
    setRecurringPickerOpen,
    lastLinkedRule,
    setLastLinkedRule,
    selectedRuleId,
    setSelectedRuleId,
    mutatingRecurringLink,
    confirmUnlinkRuleOpen,
    setConfirmUnlinkRuleOpen,
    unlinkRuleError,
    setUnlinkRuleError,
    uploadingExpenseReceipt,
    removingExpenseReceipt,
    expenseReceiptError,
    pendingRemoveExpenseReceipt,
    setPendingRemoveExpenseReceipt,
    removeExpenseReceiptError,
    setRemoveExpenseReceiptError,
    uploadingRefundReceiptIds,
    refundReceiptErrors,
    pendingRemoveRefundReceipt,
    setPendingRemoveRefundReceipt,
    removingRefundReceipt,
    removeRefundReceiptError,
    setRemoveRefundReceiptError,
    resetActionState,
    handleDeleteOrRestore,
    handlePostComment,
    handleToggleReaction,
    refreshDetail,
    handleConfirmRefund,
    handleDeleteRefund,
    handleLinkRule,
    handleUnlinkRule,
    handleAttachExpenseReceipts,
    handleConfirmRemoveExpenseReceipt,
    handleAttachRefundReceipts,
    handleConfirmRemoveRefundReceipt,
  };
}
