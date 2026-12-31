import { useCallback, useEffect, useRef, useState } from 'react';
import {
  api,
  ApiError,
  type ExpenseDetailDTO,
  type GroupDetailDTO,
  type LedgerResponse,
} from '../../api/client';
import {
  clearOtherUsersLocalDrafts,
  loadLocalDrafts,
  localDraftsStorageKey,
  removeLocalDraft,
  upsertLocalDraft,
  type LocalDraftItem,
  type LocalEditExpenseDraft,
  type LocalExpenseDraft,
  type LocalRefundDraft,
  type LocalSettlementDraft,
} from '../../lib/localDrafts';
import { normalizeCurrency } from '../../lib/money';
import {
  clearOtherUsersOfflineExpenseCaches,
  loadOfflineExpenseDetail,
  removeOfflineExpenseDetail,
  saveOfflineExpenseDetail,
  synthesizeOfflineExpenseDetail,
} from '../../lib/offlineExpenseCache';
import type { ActiveDeleteDraftReview } from '../ledger/DeleteDraftReviewDialog';

export interface ActiveRefundDraftReview {
  draft: LocalRefundDraft;
  expense: ExpenseDetailDTO;
  offlineSummaryFallback: boolean;
}

export interface StaleDraftConflict {
  draft: LocalDraftItem;
  message: string;
}

interface UseLocalDraftsParams {
  currentUserId: string | null;
  isOffline: boolean;
  syncedGroup: GroupDetailDTO | null;
  syncedLedger: LedgerResponse | null;
  onOpenExpenseDialog: () => void;
  onOpenSettleUpDialog: () => void;
  onClearEditingQueuedItem: () => void;
  onOpenExpenseDetail: (groupId: string, expenseId: string) => void;
  onDraftMutatedOnline: () => void;
}

