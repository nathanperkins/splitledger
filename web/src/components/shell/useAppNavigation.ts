import { useCallback, useEffect, useRef, useState, type MutableRefObject } from 'react';
import {
  ALL_LEDGER_DATE_RANGE,
  areLedgerDateRangesEqual,
  type LedgerDateRange,
} from '../../lib/ledgerDateRange';
import {
  isAppHistoryState,
  makeHistoryState,
  readHistoryBackCheckpointId,
  readHistoryBackExpenseId,
  readHistoryBackRuleId,
  readHistoryBackTo,
  readHistoryDepth,
  type AppRoute,
  type ExpenseBackOrigin,
  type LedgerViewMode,
} from '../../lib/router';
import {
  computeBackLabel,
  getExpenseBackLabel,
  getRecurringBackLabel,
  type ActiveTab,
  type NavigateFn,
} from './shellHelpers';

interface UseAppNavigationParams {
  initialRoute: AppRoute;
  tab: ActiveTab;
  setTab: (tab: ActiveTab) => void;
  tabRef: MutableRefObject<ActiveTab>;
  activeGroupId: string | null;
  activeGroupIdRef: MutableRefObject<string | null>;
  navDepthRef: MutableRefObject<number>;
  navigate: NavigateFn;
  buildSpendingRoute: (groupId: string) => AppRoute;
  preserveLedgerErrorRef: MutableRefObject<boolean>;
  preserveRecurringErrorRef: MutableRefObject<boolean>;
  setLedgerError: (msg: string) => void;
  setRecurringError: (msg: string) => void;
  setRecurringStatus: (msg: string) => void;
  setImportDraftsError: (msg: string) => void;
  bumpImportDrafts: () => void;
  hasSyncedGroup: boolean;
  hasCurrentRecurring: boolean;
  recurringLoading: boolean;
  recurringError: string;
  selectedExpenseId: string | null;
  setSelectedExpenseId: (id: string | null) => void;
  selectedRecurringRuleId: string | null;
  setSelectedRecurringRuleId: (id: string | null) => void;
}

