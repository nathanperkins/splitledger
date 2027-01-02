import { useEffect, type MutableRefObject } from 'react';
import type { GroupSummaryDTO } from '../../api/client';
import { currentYear, currentYearMonth, currentYearQuarter, todayPlainDate } from '../../lib/dates';
import { ALL_LEDGER_DATE_RANGE, type LedgerDateRange } from '../../lib/ledgerDateRange';
import {
  buildRoutePath,
  makeHistoryState,
  parseLocation,
  readHistoryDepth,
  type AppRoute,
  type LedgerViewMode,
} from '../../lib/router';
import {
  DEFAULT_SPENDING_ROLLING_DAYS,
  type SpendingPeriod,
  type SpendingRollingDays,
  type SpendingScope,
} from '../../lib/spending';
import { computeBackLabel, type ActiveTab } from './shellHelpers';
import type { SpendingRoutePatch } from './useSpendingNavigation';

interface UsePopStateSyncParams {
  navDepthRef: MutableRefObject<number>;
  switchSeqRef: MutableRefObject<number>;
  inviteTokenRef: MutableRefObject<string | null>;
  currentUserIdRef: MutableRefObject<string | null>;
  groupsReadyForUserRef: MutableRefObject<string | null>;
  groupsRef: MutableRefObject<GroupSummaryDTO[]>;
  activeGroupIdRef: MutableRefObject<string | null>;
  preserveLedgerErrorRef: MutableRefObject<boolean>;
  preserveRecurringErrorRef: MutableRefObject<boolean>;
  pendingScrollToRecurringRef: MutableRefObject<boolean>;
  pendingScrollToBackupsRef: MutableRefObject<boolean>;
  closeTransientModals: () => void;
  resetGroupViewState: () => void;
  setInviteToken: (token: string | null) => void;
  setActiveGroupId: (groupId: string | null) => void;
  setTab: (tab: ActiveTab) => void;
  applyLedgerRouteState: (view: LedgerViewMode, range: LedgerDateRange) => void;
  setSelectedExpenseId: (id: string | null) => void;
  setSelectedRefundId: (id: string | null) => void;
  setSelectedCheckpointId: (id: string | null) => void;
  setSelectedRecurringRuleId: (id: string | null) => void;
  setRecurringInitialEdit: (edit: boolean) => void;
  setExpenseBackLabel: (label: string) => void;
  setSettlementLabel: (label: string) => void;
  setSettlementBackLabel: (label: string) => void;
  setRecurringRuleTitle: (title: string) => void;
  setRecurringBackLabel: (label: string) => void;
  setLedgerError: (msg: string) => void;
  setRecurringError: (msg: string) => void;
  setRecurringStatus: (msg: string) => void;
  setSpendingError: (msg: string) => void;
  setImportDraftsError: (msg: string) => void;
  applySpendingRoutePatch: (patch: SpendingRoutePatch) => void;
  bumpImportDrafts: () => void;
}