export function useLocalDrafts({
  currentUserId,
  isOffline,
  syncedGroup,
  syncedLedger,
  onOpenExpenseDialog,
  onOpenSettleUpDialog,
  onClearEditingQueuedItem,
  onOpenExpenseDetail,
  onDraftMutatedOnline,
}: UseLocalDraftsParams) {
  const [localDrafts, setLocalDrafts] = useState<LocalDraftItem[]>([]);
  const [activeExpenseDraft, setActiveExpenseDraft] = useState<LocalExpenseDraft | null>(null);
  const [activeSettlementDraft, setActiveSettlementDraft] = useState<LocalSettlementDraft | null>(
    null,
  );
  const [activeRefundReview, setActiveRefundReview] = useState<ActiveRefundDraftReview | null>(
    null,
  );
  const [activeDeleteReview, setActiveDeleteReview] = useState<ActiveDeleteDraftReview | null>(
    null,
  );
  const [activeEditReview, setActiveEditReview] = useState<LocalEditExpenseDraft | null>(null);
  const [staleConflictDialog, setStaleConflictDialog] = useState<StaleDraftConflict | null>(null);
  const [reviewingDraftId, setReviewingDraftId] = useState<string | null>(null);
  const [reviewErrors, setReviewErrors] = useState<Record<string, string>>({});

  const userIdRef = useRef<string | null>(currentUserId);
  userIdRef.current = currentUserId;
  const activeGroupIdRef = useRef<string | null>(syncedGroup?.id ?? null);
  activeGroupIdRef.current = syncedGroup?.id ?? null;
  const reviewSeqRef = useRef(0);
  const reviewAbortRef = useRef<AbortController | null>(null);

  const clearAllActiveReviews = useCallback(() => {
    reviewSeqRef.current += 1;
    reviewAbortRef.current?.abort();
    reviewAbortRef.current = null;
    setActiveExpenseDraft(null);
    setActiveSettlementDraft(null);
    setActiveRefundReview(null);
    setActiveDeleteReview(null);
    setActiveEditReview(null);
    setStaleConflictDialog(null);
    setReviewingDraftId(null);
    setReviewErrors({});
  }, []);

  useEffect(() => {
    clearAllActiveReviews();
    if (!currentUserId) {
      setLocalDrafts([]);
      return;
    }
    clearOtherUsersLocalDrafts(currentUserId);
    clearOtherUsersOfflineExpenseCaches(currentUserId);
    setLocalDrafts(loadLocalDrafts(currentUserId));
  }, [currentUserId, clearAllActiveReviews]);

  useEffect(() => {
    if (!currentUserId || typeof window === 'undefined') {
      return;
    }
    const key = localDraftsStorageKey(currentUserId);
    const onStorage = (e: StorageEvent) => {
      if (e.key === key || e.key === null) {
        setLocalDrafts(loadLocalDrafts(currentUserId));
      }
    };
    window.addEventListener('storage', onStorage);
    return () => window.removeEventListener('storage', onStorage);
  }, [currentUserId]);

  const handleSaveDraft = useCallback(
    (draft: LocalDraftItem): { ok: true } | { ok: false; error: string } => {
      if (!currentUserId) {
        return { ok: false, error: 'Sign in to save local drafts.' };
      }
      const res = upsertLocalDraft(currentUserId, draft);
      if (!res.ok) {
        return { ok: false, error: res.error };
      }
      setLocalDrafts(res.items);
      setReviewErrors((prev) => {
        if (!(res.saved.id in prev)) return prev;
        const next = { ...prev };
        delete next[res.saved.id];
        return next;
      });
      return { ok: true };
    },
    [currentUserId],
  );

  const handleDiscardDraft = useCallback(
    (draftId: string) => {
      if (!currentUserId) {
        return;
      }
      setLocalDrafts(removeLocalDraft(currentUserId, draftId));
      setActiveExpenseDraft((prev) => (prev?.id === draftId ? null : prev));
      setActiveSettlementDraft((prev) => (prev?.id === draftId ? null : prev));
      setActiveRefundReview((prev) => (prev?.draft.id === draftId ? null : prev));
      setActiveDeleteReview((prev) => (prev?.draft.id === draftId ? null : prev));
      setActiveEditReview((prev) => (prev?.id === draftId ? null : prev));
      setStaleConflictDialog((prev) => (prev?.draft.id === draftId ? null : prev));
      setReviewErrors((prev) => {
        if (!(draftId in prev)) return prev;
        const next = { ...prev };
        delete next[draftId];
        return next;
      });
    },
    [currentUserId],
  );

  const handleDraftPosted = useCallback(
    (draftId: string) => {
      handleDiscardDraft(draftId);
      onDraftMutatedOnline();
    },
    [handleDiscardDraft, onDraftMutatedOnline],
  );

  const setDraftError = (draftId: string, msg: string) => {
    setReviewErrors((prev) => ({ ...prev, [draftId]: msg }));
  };

  const clearDraftError = (draftId: string) => {
    setReviewErrors((prev) => {
      if (!(draftId in prev)) return prev;
      const next = { ...prev };
      delete next[draftId];
      return next;
    });
  };

  const loadOfflineParent = (draft: LocalRefundDraft): ActiveRefundDraftReview | null => {
    if (!currentUserId) return null;
    const cached = loadOfflineExpenseDetail(currentUserId, draft.groupId, draft.expenseId);
    if (cached) {
      return { draft, expense: cached.detail, offlineSummaryFallback: false };
    }
    if (syncedLedger && syncedLedger.group_id === draft.groupId) {
      const synth = synthesizeOfflineExpenseDetail(
        draft.groupId,
        draft.expenseId,
        syncedLedger,
        syncedGroup?.members ?? [],
        normalizeCurrency(syncedLedger.currency ?? syncedGroup?.currency),
        currentUserId,
      );
      if (synth) {
        return { draft, expense: synth, offlineSummaryFallback: true };
      }
    }
    return null;
  };

  const handleReviewDraft = async (draft: LocalDraftItem) => {
    clearDraftError(draft.id);
    if (draft.kind === 'expense') {
      onClearEditingQueuedItem();
      setActiveExpenseDraft(draft);
      onOpenExpenseDialog();
      return;
    }
    if (draft.kind === 'settlement') {
      setActiveSettlementDraft(draft);
      onOpenSettleUpDialog();
      return;
    }
    if (draft.kind === 'delete_expense' && isOffline) {
      setActiveDeleteReview({ draft, liveDetail: null, notFound: false, offlineMode: true });
      return;
    }
    if (draft.kind === 'refund' && isOffline) {
      const offlineTarget = loadOfflineParent(draft);
      if (!offlineTarget) {
        setDraftError(draft.id, 'Parent expense is not cached offline. Reconnect to review.');
        return;
      }
      setActiveRefundReview(offlineTarget);
      return;
    }
    if (draft.kind === 'edit_expense' && isOffline) {
      setActiveEditReview(draft);
      onOpenExpenseDetail(draft.groupId, draft.expenseId);
      return;
    }

    const userAtStart = currentUserId;
    const seq = ++reviewSeqRef.current;
    reviewAbortRef.current?.abort();
    const controller = new AbortController();
    reviewAbortRef.current = controller;
    const isStillCurrent = () =>
      !controller.signal.aborted &&
      seq === reviewSeqRef.current &&
      userIdRef.current === userAtStart &&
      activeGroupIdRef.current === draft.groupId;

    setReviewingDraftId(draft.id);
    try {
      const live = await api.getExpense(draft.groupId, draft.expenseId, controller.signal);
      if (!isStillCurrent()) {
        return;
      }
      if (live.deleted_at) {
        if (userAtStart) {
          removeOfflineExpenseDetail(userAtStart, draft.groupId, draft.expenseId);
        }
        if (draft.kind === 'delete_expense') {
          setActiveDeleteReview({ draft, liveDetail: live, notFound: true, offlineMode: false });
        } else {
          setStaleConflictDialog({
            draft,
            message:
              draft.kind === 'refund'
                ? 'The parent expense for this refund draft was deleted. Discard this draft?'
                : 'This expense was deleted before your edit draft could be posted. Discard this draft?',
          });
        }
        return;
      }
      if (userAtStart) {
        saveOfflineExpenseDetail(userAtStart, draft.groupId, live);
      }
      if (draft.kind === 'delete_expense') {
        setActiveDeleteReview({ draft, liveDetail: live, notFound: false, offlineMode: false });
      } else if (draft.kind === 'refund') {
        setActiveRefundReview({ draft, expense: live, offlineSummaryFallback: false });
      } else {
        setActiveEditReview(draft);
        onOpenExpenseDetail(draft.groupId, draft.expenseId);
      }
    } catch (err) {
      if (!isStillCurrent()) {
        return;
      }
      if (err instanceof ApiError && err.status === 404) {
        if (userAtStart) {
          removeOfflineExpenseDetail(userAtStart, draft.groupId, draft.expenseId);
        }
        if (draft.kind === 'delete_expense') {
          setActiveDeleteReview({ draft, liveDetail: null, notFound: true, offlineMode: false });
        } else {
          setStaleConflictDialog({
            draft,
            message:
              draft.kind === 'refund'
                ? 'The parent expense for this refund draft no longer exists. Discard this draft?'
                : 'This expense no longer exists. Discard this edit draft?',
          });
        }
      } else {
        setDraftError(draft.id, err instanceof Error ? err.message : 'Unable to load expense.');
      }
    } finally {
      if (seq === reviewSeqRef.current) {
        reviewAbortRef.current = null;
        setReviewingDraftId(null);
      }
    }
  };

  return {
    localDrafts,
    setLocalDrafts,
    activeExpenseDraft,
    setActiveExpenseDraft,
    activeSettlementDraft,
    setActiveSettlementDraft,
    activeRefundReview,
    setActiveRefundReview,
    activeDeleteReview,
    setActiveDeleteReview,
    activeEditReview,
    setActiveEditReview,
    staleConflictDialog,
    setStaleConflictDialog,
    reviewingDraftId,
    reviewErrors,
    handleSaveDraft,
    handleDiscardDraft,
    handleDraftPosted,
    handleReviewDraft,
    clearAllActiveReviews,
  };
}