export function useAppNavigation({
  initialRoute,
  tab,
  setTab,
  tabRef,
  activeGroupId,
  activeGroupIdRef,
  navDepthRef,
  navigate,
  buildSpendingRoute,
  preserveLedgerErrorRef,
  preserveRecurringErrorRef,
  setLedgerError,
  setRecurringError,
  setRecurringStatus,
  setImportDraftsError,
  bumpImportDrafts,
  hasSyncedGroup,
  hasCurrentRecurring,
  recurringLoading,
  recurringError,
  selectedExpenseId,
  setSelectedExpenseId,
  selectedRecurringRuleId,
  setSelectedRecurringRuleId,
}: UseAppNavigationParams) {
  const [selectedRefundId, setSelectedRefundId] = useState<string | null>(() =>
    initialRoute.kind === 'expense' ? (initialRoute.refundId ?? null) : null,
  );
  const [selectedCheckpointId, setSelectedCheckpointId] = useState<string | null>(() =>
    initialRoute.kind === 'settlement' ? initialRoute.checkpointId : null,
  );
  const [recurringInitialEdit, setRecurringInitialEdit] = useState(false);
  const [recurringRuleTitle, setRecurringRuleTitle] = useState('');
  const [recurringBackLabel, setRecurringBackLabel] = useState<string>(() =>
    typeof window !== 'undefined'
      ? computeBackLabel(window.history.state, 'Back to Recurring')
      : 'Back to Recurring',
  );
  const [settlementLabel, setSettlementLabel] = useState<string>('');
  const [expenseBackLabel, setExpenseBackLabel] = useState<string>(() =>
    typeof window !== 'undefined' ? computeBackLabel(window.history.state) : 'Back to Ledger',
  );
  const [settlementBackLabel, setSettlementBackLabel] = useState<string>(() =>
    typeof window !== 'undefined' ? computeBackLabel(window.history.state) : 'Back to Ledger',
  );
  const [ledgerView, setLedgerView] = useState<LedgerViewMode>(() =>
    initialRoute.kind === 'tab' &&
    initialRoute.tab === 'ledger' &&
    initialRoute.ledgerView === 'chronological'
      ? 'chronological'
      : 'grouped',
  );
  const ledgerViewRef = useRef<LedgerViewMode>(ledgerView);
  ledgerViewRef.current = ledgerView;
  const [ledgerDateRange, setLedgerDateRange] = useState<LedgerDateRange>(() =>
    initialRoute.kind === 'tab' && initialRoute.tab === 'ledger' && initialRoute.ledgerDateRange
      ? initialRoute.ledgerDateRange
      : ALL_LEDGER_DATE_RANGE,
  );
  const ledgerDateRangeRef = useRef<LedgerDateRange>(ledgerDateRange);
  ledgerDateRangeRef.current = ledgerDateRange;
  const viewBeforeRangeRef = useRef<LedgerViewMode | null>(
    initialRoute.kind === 'tab' &&
      initialRoute.tab === 'ledger' &&
      initialRoute.ledgerDateRange &&
      initialRoute.ledgerDateRange.kind !== 'all' &&
      initialRoute.ledgerView !== 'grouped'
      ? 'grouped'
      : null,
  );

  const buildLedgerRoute = useCallback(
    (
      groupId: string,
      overrides?: { ledgerView?: LedgerViewMode; ledgerDateRange?: LedgerDateRange },
    ): AppRoute => {
      const nextView = overrides?.ledgerView ?? ledgerViewRef.current;
      const nextRange = overrides?.ledgerDateRange ?? ledgerDateRangeRef.current;
      const activeRange = nextRange.kind !== 'all' ? nextRange : undefined;
      return {
        kind: 'tab',
        groupId,
        tab: 'ledger',
        ...(activeRange
          ? { ledgerView: nextView, ledgerDateRange: activeRange }
          : nextView === 'chronological'
            ? { ledgerView: 'chronological' }
            : {}),
      };
    },
    [],
  );

  const pendingScrollToRecurringRef = useRef(false);
  const pendingScrollToBackupsRef = useRef(false);

  // Seed initial history entry with appNav depth metadata without changing the URL.
  useEffect(() => {
    if (typeof window === 'undefined') {
      return;
    }
    if (!isAppHistoryState(window.history.state)) {
      const url = window.location.pathname + window.location.search + window.location.hash;
      window.history.replaceState(makeHistoryState(0), '', url);
      navDepthRef.current = 0;
    } else {
      navDepthRef.current = window.history.state.depth;
    }
  }, [navDepthRef]);

  const applyTabState = useCallback(
    (nextTab: ActiveTab) => {
      setTab(nextTab);
      if (nextTab !== 'ledger') {
        preserveLedgerErrorRef.current = false;
        setLedgerError('');
      }
      if (nextTab !== 'recurring') {
        pendingScrollToRecurringRef.current = false;
        preserveRecurringErrorRef.current = false;
        setRecurringError('');
        setRecurringStatus('');
      }
      if (nextTab !== 'import') {
        setImportDraftsError('');
      } else {
        bumpImportDrafts();
      }
      if (nextTab !== 'settings') {
        pendingScrollToBackupsRef.current = false;
      }
    },
    [
      bumpImportDrafts,
      preserveLedgerErrorRef,
      preserveRecurringErrorRef,
      setImportDraftsError,
      setLedgerError,
      setRecurringError,
      setRecurringStatus,
      setTab,
    ],
  );

  const switchTab = useCallback(
    (nextTab: ActiveTab, options?: { groupId?: string; replace?: boolean }) => {
      applyTabState(nextTab);
      const targetGroupId = options?.groupId ?? activeGroupIdRef.current;
      if (!targetGroupId) {
        return;
      }
      const route: AppRoute =
        nextTab === 'spending'
          ? buildSpendingRoute(targetGroupId)
          : nextTab === 'ledger'
            ? buildLedgerRoute(targetGroupId)
            : { kind: 'tab', groupId: targetGroupId, tab: nextTab };
      navigate(route, { replace: options?.replace });
    },
    [activeGroupIdRef, applyTabState, buildLedgerRoute, buildSpendingRoute, navigate],
  );

  const handleOpenExpense = useCallback(
    (
      expenseId: string,
      origin: ExpenseBackOrigin,
      backCheckpointId?: string,
      backRuleId?: string,
    ) => {
      const gid = activeGroupIdRef.current;
      setSelectedExpenseId(expenseId);
      setSelectedRefundId(null);
      setSelectedCheckpointId(null);
      setSelectedRecurringRuleId(null);
      setRecurringInitialEdit(false);
      setExpenseBackLabel(getExpenseBackLabel(origin));
      if (gid) {
        navigate(
          { kind: 'expense', groupId: gid, expenseId },
          { backTo: origin, backCheckpointId, backRuleId },
        );
      }
    },
    [activeGroupIdRef, navigate, setSelectedExpenseId, setSelectedRecurringRuleId],
  );

  const handleBackFromExpense = useCallback(() => {
    const gid = activeGroupIdRef.current;
    const depth = readHistoryDepth(window.history.state);
    if (depth > 0 || navDepthRef.current > 0) {
      window.history.back();
      return;
    }
    const backTo = readHistoryBackTo(window.history.state);
    const backCheckpointId = readHistoryBackCheckpointId(window.history.state);
    const backRuleId = readHistoryBackRuleId(window.history.state);
    setSelectedExpenseId(null);
    setSelectedRefundId(null);
    setExpenseBackLabel('Back to Ledger');
    if (backTo === 'settlement' && backCheckpointId && gid) {
      setSelectedCheckpointId(backCheckpointId);
      setSettlementBackLabel('Back to Ledger');
      navigate({ kind: 'settlement', groupId: gid, checkpointId: backCheckpointId });
      return;
    }
    if (backTo === 'recurring' && backRuleId && gid) {
      setSelectedRecurringRuleId(backRuleId);
      setRecurringBackLabel('Back to Recurring');
      navigate({ kind: 'recurring', groupId: gid, ruleId: backRuleId });
      return;
    }
    const fallbackTab: ActiveTab =
      backTo === 'spending'
        ? 'spending'
        : backTo === 'activity'
          ? 'activity'
          : backTo === 'recurring'
            ? 'recurring'
            : backTo === 'settings'
              ? 'settings'
              : 'ledger';
    applyTabState(fallbackTab);
    if (gid) {
      navigate(
        fallbackTab === 'spending'
          ? buildSpendingRoute(gid)
          : fallbackTab === 'ledger'
            ? buildLedgerRoute(gid)
            : {
                kind: 'tab',
                groupId: gid,
                tab: fallbackTab,
              },
      );
    }
  }, [
    activeGroupIdRef,
    applyTabState,
    buildLedgerRoute,
    buildSpendingRoute,
    navDepthRef,
    navigate,
    setSelectedExpenseId,
    setSelectedRecurringRuleId,
  ]);

  const handleOpenRecurring = useCallback(
    (
      ruleId: string,
      options?: { edit?: boolean; origin?: ExpenseBackOrigin; backExpenseId?: string },
    ) => {
      const gid = activeGroupIdRef.current;
      const origin: ExpenseBackOrigin =
        options?.origin ??
        (tabRef.current === 'activity'
          ? 'activity'
          : tabRef.current === 'recurring'
            ? 'recurring'
            : tabRef.current === 'settings'
              ? 'settings'
              : 'ledger');
      setSelectedExpenseId(null);
      setSelectedRefundId(null);
      setSelectedCheckpointId(null);
      setSettlementLabel('');
      setSelectedRecurringRuleId(ruleId);
      setRecurringInitialEdit(Boolean(options?.edit));
      setRecurringRuleTitle('');
      preserveRecurringErrorRef.current = false;
      setRecurringError('');
      setRecurringStatus('');
      setRecurringBackLabel(getRecurringBackLabel(origin));
      if (gid) {
        navigate(
          { kind: 'recurring', groupId: gid, ruleId },
          { backTo: origin, backExpenseId: options?.backExpenseId },
        );
      }
    },
    [
      activeGroupIdRef,
      navigate,
      preserveRecurringErrorRef,
      setRecurringError,
      setRecurringStatus,
      setSelectedExpenseId,
      setSelectedRecurringRuleId,
      tabRef,
    ],
  );

  const handleBackFromRecurring = useCallback(() => {
    const gid = activeGroupIdRef.current;
    const depth = readHistoryDepth(window.history.state);
    if (depth > 0 || navDepthRef.current > 0) {
      window.history.back();
      return;
    }
    const backTo = readHistoryBackTo(window.history.state);
    const backExpenseId = readHistoryBackExpenseId(window.history.state);
    setSelectedRecurringRuleId(null);
    setRecurringInitialEdit(false);
    setRecurringRuleTitle('');
    setRecurringStatus('');
    setRecurringBackLabel('Back to Recurring');
    if (backTo === 'expense' && backExpenseId && gid) {
      setSelectedExpenseId(backExpenseId);
      setSelectedRefundId(null);
      setExpenseBackLabel('Back to Ledger');
      navigate({ kind: 'expense', groupId: gid, expenseId: backExpenseId });
      return;
    }
    const fallbackTab: ActiveTab =
      backTo === 'activity'
        ? 'activity'
        : backTo === 'ledger'
          ? 'ledger'
          : backTo === 'settings'
            ? 'settings'
            : 'recurring';
    applyTabState(fallbackTab);
    if (gid) {
      navigate(
        fallbackTab === 'ledger'
          ? buildLedgerRoute(gid)
          : { kind: 'tab', groupId: gid, tab: fallbackTab },
      );
    }
  }, [
    activeGroupIdRef,
    applyTabState,
    buildLedgerRoute,
    navDepthRef,
    navigate,
    setRecurringStatus,
    setSelectedExpenseId,
    setSelectedRecurringRuleId,
  ]);

  const handleOpenSettlement = useCallback(
    (checkpointId: string, origin: 'ledger' | 'activity') => {
      const gid = activeGroupIdRef.current;
      setSelectedExpenseId(null);
      setSelectedRefundId(null);
      setSelectedRecurringRuleId(null);
      setRecurringInitialEdit(false);
      setSelectedCheckpointId(checkpointId);
      setSettlementLabel('');
      setSettlementBackLabel(origin === 'activity' ? 'Back to Activity' : 'Back to Ledger');
      if (gid) {
        navigate({ kind: 'settlement', groupId: gid, checkpointId }, { backTo: origin });
      }
    },
    [activeGroupIdRef, navigate, setSelectedExpenseId, setSelectedRecurringRuleId],
  );

  const handleNavigateSettlementCheckpoint = useCallback(
    (checkpointId: string) => {
      const gid = activeGroupIdRef.current;
      setSelectedExpenseId(null);
      setSelectedRefundId(null);
      setSelectedRecurringRuleId(null);
      setRecurringInitialEdit(false);
      setSelectedCheckpointId(checkpointId);
      setSettlementLabel('');
      if (gid) {
        navigate(
          { kind: 'settlement', groupId: gid, checkpointId },
          { replace: true, backTo: readHistoryBackTo(window.history.state) },
        );
      }
    },
    [activeGroupIdRef, navigate, setSelectedExpenseId, setSelectedRecurringRuleId],
  );

  const handleBackFromSettlement = useCallback(() => {
    const gid = activeGroupIdRef.current;
    const depth = readHistoryDepth(window.history.state);
    if (depth > 0 || navDepthRef.current > 0) {
      window.history.back();
      return;
    }
    setSelectedCheckpointId(null);
    setSettlementLabel('');
    setSettlementBackLabel('Back to Ledger');
    applyTabState('ledger');
    if (gid) {
      navigate(buildLedgerRoute(gid));
    }
  }, [activeGroupIdRef, applyTabState, buildLedgerRoute, navDepthRef, navigate]);

  const handleBackToLedgerFromSettlement = useCallback(() => {
    const gid = activeGroupIdRef.current;
    setSelectedCheckpointId(null);
    setSettlementLabel('');
    setSettlementBackLabel('Back to Ledger');
    applyTabState('ledger');
    if (gid) {
      navigate(buildLedgerRoute(gid));
    }
  }, [activeGroupIdRef, applyTabState, buildLedgerRoute, navigate]);

  const handleChangeLedgerView = useCallback(
    (nextView: LedgerViewMode) => {
      if (nextView === ledgerViewRef.current) {
        return;
      }
      viewBeforeRangeRef.current = null;
      preserveLedgerErrorRef.current = false;
      setLedgerError('');
      setLedgerView(nextView);
      if (activeGroupIdRef.current && tabRef.current === 'ledger') {
        navigate(buildLedgerRoute(activeGroupIdRef.current, { ledgerView: nextView }), {
          replace: true,
        });
      }
    },
    [activeGroupIdRef, buildLedgerRoute, navigate, preserveLedgerErrorRef, setLedgerError, tabRef],
  );

  const handleChangeLedgerDateRange = useCallback(
    (nextRange: LedgerDateRange) => {
      const currentRange = ledgerDateRangeRef.current;
      if (areLedgerDateRangesEqual(nextRange, currentRange)) {
        return;
      }
      const wasActive = currentRange.kind !== 'all';
      const willBeActive = nextRange.kind !== 'all';
      let nextView = ledgerViewRef.current;
      if (!wasActive && willBeActive) {
        viewBeforeRangeRef.current = ledgerViewRef.current;
        nextView = 'chronological';
      } else if (wasActive && !willBeActive) {
        if (viewBeforeRangeRef.current !== null) {
          nextView = viewBeforeRangeRef.current;
        }
        viewBeforeRangeRef.current = null;
      }
      preserveLedgerErrorRef.current = false;
      setLedgerError('');
      setLedgerDateRange(nextRange);
      setLedgerView(nextView);
      if (activeGroupIdRef.current && tabRef.current === 'ledger') {
        navigate(
          buildLedgerRoute(activeGroupIdRef.current, {
            ledgerView: nextView,
            ledgerDateRange: nextRange,
          }),
          { replace: true },
        );
      }
    },
    [activeGroupIdRef, buildLedgerRoute, navigate, preserveLedgerErrorRef, setLedgerError, tabRef],
  );

  const applyLedgerRouteState = useCallback(
    (nextView: LedgerViewMode, nextRange: LedgerDateRange) => {
      viewBeforeRangeRef.current =
        nextRange.kind !== 'all' && nextView === 'chronological' ? 'grouped' : null;
      setLedgerView(nextView);
      setLedgerDateRange(nextRange);
    },
    [],
  );

  const scrollAndFocusRecurringSection = useCallback((): boolean => {
    const el = document.getElementById('recurring-bills-section');
    if (!el) {
      return false;
    }
    const reduced =
      typeof window.matchMedia === 'function' &&
      window.matchMedia('(prefers-reduced-motion: reduce)').matches;
    el.scrollIntoView({ behavior: reduced ? 'auto' : 'smooth', block: 'start' });
    el.focus({ preventScroll: true });
    return true;
  }, []);

  const handleViewRecurring = useCallback(() => {
    setSelectedExpenseId(null);
    setSelectedRefundId(null);
    setSelectedCheckpointId(null);
    setSelectedRecurringRuleId(null);
    setRecurringInitialEdit(false);
    setRecurringRuleTitle('');
    setSettlementLabel('');
    pendingScrollToRecurringRef.current = true;
    switchTab('recurring');
    window.requestAnimationFrame(() => {
      scrollAndFocusRecurringSection();
    });
  }, [switchTab, scrollAndFocusRecurringSection, setSelectedExpenseId, setSelectedRecurringRuleId]);

  useEffect(() => {
    if (
      tab !== 'recurring' ||
      !hasSyncedGroup ||
      recurringLoading ||
      (!hasCurrentRecurring && !recurringError) ||
      !pendingScrollToRecurringRef.current
    ) {
      return;
    }
    const frame = window.requestAnimationFrame(() => {
      if (scrollAndFocusRecurringSection()) {
        pendingScrollToRecurringRef.current = false;
      }
    });
    return () => window.cancelAnimationFrame(frame);
  }, [
    tab,
    hasSyncedGroup,
    hasCurrentRecurring,
    recurringLoading,
    recurringError,
    activeGroupId,
    scrollAndFocusRecurringSection,
  ]);

  const scrollAndFocusSettingsBackups = useCallback((): boolean => {
    const el = document.getElementById('settings-backups-heading');
    if (!el) {
      return false;
    }
    const reduced =
      typeof window.matchMedia === 'function' &&
      window.matchMedia('(prefers-reduced-motion: reduce)').matches;
    el.scrollIntoView({ behavior: reduced ? 'auto' : 'smooth', block: 'start' });
    el.focus({ preventScroll: true });
    return true;
  }, []);

  const handleOpenSettingsBackups = useCallback(() => {
    pendingScrollToBackupsRef.current = true;
    switchTab('settings');
  }, [switchTab]);

  useEffect(() => {
    if (tab !== 'settings' || !hasSyncedGroup || !pendingScrollToBackupsRef.current) {
      return;
    }
    const frame = window.requestAnimationFrame(() => {
      if (scrollAndFocusSettingsBackups()) {
        pendingScrollToBackupsRef.current = false;
      }
    });
    return () => window.cancelAnimationFrame(frame);
  }, [tab, hasSyncedGroup, activeGroupId, scrollAndFocusSettingsBackups]);

  const flushPendingRecurringScroll = useCallback(() => {
    if (!pendingScrollToRecurringRef.current) {
      return;
    }
    const frame = window.requestAnimationFrame(() => {
      if (pendingScrollToRecurringRef.current && scrollAndFocusRecurringSection()) {
        pendingScrollToRecurringRef.current = false;
      }
    });
    return () => window.cancelAnimationFrame(frame);
  }, [scrollAndFocusRecurringSection]);

  const flushPendingBackupsScroll = useCallback(() => {
    if (!pendingScrollToBackupsRef.current) {
      return;
    }
    const frame = window.requestAnimationFrame(() => {
      if (pendingScrollToBackupsRef.current && scrollAndFocusSettingsBackups()) {
        pendingScrollToBackupsRef.current = false;
      }
    });
    return () => window.cancelAnimationFrame(frame);
  }, [scrollAndFocusSettingsBackups]);

  const resetDetailNavigationState = useCallback(() => {
    setSelectedExpenseId(null);
    setSelectedRefundId(null);
    setSelectedCheckpointId(null);
    setSelectedRecurringRuleId(null);
    setRecurringInitialEdit(false);
    setRecurringRuleTitle('');
    setSettlementLabel('');
    setExpenseBackLabel('Back to Ledger');
    setSettlementBackLabel('Back to Ledger');
    setRecurringBackLabel('Back to Recurring');
    setLedgerView('grouped');
    setLedgerDateRange(ALL_LEDGER_DATE_RANGE);
    viewBeforeRangeRef.current = null;
    pendingScrollToRecurringRef.current = false;
    pendingScrollToBackupsRef.current = false;
  }, [setSelectedExpenseId, setSelectedRecurringRuleId]);

  return {
    selectedExpenseId,
    setSelectedExpenseId,
    selectedRefundId,
    setSelectedRefundId,
    selectedCheckpointId,
    setSelectedCheckpointId,
    selectedRecurringRuleId,
    setSelectedRecurringRuleId,
    recurringInitialEdit,
    setRecurringInitialEdit,
    recurringRuleTitle,
    setRecurringRuleTitle,
    recurringBackLabel,
    setRecurringBackLabel,
    settlementLabel,
    setSettlementLabel,
    expenseBackLabel,
    setExpenseBackLabel,
    settlementBackLabel,
    setSettlementBackLabel,
    ledgerView,
    setLedgerView,
    ledgerDateRange,
    setLedgerDateRange,
    applyLedgerRouteState,
    pendingScrollToRecurringRef,
    pendingScrollToBackupsRef,
    applyTabState,
    switchTab,
    handleOpenExpense,
    handleBackFromExpense,
    handleOpenRecurring,
    handleBackFromRecurring,
    handleOpenSettlement,
    handleNavigateSettlementCheckpoint,
    handleBackFromSettlement,
    handleBackToLedgerFromSettlement,
    handleChangeLedgerView,
    handleChangeLedgerDateRange,
    handleViewRecurring,
    handleOpenSettingsBackups,
    flushPendingRecurringScroll,
    flushPendingBackupsScroll,
    resetDetailNavigationState,
  };
}
