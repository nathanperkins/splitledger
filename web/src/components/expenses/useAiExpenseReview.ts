import { useCallback, useEffect, useRef, useState } from 'react';
import {
  api,
  type AIReviewExpenseInput,
  type AIReviewExpenseResponse,
  type ExpenseDetailDTO,
  type ExpenseEditFields,
} from '../../api/client';
import { hasActionableAiReview } from '../../lib/aiExpenseReview';

const AI_REVIEW_TIMEOUT_MS = 5_500;

export interface AiReviewPendingState<TPayload> {
  groupId: string;
  response: AIReviewExpenseResponse;
  basePayload: TPayload;
  onCommit: (payload: TPayload, linkRecurringRuleId: string | null) => Promise<void>;
}

/**
 * Coordinates the optional pre-save AI expense review step with strict fail-open behavior:
 * on unavailable status, empty findings, HTTP error, abort/timeout, skip, or network error,
 * silently commits the expense immediately without showing any error or notice.
 */
export function buildAiReviewUpdateInput(params: {
  expenseId: string;
  body: ExpenseEditFields;
  editDate: string;
  editAmountMinor: number | null;
  groupCurrency: string;
  editIsForeign: boolean;
  editCurrency: string;
  detail: ExpenseDetailDTO | null;
}): AIReviewExpenseInput {
  const { body } = params;
  return {
    mode: 'update',
    exclude_expense_id: params.expenseId,
    payee: body.payee,
    description: body.description,
    expense_date: body.expense_date ?? params.editDate,
    amount_minor: params.editAmountMinor ?? params.detail?.amount_minor ?? 0,
    currency: params.groupCurrency,
    ...(params.editIsForeign
      ? {
          original_currency: params.editCurrency,
          ...(body.amount_minor !== undefined ? { original_amount_minor: body.amount_minor } : {}),
        }
      : {}),
    paid_by_user_id: body.paid_by_user_id,
    category: body.category,
    tags: body.tags,
    icon: body.icon,
    metadata: body.metadata,
    split_mode: body.split_mode,
    has_items: Boolean(body.items && body.items.length > 0),
    recurring_rule_id: params.detail?.recurring_rule_id || undefined,
  };
}

export function useAiExpenseReview<TPayload>() {
  const [reviewing, setReviewing] = useState(false);
  const [reviewState, setReviewState] = useState<AiReviewPendingState<TPayload> | null>(null);

  const mountedRef = useRef(true);
  const abortRef = useRef<AbortController | null>(null);
  const skipRequestedRef = useRef(false);
  const seqRef = useRef(0);

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
      seqRef.current += 1;
      skipRequestedRef.current = false;
      abortRef.current?.abort();
      abortRef.current = null;
    };
  }, []);

  const clearReview = useCallback(() => {
    seqRef.current += 1;
    skipRequestedRef.current = false;
    abortRef.current?.abort();
    abortRef.current = null;
    if (mountedRef.current) {
      setReviewing(false);
      setReviewState(null);
    }
  }, []);

  const skipReview = useCallback(() => {
    const controller = abortRef.current;
    if (!controller) {
      return;
    }
    skipRequestedRef.current = true;
    controller.abort();
  }, []);

  const reviewBeforeCommit = useCallback(
    async (
      groupId: string,
      req: AIReviewExpenseInput,
      basePayload: TPayload,
      commitNow: (payload: TPayload, linkRecurringRuleId: string | null) => Promise<void>,
    ): Promise<'paused' | 'committed' | 'aborted'> => {
      abortRef.current?.abort();
      skipRequestedRef.current = false;
      const controller = new AbortController();
      abortRef.current = controller;
      const seq = ++seqRef.current;

      const timer = window.setTimeout(() => {
        controller.abort();
      }, AI_REVIEW_TIMEOUT_MS);

      if (mountedRef.current) {
        setReviewing(true);
      }

      let response: AIReviewExpenseResponse | null = null;
      try {
        response = await api.aiReviewExpense(groupId, req, controller.signal);
      } catch {
        // Fail open silently on HTTP error, timeout, skip, abort, or network error.
        response = null;
      } finally {
        window.clearTimeout(timer);
        if (abortRef.current === controller) {
          abortRef.current = null;
        }
        if (mountedRef.current && seqRef.current === seq) {
          setReviewing(false);
        }
      }

      if (!mountedRef.current || seqRef.current !== seq) {
        return 'aborted';
      }

      const skipped = skipRequestedRef.current;
      skipRequestedRef.current = false;

      if (!skipped && response && hasActionableAiReview(response)) {
        setReviewState({
          groupId,
          response,
          basePayload,
          onCommit: commitNow,
        });
        return 'paused';
      }

      await commitNow(basePayload, null);
      return 'committed';
    },
    [],
  );

  return {
    reviewing,
    reviewState,
    clearReview,
    skipReview,
    reviewBeforeCommit,
  };
}
