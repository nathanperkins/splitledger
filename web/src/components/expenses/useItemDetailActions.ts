import {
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
  type RecurringRuleDTO,
} from '../../api/client';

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

  const resetActionState = () => {
    mutatingRefundIdsRef.current.clear();
    setMutatingRefundIds(new Set());
    mutatingDeleteRef.current = false;
    setMutatingDelete(false);
    mutatingRecurringLinkRef.current = false;
    setMutatingRecurringLink(false);
    setConfirmDeleteExpenseOpen(false);
    setDeleteExpenseError('');
    setPendingDeleteRefund(null);
    setDeleteRefundError('');
    setConfirmUnlinkRuleOpen(false);
    setUnlinkRuleError('');
    setRecurringPickerOpen(false);
    setLastLinkedRule(null);
    setCommentText('');
  };

  const handleDeleteOrRestore = async () => {
    if (!detail || mutatingDeleteRef.current) {
      return;
    }
    const isRestoring = Boolean(detail.deleted_at);
    const keyAtStart = contextKey;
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
      if (activeKeyRef.current !== keyAtStart) {
        return;
      }
      setDetail(updated);
      closeEditMode();
      setConfirmDeleteExpenseOpen(false);
      onMutated();
    } catch (err) {
      if (activeKeyRef.current === keyAtStart) {
        const msg = err instanceof Error ? err.message : 'Action failed.';
        if (isRestoring) {
          setActionError(msg);
        } else {
          setDeleteExpenseError(msg);
        }
      }
    } finally {
      if (activeKeyRef.current === keyAtStart) {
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
    setPostingComment(true);
    setActionError('');
    try {
      await api.createComment(groupId, expenseId, body);
      if (activeKeyRef.current !== keyAtStart) {
        return;
      }
      // Clear input strictly once POST succeeded so refresh errors cannot cause duplicate posts.
      setCommentText('');
      onMutated();
      try {
        const refreshed = await api.getExpense(groupId, expenseId);
        if (activeKeyRef.current === keyAtStart) {
          setDetail(refreshed);
        }
      } catch {
        if (activeKeyRef.current === keyAtStart) {
          setActionError('Comment posted, but failed to refresh timeline. Reload to view latest.');
        }
      }
    } catch (err) {
      if (activeKeyRef.current === keyAtStart) {
        setActionError(
          err instanceof Error ? err.message : 'Failed to post comment.',
        );
      }
    } finally {
      if (activeKeyRef.current === keyAtStart) {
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
    try {
      const res = currentlyReacted
        ? await api.removeReaction(groupId, entityType, entityId, emoji)
        : await api.addReaction(groupId, entityType, entityId, emoji);
      if (activeKeyRef.current !== keyAtStart) {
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
      if (activeKeyRef.current === keyAtStart) {
        setActionError(
          err instanceof Error ? err.message : 'Failed to update reaction.',
        );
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
        setActionError(
          err instanceof Error ? err.message : 'Failed to refresh expense details.',
        );
      }
    }
  };

  const handleConfirmRefund = async (refundId: string) => {
    if (mutatingRefundIdsRef.current.has(refundId)) {
      return;
    }
    const keyAtStart = contextKey;
    mutatingRefundIdsRef.current.add(refundId);
    setMutatingRefundIds(new Set(mutatingRefundIdsRef.current));
    setActionError('');
    try {
      await api.updateRefund(groupId, refundId, { status: 'confirmed' });
      if (activeKeyRef.current !== keyAtStart) {
        return;
      }
      onMutated();
      await refreshDetail();
    } catch (err) {
      if (activeKeyRef.current === keyAtStart) {
        setActionError(
          err instanceof Error ? err.message : 'Failed to confirm refund.',
        );
      }
    } finally {
      mutatingRefundIdsRef.current.delete(refundId);
      if (activeKeyRef.current === keyAtStart) {
        setMutatingRefundIds(new Set(mutatingRefundIdsRef.current));
      }
    }
  };

  const handleDeleteRefund = async (refundId: string) => {
    if (mutatingRefundIdsRef.current.has(refundId)) {
      return;
    }
    const keyAtStart = contextKey;
    mutatingRefundIdsRef.current.add(refundId);
    setMutatingRefundIds(new Set(mutatingRefundIdsRef.current));
    setActionError('');
    setDeleteRefundError('');
    try {
      await api.deleteRefund(groupId, refundId);
      if (activeKeyRef.current !== keyAtStart) {
        return;
      }
      setPendingDeleteRefund(null);
      onMutated();
      await refreshDetail();
    } catch (err) {
      if (activeKeyRef.current === keyAtStart) {
        setDeleteRefundError(
          err instanceof Error ? err.message : 'Failed to delete refund.',
        );
      }
    } finally {
      mutatingRefundIdsRef.current.delete(refundId);
      if (activeKeyRef.current === keyAtStart) {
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
    mutatingRecurringLinkRef.current = true;
    setActionError('');
    setMutatingRecurringLink(true);
    try {
      const res = await api.attachExpenseToRecurring(groupId, targetId, detail.id);
      if (activeKeyRef.current !== keyAtStart) {
        return;
      }
      setLastLinkedRule(res.rule);
      setDetail(res.expense);
      setRecurringPickerOpen(false);
      onMutated();
    } catch (err) {
      if (activeKeyRef.current !== keyAtStart) {
        return;
      }
      setActionError(
        err instanceof Error ? err.message : 'Failed to link expense to recurring bill.',
      );
    } finally {
      if (activeKeyRef.current === keyAtStart) {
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
    mutatingRecurringLinkRef.current = true;
    setActionError('');
    setUnlinkRuleError('');
    setMutatingRecurringLink(true);
    try {
      const res = await api.detachExpenseFromRecurring(groupId, linkedRuleId, detail.id);
      if (activeKeyRef.current !== keyAtStart) {
        return;
      }
      setLastLinkedRule(null);
      setDetail(res.expense);
      setRecurringPickerOpen(false);
      setConfirmUnlinkRuleOpen(false);
      onMutated();
    } catch (err) {
      if (activeKeyRef.current !== keyAtStart) {
        return;
      }
      setUnlinkRuleError(
        err instanceof Error ? err.message : 'Failed to unlink expense from recurring bill.',
      );
    } finally {
      if (activeKeyRef.current === keyAtStart) {
        mutatingRecurringLinkRef.current = false;
        setMutatingRecurringLink(false);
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
    resetActionState,
    handleDeleteOrRestore,
    handlePostComment,
    handleToggleReaction,
    refreshDetail,
    handleConfirmRefund,
    handleDeleteRefund,
    handleLinkRule,
    handleUnlinkRule,
  };
}