export function usePopStateSync(params: UsePopStateSyncParams) {
  const {
    navDepthRef,
    switchSeqRef,
    inviteTokenRef,
    currentUserIdRef,
    groupsReadyForUserRef,
    groupsRef,
    activeGroupIdRef,
    preserveLedgerErrorRef,
    preserveRecurringErrorRef,
    pendingScrollToRecurringRef,
    pendingScrollToBackupsRef,
    closeTransientModals,
    resetGroupViewState,
    setInviteToken,
    setActiveGroupId,
    setTab,
    applyLedgerRouteState,
    setSelectedExpenseId,
    setSelectedRefundId,
    setSelectedCheckpointId,
    setSelectedRecurringRuleId,
    setRecurringInitialEdit,
    setExpenseBackLabel,
    setSettlementLabel,
    setSettlementBackLabel,
    setRecurringRuleTitle,
    setRecurringBackLabel,
    setLedgerError,
    setRecurringError,
    setRecurringStatus,
    setSpendingError,
    setImportDraftsError,
    applySpendingRoutePatch,
    bumpImportDrafts,
  } = params;

  // Sync browser Back/Forward (popstate) into app state without ever calling pushState.
  useEffect(() => {
    const handlePopState = (event: PopStateEvent) => {
      const nextDepth = readHistoryDepth(event.state ?? window.history.state);
      navDepthRef.current = nextDepth;
      closeTransientModals();

      const parsed = parseLocation(window.location);

      if (parsed.kind === 'invite') {
        if (inviteTokenRef.current !== parsed.token) {
          switchSeqRef.current += 1;
        }
        setInviteToken(parsed.token);
        setSelectedExpenseId(null);
        setSelectedRefundId(null);
        return;
      }

      const leavingInvite = inviteTokenRef.current !== null;
      if (leavingInvite) {
        switchSeqRef.current += 1;
      }
      setInviteToken(null);

      const isAuthorizedReady =
        currentUserIdRef.current !== null &&
        groupsReadyForUserRef.current === currentUserIdRef.current;
      const authorizedGroups = groupsRef.current;

      if (parsed.kind === 'root') {
        const firstGroup = authorizedGroups[0];
        if (isAuthorizedReady && firstGroup) {
          const fallbackId = firstGroup.id;
          if (activeGroupIdRef.current !== fallbackId) {
            switchSeqRef.current += 1;
            resetGroupViewState();
            setActiveGroupId(fallbackId);
          } else {
            setSelectedExpenseId(null);
            setSelectedRefundId(null);
            preserveLedgerErrorRef.current = false;
            setLedgerError('');
            pendingScrollToRecurringRef.current = false;
            pendingScrollToBackupsRef.current = false;
            preserveRecurringErrorRef.current = false;
            setRecurringError('');
            setSpendingError('');
            setImportDraftsError('');
          }
          setTab('ledger');
          applyLedgerRouteState('grouped', ALL_LEDGER_DATE_RANGE);
          const canonicalUrl = buildRoutePath({
            kind: 'tab',
            groupId: fallbackId,
            tab: 'ledger',
          });
          if (window.location.pathname + window.location.search !== canonicalUrl) {
            window.history.replaceState(makeHistoryState(nextDepth), '', canonicalUrl);
          }
        } else if (isAuthorizedReady) {
          if (activeGroupIdRef.current !== null) {
            switchSeqRef.current += 1;
            resetGroupViewState();
          }
          setActiveGroupId(null);
          setTab('ledger');
          applyLedgerRouteState('grouped', ALL_LEDGER_DATE_RANGE);
        }
        return;
      }

      let targetGroupId: string | null = parsed.groupId;
      let nextTab: ActiveTab = 'ledger';
      let nextExpenseId: string | null = null;
      let nextCheckpointId: string | null = null;
      let nextRecurringRuleId: string | null = null;
      let nextPeriod: SpendingPeriod | null = null;
      let nextMonth: string | null = null;
      let nextQuarter: string | null = null;
      let nextYear: string | null = null;
      let nextRollingDays: SpendingRollingDays | null = null;
      let nextRollingTo: string | null = null;
      let nextScope: SpendingScope | null = null;
      let nextSpendingCategories: string[] | null = null;
      let nextSpendingExcludeCategories: string[] | null = null;
      let nextSpendingTags: string[] | null = null;
      let nextSpendingExcludeTags: string[] | null = null;
      let nextSpendingUntagged: boolean | null = null;
      let nextSpendingExcludeUntagged: boolean | null = null;
      let nextInvolvedOnly: boolean | null = null;
      let nextSharedOnly: boolean | null = null;
      let nextLedgerView: LedgerViewMode | null = null;
      let nextLedgerDateRange: LedgerDateRange | null = null;
      let canonicalRoute: AppRoute | null = null;

      if (parsed.kind === 'group-root') {
        nextTab = 'ledger';
        nextLedgerView = 'grouped';
        nextLedgerDateRange = ALL_LEDGER_DATE_RANGE;
        canonicalRoute = parsed.groupId
          ? { kind: 'tab', groupId: parsed.groupId, tab: 'ledger' }
          : null;
      } else if (parsed.kind === 'settlement') {
        nextTab = 'ledger';
        nextCheckpointId = parsed.checkpointId;
        canonicalRoute = parsed;
      } else if (parsed.kind === 'recurring') {
        nextTab = 'recurring';
        nextRecurringRuleId = parsed.ruleId;
        canonicalRoute = parsed;
      } else if (parsed.kind === 'tab') {
        nextTab = parsed.tab;
        if (parsed.tab === 'spending') {
          nextPeriod = parsed.period ?? 'rolling';
          nextMonth = parsed.month ?? currentYearMonth();
          nextQuarter = parsed.quarter ?? currentYearQuarter();
          nextYear = parsed.year ?? currentYear();
          nextRollingDays = parsed.rollingDays ?? DEFAULT_SPENDING_ROLLING_DAYS;
          nextRollingTo =
            parsed.rollingTo && parsed.rollingTo < todayPlainDate() ? parsed.rollingTo : '';
          nextScope = parsed.scope === 'my_share' ? 'my_share' : 'group';
          nextSpendingCategories = parsed.categories ?? [];
          nextSpendingExcludeCategories = parsed.excludeCategories ?? [];
          nextSpendingTags = parsed.tags ?? [];
          nextSpendingExcludeTags = parsed.excludeTags ?? [];
          nextSpendingUntagged = Boolean(parsed.untagged);
          nextSpendingExcludeUntagged = Boolean(parsed.excludeUntagged);
          nextInvolvedOnly = nextScope === 'group' && Boolean(parsed.involvedOnly);
          nextSharedOnly = Boolean(parsed.sharedOnly);
        } else if (parsed.tab === 'ledger') {
          nextLedgerView = parsed.ledgerView ?? 'grouped';
          nextLedgerDateRange = parsed.ledgerDateRange ?? ALL_LEDGER_DATE_RANGE;
        }
        canonicalRoute =
          parsed.tab === 'spending' && parsed.rollingTo && !nextRollingTo
            ? { ...parsed, rollingTo: undefined }
            : parsed;
      } else if (parsed.kind === 'expense') {
        nextTab = 'ledger';
        nextExpenseId = parsed.expenseId;
        canonicalRoute = parsed;
      } else if (parsed.kind === 'legacy-deep-link') {
        nextTab = 'ledger';
        nextExpenseId = parsed.expenseId;
        canonicalRoute = parsed.groupId
          ? parsed.expenseId
            ? {
                kind: 'expense',
                groupId: parsed.groupId,
                expenseId: parsed.expenseId,
              }
            : { kind: 'tab', groupId: parsed.groupId, tab: 'ledger' }
          : null;
      }

      if (isAuthorizedReady) {
        if (!targetGroupId || !authorizedGroups.some((g) => g.id === targetGroupId)) {
          const fallbackGroup = authorizedGroups[0];
          if (!fallbackGroup) {
            if (activeGroupIdRef.current !== null) {
              switchSeqRef.current += 1;
              resetGroupViewState();
            }
            setActiveGroupId(null);
            setTab('ledger');
            window.history.replaceState(makeHistoryState(nextDepth), '', '/');
            return;
          }
          targetGroupId = fallbackGroup.id;
          nextTab = 'ledger';
          nextExpenseId = null;
          nextCheckpointId = null;
          nextRecurringRuleId = null;
          nextMonth = null;
          nextRollingDays = null;
          nextRollingTo = null;
          nextSpendingCategories = null;
          nextSpendingExcludeCategories = null;
          nextSpendingTags = null;
          nextSpendingExcludeTags = null;
          nextSpendingUntagged = null;
          nextSpendingExcludeUntagged = null;
          nextInvolvedOnly = null;
          nextSharedOnly = null;
          nextLedgerView = 'grouped';
          canonicalRoute = { kind: 'tab', groupId: targetGroupId, tab: 'ledger' };
        }
      }

      const groupChanged = targetGroupId !== activeGroupIdRef.current;
      if (groupChanged) {
        switchSeqRef.current += 1;
        resetGroupViewState();
        setActiveGroupId(targetGroupId);
      } else {
        preserveLedgerErrorRef.current = false;
        setLedgerError('');
        pendingScrollToRecurringRef.current = false;
        pendingScrollToBackupsRef.current = false;
        preserveRecurringErrorRef.current = false;
        setRecurringError('');
        setRecurringStatus('');
        setSpendingError('');
        setImportDraftsError('');
      }

      setTab(nextTab);
      setSelectedExpenseId(nextExpenseId);
      setSelectedRefundId(
        canonicalRoute?.kind === 'expense' ? (canonicalRoute.refundId ?? null) : null,
      );
      setSelectedCheckpointId(nextCheckpointId);
      setSelectedRecurringRuleId(nextRecurringRuleId);
      setRecurringInitialEdit(false);
      if (nextExpenseId) {
        setExpenseBackLabel(computeBackLabel(event.state ?? window.history.state));
      } else {
        setExpenseBackLabel('Back to Ledger');
      }
      if (nextCheckpointId) {
        setSettlementBackLabel(computeBackLabel(event.state ?? window.history.state));
      } else {
        setSettlementLabel('');
        setSettlementBackLabel('Back to Ledger');
      }
      if (nextRecurringRuleId) {
        setRecurringBackLabel(
          computeBackLabel(event.state ?? window.history.state, 'Back to Recurring'),
        );
      } else {
        setRecurringRuleTitle('');
        setRecurringBackLabel('Back to Recurring');
      }
      applySpendingRoutePatch({
        period: nextPeriod,
        month: nextMonth,
        quarter: nextQuarter,
        year: nextYear,
        rollingDays: nextRollingDays,
        rollingTo: nextRollingTo,
        scope: nextScope,
        categories: nextSpendingCategories,
        excludeCategories: nextSpendingExcludeCategories,
        tags: nextSpendingTags,
        excludeTags: nextSpendingExcludeTags,
        untagged: nextSpendingUntagged,
        excludeUntagged: nextSpendingExcludeUntagged,
        involvedOnly: nextInvolvedOnly,
        sharedOnly: nextSharedOnly,
      });
      if (nextLedgerView !== null || nextLedgerDateRange !== null) {
        applyLedgerRouteState(
          nextLedgerView ?? 'grouped',
          nextLedgerDateRange ?? ALL_LEDGER_DATE_RANGE,
        );
      }
      if (nextTab === 'import') {
        bumpImportDrafts();
      }

      if (isAuthorizedReady && canonicalRoute) {
        const canonicalUrl = buildRoutePath(canonicalRoute);
        if (window.location.pathname + window.location.search !== canonicalUrl) {
          window.history.replaceState(makeHistoryState(nextDepth), '', canonicalUrl);
        }
      }
    };

    window.addEventListener('popstate', handlePopState);
    return () => window.removeEventListener('popstate', handlePopState);
  }, [
    activeGroupIdRef,
    applyLedgerRouteState,
    applySpendingRoutePatch,
    bumpImportDrafts,
    closeTransientModals,
    currentUserIdRef,
    groupsReadyForUserRef,
    groupsRef,
    inviteTokenRef,
    navDepthRef,
    pendingScrollToBackupsRef,
    pendingScrollToRecurringRef,
    preserveLedgerErrorRef,
    preserveRecurringErrorRef,
    resetGroupViewState,
    setActiveGroupId,
    setExpenseBackLabel,
    setImportDraftsError,
    setInviteToken,
    setLedgerError,
    setRecurringBackLabel,
    setRecurringError,
    setRecurringInitialEdit,
    setRecurringRuleTitle,
    setRecurringStatus,
    setSelectedCheckpointId,
    setSelectedExpenseId,
    setSelectedRecurringRuleId,
    setSelectedRefundId,
    setSettlementBackLabel,
    setSettlementLabel,
    setSpendingError,
    setTab,
    switchSeqRef,
  ]);
}
