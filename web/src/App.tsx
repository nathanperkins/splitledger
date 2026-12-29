import { useCallback, useEffect, useMemo, useRef, useState, type KeyboardEvent, type RefObject } from 'react';
import { createPortal } from 'react-dom';
import {
  api,
  ApiError,
  onMaintenanceBlocked,
  onUnauthorized,
  type ActivityLogDTO,
  type ExpenseDetailDTO,
  type GroupDetailDTO,
  type GroupSummaryDTO,
  type ImportDraftSummaryDTO,
  type LedgerResponse,
  type MaintenanceState,
  type RecurringRuleDTO,
  type SpendingSummaryDTO,
  type UserDTO,
} from './api/client';
import { clearAllExpenseDrafts } from './lib/expenseDraft';
import {
  buildGroupEventsURL,
  computeReconnectDelayMs,
  createRevalidationThrottle,
  DIALOG_STATE_EVENT_NAME,
  didSSEStateAdvance,
  LOCAL_MUTATION_ECHO_SUPPRESS_MS,
  parsePushRefreshMessage,
  parseSSEGroupEvent,
  REVALIDATE_MIN_INTERVAL_MS,
  shouldDeferLiveRefresh,
  shouldFlushPendingRefresh,
  shouldMaintainEventStream,
  type SSETrackedState,
} from './lib/liveRefresh';
import {
  clearOfflineSnapshot,
  isNetworkError,
  loadOfflineSnapshot,
  saveOfflineSnapshot,
} from './lib/offlineCache';
import {
  clearOtherUsersOfflineQueues,
  clearUserOfflineQueue,
  countOfflineQueue,
  flushOfflineQueue,
  loadOfflineQueue,
  removeQueuedExpense,
  type QueuedExpenseItem,
} from './lib/offlineQueue';
import {
  clearAllSharedFiles,
  clearPendingShareId,
  deleteSharedFiles,
  getPendingShareId,
  readSharedFiles,
  setPendingShareId,
} from './lib/shareIntake';
import {
  currentYear,
  currentYearMonth,
  currentYearQuarter,
  formatDateWithYear,
} from './lib/dates';
import { formatMinor, normalizeCurrency } from './lib/money';
import {
  buildRoutePath,
  clearPendingRoute,
  consumePendingRoute,
  isAppHistoryState,
  makeHistoryState,
  parseLocation,
  parseValidYear,
  parseValidYearMonth,
  parseValidYearQuarter,
  readHistoryBackCheckpointId,
  readHistoryBackExpenseId,
  readHistoryBackRuleId,
  readHistoryBackTo,
  readHistoryDepth,
  savePendingRoute,
  type AppRoute,
  type AppTab,
  type ExpenseBackOrigin,
  type LedgerViewMode,
} from './lib/router';
import { formatExpenseTitle } from './lib/expenseLabel';
import {
  normalizeSpendingCategory,
  normalizeSpendingTag,
  type SpendingPeriod,
  type SpendingScope,
  type SpendingViewMode,
} from './lib/spending';
import {
  formatFrequencyAdjective,
  formatFrequencyPerUnit,
} from './lib/recurring';
import { ActivityView } from './components/activity/ActivityView';
import { AddExpenseDialog } from './components/expenses/AddExpenseDialog';
import { AppMenu } from './components/ui/AppMenu';
import { BalanceCard, defaultSplitRatioLabel } from './components/ledger/BalanceCard';
import { ConfirmDialog } from './components/ui/ConfirmDialog';
import { ConnectedAppsDialog } from './components/groups/ConnectedAppsDialog';
import {
  AddMemberDialog,
  CreateGroupDialog,
  ProfileSettingsDialog,
} from './components/groups/GroupDialogs';
import { GroupSettingsView } from './components/groups/GroupSettingsView';
import { ImportView } from './components/imports/ImportView';
import { InviteAcceptView } from './components/groups/InviteAcceptView';
import { InvitePartnerDialog } from './components/groups/InvitePartnerDialog';
import { ItemDetailView } from './components/expenses/ItemDetailView';
import { LedgerFeed } from './components/ledger/LedgerFeed';
import {
  MaintenanceAdminBanner,
  MaintenanceControlDialog,
  MaintenanceSplash,
} from './components/ui/MaintenanceMode';
import { getTopOpenDialog, ModalDialog } from './components/ui/ModalDialog';
import {
  OfflineSignOutConfirmDialog,
  PendingSyncSection,
} from './components/ledger/PendingSyncSection';
import { RecurringDetailView } from './components/recurring/RecurringDetailView';
import { RecurringView } from './components/recurring/RecurringView';
import { SettlementDetailView } from './components/ledger/SettlementDetailView';
import { ScanReceiptDialog } from './components/receipts/ScanReceiptDialog';
import { SettleUpDialog } from './components/ledger/SettleUpDialog';
import { SpendingView } from './components/spending/SpendingView';
import { UserAvatar } from './components/ui/UserAvatar';

type AuthState =
  | { kind: 'loading' }
  | { kind: 'signed_out'; devUsers: UserDTO[]; devAuthEnabled: boolean }
  | { kind: 'signed_in'; user: UserDTO; devUsers: UserDTO[]; devAuthEnabled: boolean };

type ActiveTab = AppTab;

function readInitialRoute(): AppRoute {
  if (typeof window === 'undefined') {
    return { kind: 'root' };
  }
  const direct = parseLocation(window.location);
  if (direct.kind !== 'root') {
    clearPendingRoute();
    return direct;
  }
  if (window.location.pathname === '/' && !window.location.search) {
    const saved = consumePendingRoute();
    if (saved) {
      try {
        const parsedUrl = new URL(saved, window.location.origin);
        const restored = parseLocation({
          pathname: parsedUrl.pathname,
          search: parsedUrl.search,
        });
        if (restored.kind !== 'root') {
          const target =
            restored.kind === 'legacy-deep-link' && !restored.groupId
              ? parsedUrl.pathname + parsedUrl.search
              : buildRoutePath(restored);
          window.history.replaceState(makeHistoryState(0), '', target);
          return restored;
        }
      } catch {
        // Ignore malformed saved route.
      }
    }
  }
  return direct;
}

function extractRefundIdFromAudit(activity: ActivityLogDTO): string | null {
  for (const raw of [activity.after_json, activity.before_json]) {
    if (!raw) {
      continue;
    }
    try {
      const parsed = JSON.parse(raw) as { refund_id?: unknown };
      if (typeof parsed.refund_id === 'string' && parsed.refund_id.trim()) {
        return parsed.refund_id.trim();
      }
    } catch {
      // Ignore malformed JSON
    }
  }
  return null;
}

function computeBackLabel(state: unknown, fallbackLabel = 'Back to Ledger'): string {
  if (readHistoryDepth(state) === 0) {
    return fallbackLabel;
  }
  const backTo = readHistoryBackTo(state);
  if (backTo === 'spending') {
    return 'Back to Spending';
  }
  if (backTo === 'activity') {
    return 'Back to Activity';
  }
  if (backTo === 'settlement') {
    return 'Back to Settlement';
  }
  if (backTo === 'recurring') {
    return readHistoryBackRuleId(state) ? 'Back to Recurring Bill' : 'Back to Recurring';
  }
  if (backTo === 'settings') {
    return 'Back to Settings';
  }
  if (backTo === 'expense') {
    return 'Back to Expense';
  }
  if (backTo === 'ledger') {
    return 'Back to Ledger';
  }
  return 'Back';
}

export function App() {
  const [initialRoute] = useState<AppRoute>(() => readInitialRoute());
  const [auth, setAuth] = useState<AuthState>({ kind: 'loading' });
  const [authError, setAuthError] = useState('');
  const [inviteToken, setInviteToken] = useState<string | null>(() =>
    initialRoute.kind === 'invite' ? initialRoute.token : null,
  );

  const [groups, setGroups] = useState<GroupSummaryDTO[]>([]);
  const [groupsError, setGroupsError] = useState('');
  const [activeGroupId, setActiveGroupId] = useState<string | null>(() => {
    if (initialRoute.kind === 'root' || initialRoute.kind === 'invite') {
      return null;
    }
    return initialRoute.groupId;
  });
  const [groupDetail, setGroupDetail] = useState<GroupDetailDTO | null>(null);
  const [ledger, setLedger] = useState<LedgerResponse | null>(null);
  const [ledgerError, setLedgerError] = useState('');
  const [refreshTick, setRefreshTick] = useState(0);

  const [tab, setTab] = useState<ActiveTab>(() =>
    initialRoute.kind === 'tab' ? initialRoute.tab : 'ledger',
  );
  const [selectedExpenseId, setSelectedExpenseId] = useState<string | null>(() => {
    if (initialRoute.kind === 'expense') {
      return initialRoute.expenseId;
    }
    if (initialRoute.kind === 'legacy-deep-link') {
      return initialRoute.expenseId;
    }
    return null;
  });
  const [selectedRefundId, setSelectedRefundId] = useState<string | null>(() =>
    initialRoute.kind === 'expense' ? (initialRoute.refundId ?? null) : null,
  );
  const [selectedCheckpointId, setSelectedCheckpointId] = useState<string | null>(() =>
    initialRoute.kind === 'settlement' ? initialRoute.checkpointId : null,
  );
  const [selectedRecurringRuleId, setSelectedRecurringRuleId] = useState<string | null>(() =>
    initialRoute.kind === 'recurring' ? initialRoute.ruleId : null,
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
  const [searchQuery, setSearchQuery] = useState('');
  const [activeCategory, setActiveCategory] = useState('all');
  const [knownCategories, setKnownCategories] = useState<string[]>([]);
  const [activeTag, setActiveTag] = useState('all');
  const [knownTags, setKnownTags] = useState<string[]>([]);
  const [groupSuggestions, setGroupSuggestions] = useState<{
    groupId: string;
    tags: string[];
    metadataKeys: string[];
  } | null>(null);
  const [ledgerView, setLedgerView] = useState<LedgerViewMode>(() =>
    initialRoute.kind === 'tab' &&
    initialRoute.tab === 'ledger' &&
    initialRoute.ledgerView === 'chronological'
      ? 'chronological'
      : 'grouped',
  );
  const [chronologicalLoading, setChronologicalLoading] = useState(false);
  const [chronologicalLoadingMore, setChronologicalLoadingMore] = useState(false);
  const [chronologicalLoadMoreError, setChronologicalLoadMoreError] = useState('');
  const [showSettled, setShowSettled] = useState(false);
  const [settledLoading, setSettledLoading] = useState(false);
  const [settledLoadingMore, setSettledLoadingMore] = useState(false);
  const [settledLoadMoreError, setSettledLoadMoreError] = useState('');
  const settledLoadMoreAbortRef = useRef<AbortController | null>(null);
  const [confirmingRefundIds, setConfirmingRefundIds] = useState<Set<string>>(
    () => new Set(),
  );
  const confirmingRefundIdsRef = useRef<Set<string>>(new Set());
  const [busyRecurringIds, setBusyRecurringIds] = useState<Set<string>>(
    () => new Set(),
  );
  const busyRecurringIdsRef = useRef<Set<string>>(new Set());
  const [stopConfirmTarget, setStopConfirmTarget] = useState<{
    rule: RecurringRuleDTO;
    source: 'ledger' | 'recurring';
  } | null>(null);
  const [skipConfirmTarget, setSkipConfirmTarget] = useState<RecurringRuleDTO | null>(null);
  const [skipConfirmError, setSkipConfirmError] = useState('');

  const [spendingView, setSpendingView] = useState<SpendingViewMode>(() =>
    initialRoute.kind === 'tab' &&
    initialRoute.tab === 'spending' &&
    initialRoute.spendingView === 'tags'
      ? 'tags'
      : 'periods',
  );
  const [spendingPeriod, setSpendingPeriod] = useState<SpendingPeriod>(() =>
    initialRoute.kind === 'tab' && initialRoute.tab === 'spending' && initialRoute.period
      ? initialRoute.period
      : 'month',
  );
  const [spendingMonth, setSpendingMonth] = useState(() =>
    initialRoute.kind === 'tab' && initialRoute.tab === 'spending' && initialRoute.month
      ? initialRoute.month
      : currentYearMonth(),
  );
  const [spendingQuarter, setSpendingQuarter] = useState(() =>
    initialRoute.kind === 'tab' && initialRoute.tab === 'spending' && initialRoute.quarter
      ? initialRoute.quarter
      : currentYearQuarter(),
  );
  const [spendingYear, setSpendingYear] = useState(() =>
    initialRoute.kind === 'tab' && initialRoute.tab === 'spending' && initialRoute.year
      ? initialRoute.year
      : currentYear(),
  );
  const [spendingScope, setSpendingScope] = useState<SpendingScope>(() =>
    initialRoute.kind === 'tab' &&
    initialRoute.tab === 'spending' &&
    initialRoute.scope === 'my_share'
      ? 'my_share'
      : 'group',
  );
  const [spendingInvolvedOnly, setSpendingInvolvedOnly] = useState(() =>
    initialRoute.kind === 'tab' &&
    initialRoute.tab === 'spending' &&
    initialRoute.scope !== 'my_share' &&
    Boolean(initialRoute.involvedOnly),
  );
  const [spendingCategory, setSpendingCategory] = useState(() =>
    initialRoute.kind === 'tab' &&
    initialRoute.tab === 'spending' &&
    initialRoute.category
      ? initialRoute.category
      : '',
  );
  const [spendingTag, setSpendingTag] = useState(() =>
    initialRoute.kind === 'tab' &&
    initialRoute.tab === 'spending' &&
    initialRoute.tag
      ? initialRoute.tag
      : '',
  );
  const [spendingUntagged, setSpendingUntagged] = useState(() =>
    initialRoute.kind === 'tab' &&
    initialRoute.tab === 'spending' &&
    !initialRoute.tag &&
    Boolean(initialRoute.untagged),
  );
  const [spending, setSpending] = useState<SpendingSummaryDTO | null>(null);
  const [spendingLoading, setSpendingLoading] = useState(false);
  const [spendingError, setSpendingError] = useState('');
  const [spendingTrendMonths, setSpendingTrendMonths] = useState<3 | 6 | 12>(3);
  const [recurringRulesState, setRecurringRulesState] = useState<{
    groupId: string;
    rules: RecurringRuleDTO[];
  } | null>(null);
  const [recurringLoading, setRecurringLoading] = useState(false);
  const [recurringError, setRecurringError] = useState('');
  const [recurringStatus, setRecurringStatus] = useState('');

  const [importDraftsState, setImportDraftsState] = useState<{
    groupId: string;
    userId: string;
    drafts: ImportDraftSummaryDTO[];
  } | null>(null);
  const [importDraftsLoading, setImportDraftsLoading] = useState(false);
  const [importDraftsError, setImportDraftsError] = useState('');

  const [addExpenseOpen, setAddExpenseOpen] = useState(false);
  const [duplicateExpense, setDuplicateExpense] = useState<ExpenseDetailDTO | null>(null);
  const [addExpenseSession, setAddExpenseSession] = useState(0);
  const [expenseDetailRefreshTick, setExpenseDetailRefreshTick] = useState(0);
  const [scanReceiptOpen, setScanReceiptOpen] = useState(false);
  const [settleUpOpen, setSettleUpOpen] = useState(false);
  const [newGroupOpen, setNewGroupOpen] = useState(false);
  const [invitePartnerOpen, setInvitePartnerOpen] = useState(false);
  const [addMemberOpen, setAddMemberOpen] = useState(false);
  const [profileOpen, setProfileOpen] = useState(false);
  const [connectedAppsOpen, setConnectedAppsOpen] = useState(false);
  const [sharedReceiptFiles, setSharedReceiptFiles] = useState<File[] | undefined>(undefined);
  const [shareIntakeBanner, setShareIntakeBanner] = useState('');
  const [shareIntakeTick, setShareIntakeTick] = useState(0);
  const [offlineSnapshotSavedAt, setOfflineSnapshotSavedAt] = useState<string | null>(null);
  const offlineSnapshotSavedAtRef = useRef<string | null>(null);
  offlineSnapshotSavedAtRef.current = offlineSnapshotSavedAt;
  const [offlineRetrying, setOfflineRetrying] = useState(false);
  const [isBrowserOnline, setIsBrowserOnline] = useState(() =>
    typeof navigator === 'undefined' ? true : navigator.onLine !== false,
  );
  const isBrowserOnlineRef = useRef(isBrowserOnline);
  isBrowserOnlineRef.current = isBrowserOnline;
  const [offlineQueue, setOfflineQueue] = useState<QueuedExpenseItem[]>([]);
  const [offlineQueueSyncing, setOfflineQueueSyncing] = useState(false);
  const offlineAuthPausedRef = useRef(false);
  const pendingFlushOptsRef = useRef<{
    groupId?: string;
    onlyIds?: string[];
    retryFailed?: boolean;
  } | null>(null);
  const [editingQueuedItem, setEditingQueuedItem] = useState<QueuedExpenseItem | null>(null);
  const [signOutConfirmOpen, setSignOutConfirmOpen] = useState(false);
  const [signOutUnsyncedCount, setSignOutUnsyncedCount] = useState(0);
  const [signOutBusy, setSignOutBusy] = useState(false);
  const [bootstrapTick, setBootstrapTick] = useState(0);
  const [mcpConfig, setMcpConfig] = useState<{ enabled: boolean; url: string }>({
    enabled: false,
    url: '',
  });
  const [menuOpen, setMenuOpen] = useState(false);
  const closeMenu = useCallback(() => setMenuOpen(false), []);
  const [maintenance, setMaintenance] = useState<MaintenanceState | null>(null);
  const [maintenanceDialogOpen, setMaintenanceDialogOpen] = useState(false);
  const [maintenanceChecking, setMaintenanceChecking] = useState(false);
  const [maintenanceFeedback, setMaintenanceFeedback] = useState('');
  const [maintenanceActionBusy, setMaintenanceActionBusy] = useState(false);
  const [maintenanceActionError, setMaintenanceActionError] = useState('');

  const [importRefreshTick, setImportRefreshTick] = useState(0);
  const bumpImportDrafts = useCallback(() => {
    setImportRefreshTick((t) => t + 1);
  }, []);

  const switchSeqRef = useRef(0);
  const consumingShareIdRef = useRef<string | null>(null);
  const activeGroupIdRef = useRef(activeGroupId);
  activeGroupIdRef.current = activeGroupId;
  const tabRef = useRef<ActiveTab>(tab);
  tabRef.current = tab;
  const ledgerViewRef = useRef<LedgerViewMode>(ledgerView);
  ledgerViewRef.current = ledgerView;
  const spendingViewRef = useRef<SpendingViewMode>(spendingView);
  spendingViewRef.current = spendingView;
  const spendingPeriodRef = useRef<SpendingPeriod>(spendingPeriod);
  spendingPeriodRef.current = spendingPeriod;
  const spendingMonthRef = useRef(spendingMonth);
  spendingMonthRef.current = spendingMonth;
  const spendingQuarterRef = useRef(spendingQuarter);
  spendingQuarterRef.current = spendingQuarter;
  const spendingYearRef = useRef(spendingYear);
  spendingYearRef.current = spendingYear;
  const spendingScopeRef = useRef<SpendingScope>(spendingScope);
  spendingScopeRef.current = spendingScope;
  const spendingInvolvedOnlyRef = useRef(spendingInvolvedOnly);
  spendingInvolvedOnlyRef.current = spendingInvolvedOnly;
  const spendingCategoryRef = useRef(spendingCategory);
  spendingCategoryRef.current = spendingCategory;
  const spendingTagRef = useRef(spendingTag);
  spendingTagRef.current = spendingTag;
  const spendingUntaggedRef = useRef(spendingUntagged);
  spendingUntaggedRef.current = spendingUntagged;
  const inviteTokenRef = useRef(inviteToken);
  inviteTokenRef.current = inviteToken;
  const groupsRef = useRef(groups);
  groupsRef.current = groups;
  const navDepthRef = useRef<number>(
    typeof window !== 'undefined' ? readHistoryDepth(window.history.state) : 0,
  );
  const preserveLedgerErrorRef = useRef(false);
  const preserveRecurringErrorRef = useRef(false);
  const pendingScrollToRecurringRef = useRef(false);
  const pendingScrollToBackupsRef = useRef(false);
  const ledgerTabRef = useRef<HTMLButtonElement>(null);
  const spendingTabRef = useRef<HTMLButtonElement>(null);
  const activityTabRef = useRef<HTMLButtonElement>(null);
  const importTabRef = useRef<HTMLButtonElement>(null);
  const recurringTabRef = useRef<HTMLButtonElement>(null);
  const settingsTabRef = useRef<HTMLButtonElement>(null);

  const [authLost, setAuthLost] = useState(false);
  const authLostRef = useRef(false);
  authLostRef.current = authLost;
  const [isTabVisible, setIsTabVisible] = useState(() =>
    typeof document === 'undefined' ? true : document.visibilityState !== 'hidden',
  );
  const [hasOpenDialog, setHasOpenDialog] = useState(false);
  const [topOpenDialog, setTopOpenDialog] = useState<HTMLDialogElement | null>(null);
  const [inlineEditActive, setInlineEditActive] = useState(false);
  const inlineEditActiveRef = useRef(inlineEditActive);
  inlineEditActiveRef.current = inlineEditActive;
  const [pendingLiveUpdate, setPendingLiveUpdate] = useState(false);
  const lastSeenGroupRevRef = useRef<SSETrackedState>({
    groupId: '',
    rev: null,
    epoch: null,
  });
  const pendingLocalMutationUntilRef = useRef(0);
  const revalidateThrottleRef = useRef(createRevalidationThrottle(REVALIDATE_MIN_INTERVAL_MS));
  const lastGroupDetailIdRef = useRef('');
  const lastLedgerQueryKeyRef = useRef('');
  const lastSpendingQueryKeyRef = useRef('');
  const lastRecurringGroupIdRef = useRef('');
  const lastImportDraftsGroupIdRef = useRef('');
  const activeEventSourceRef = useRef<EventSource | null>(null);

  const bumpRefresh = useCallback(() => {
    setRefreshTick((t) => t + 1);
  }, []);

  const bumpMutationRefresh = useCallback(() => {
    pendingLocalMutationUntilRef.current = Date.now() + LOCAL_MUTATION_ECHO_SUPPRESS_MS;
    setRefreshTick((t) => t + 1);
  }, []);

  const readTopOpenDialog = useCallback((): HTMLDialogElement | null => {
    return getTopOpenDialog();
  }, []);

  const requestLiveRefresh = useCallback((opts?: { fromEchoSource?: boolean }) => {
    const dialogOpen = readTopOpenDialog() !== null;
    if (shouldDeferLiveRefresh(dialogOpen, inlineEditActiveRef.current)) {
      if (opts?.fromEchoSource && Date.now() < pendingLocalMutationUntilRef.current) {
        return;
      }
      setPendingLiveUpdate(true);
      return;
    }
    setPendingLiveUpdate(false);
    revalidateThrottleRef.current.markRun(Date.now());
    bumpRefresh();
  }, [bumpRefresh, readTopOpenDialog]);

  const applyLiveRefreshNow = useCallback(() => {
    setPendingLiveUpdate(false);
    revalidateThrottleRef.current.markRun(Date.now());
    bumpRefresh();
  }, [bumpRefresh]);

  const closeActiveEventSource = useCallback(() => {
    if (activeEventSourceRef.current) {
      activeEventSourceRef.current.close();
      activeEventSourceRef.current = null;
    }
  }, []);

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
  }, []);

  const navigate = useCallback(
    (
      route: AppRoute,
      options?: {
        replace?: boolean;
        backTo?: ExpenseBackOrigin;
        backCheckpointId?: string;
        backRuleId?: string;
        backExpenseId?: string;
      },
    ) => {
      if (typeof window === 'undefined') {
        return;
      }
      const target = buildRoutePath(route);
      const current = window.location.pathname + window.location.search;
      const replace = Boolean(options?.replace);

      if (replace) {
        const depth = readHistoryDepth(window.history.state);
        navDepthRef.current = depth;
        if (target !== current || !isAppHistoryState(window.history.state)) {
          window.history.replaceState(
            makeHistoryState(
              depth,
              options?.backTo,
              options?.backCheckpointId,
              options?.backRuleId,
              options?.backExpenseId,
            ),
            '',
            target,
          );
        }
        return;
      }
      if (target === current) {
        return;
      }
      const nextDepth = readHistoryDepth(window.history.state) + 1;
      navDepthRef.current = nextDepth;
      window.history.pushState(
        makeHistoryState(
          nextDepth,
          options?.backTo,
          options?.backCheckpointId,
          options?.backRuleId,
          options?.backExpenseId,
        ),
        '',
        target,
      );
    },
    [],
  );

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
    [bumpImportDrafts],
  );

  const buildSpendingRoute = useCallback(
    (
      groupId: string,
      overrides?: {
        spendingView?: SpendingViewMode;
        period?: SpendingPeriod;
        month?: string;
        quarter?: string;
        year?: string;
        scope?: SpendingScope;
        category?: string;
        tag?: string;
        untagged?: boolean;
        involvedOnly?: boolean;
      },
    ): AppRoute => {
      const spendingView = overrides?.spendingView ?? spendingViewRef.current;
      const period = overrides?.period ?? spendingPeriodRef.current;
      const month = overrides?.month ?? spendingMonthRef.current;
      const quarter = overrides?.quarter ?? spendingQuarterRef.current;
      const year = overrides?.year ?? spendingYearRef.current;
      const scope = overrides?.scope ?? spendingScopeRef.current;
      const category = normalizeSpendingCategory(
        overrides?.category ?? spendingCategoryRef.current,
      );
      const hasTagOverride = overrides !== undefined && 'tag' in overrides;
      const hasUntaggedOverride =
        overrides !== undefined && 'untagged' in overrides;
      let tag = normalizeSpendingTag(
        hasTagOverride ? overrides.tag : spendingTagRef.current,
      );
      let untagged = hasUntaggedOverride
        ? Boolean(overrides.untagged)
        : spendingUntaggedRef.current;
      if (hasTagOverride && tag) {
        untagged = false;
      } else if (hasUntaggedOverride && untagged) {
        tag = '';
      } else if (tag && untagged) {
        untagged = false;
      }
      if (spendingView === 'tags') {
        return {
          kind: 'tab',
          groupId,
          tab: 'spending',
          spendingView: 'tags',
          ...(scope === 'my_share' ? { scope } : {}),
          ...(tag ? { tag } : {}),
          ...(untagged ? { untagged: true } : {}),
        };
      }
      const involvedOnly =
        scope === 'my_share'
          ? false
          : (overrides?.involvedOnly ?? spendingInvolvedOnlyRef.current);
      const hasNonDefaultMonth = period === 'month' && month !== currentYearMonth();
      const hasNonDefaultQuarter = period === 'quarter' && quarter !== currentYearQuarter();
      const hasNonDefaultYear = period === 'year' && year !== currentYear();
      return {
        kind: 'tab',
        groupId,
        tab: 'spending',
        ...(period !== 'month' ? { period } : {}),
        ...(hasNonDefaultMonth ? { month } : {}),
        ...(hasNonDefaultQuarter ? { quarter } : {}),
        ...(hasNonDefaultYear ? { year } : {}),
        ...(scope === 'my_share' ? { scope } : {}),
        ...(category ? { category } : {}),
        ...(tag ? { tag } : {}),
        ...(untagged ? { untagged: true } : {}),
        ...(involvedOnly ? { involvedOnly: true } : {}),
      };
    },
    [],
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
          : nextTab === 'ledger' && ledgerViewRef.current === 'chronological'
            ? {
                kind: 'tab',
                groupId: targetGroupId,
                tab: 'ledger',
                ledgerView: 'chronological',
              }
            : { kind: 'tab', groupId: targetGroupId, tab: nextTab };
      navigate(route, { replace: options?.replace });
    },
    [applyTabState, buildSpendingRoute, navigate],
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
      setExpenseBackLabel(
        origin === 'spending'
          ? 'Back to Spending'
          : origin === 'activity'
            ? 'Back to Activity'
            : origin === 'settlement'
              ? 'Back to Settlement'
              : origin === 'recurring'
                ? 'Back to Recurring Bill'
                : origin === 'settings'
                  ? 'Back to Settings'
                  : 'Back to Ledger',
      );
      if (gid) {
        navigate(
          { kind: 'expense', groupId: gid, expenseId },
          { backTo: origin, backCheckpointId, backRuleId },
        );
      }
    },
    [navigate],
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
          : {
              kind: 'tab',
              groupId: gid,
              tab: fallbackTab,
            },
      );
    }
  }, [applyTabState, buildSpendingRoute, navigate]);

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
      setRecurringBackLabel(
        origin === 'activity'
          ? 'Back to Activity'
          : origin === 'recurring'
            ? 'Back to Recurring'
            : origin === 'settings'
              ? 'Back to Settings'
              : origin === 'expense'
                ? 'Back to Expense'
                : 'Back to Ledger',
      );
      if (gid) {
        navigate(
          { kind: 'recurring', groupId: gid, ruleId },
          { backTo: origin, backExpenseId: options?.backExpenseId },
        );
      }
    },
    [navigate],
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
      navigate({ kind: 'tab', groupId: gid, tab: fallbackTab });
    }
  }, [applyTabState, navigate]);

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
        navigate(
          { kind: 'settlement', groupId: gid, checkpointId },
          { backTo: origin },
        );
      }
    },
    [navigate],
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
    [navigate],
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
      navigate({ kind: 'tab', groupId: gid, tab: 'ledger' });
    }
  }, [applyTabState, navigate]);

  const handleBackToLedgerFromSettlement = useCallback(() => {
    const gid = activeGroupIdRef.current;
    setSelectedCheckpointId(null);
    setSettlementLabel('');
    setSettlementBackLabel('Back to Ledger');
    applyTabState('ledger');
    if (gid) {
      navigate(
        ledgerViewRef.current === 'chronological'
          ? { kind: 'tab', groupId: gid, tab: 'ledger', ledgerView: 'chronological' }
          : { kind: 'tab', groupId: gid, tab: 'ledger' },
      );
    }
  }, [applyTabState, navigate]);

  const handleChangeSpendingView = useCallback(
    (nextView: SpendingViewMode) => {
      setSpendingView(nextView);
      if (nextView === 'periods') {
        setSpendingTag('');
        setSpendingUntagged(false);
      }
      if (activeGroupIdRef.current && tabRef.current === 'spending') {
        navigate(
          buildSpendingRoute(activeGroupIdRef.current, {
            spendingView: nextView,
            ...(nextView === 'periods' ? { tag: '', untagged: false } : {}),
          }),
          { replace: true },
        );
      }
    },
    [buildSpendingRoute, navigate],
  );

  const handleAutoSelectSpendingTag = useCallback(
    (tag: string, untagged: boolean) => {
      if (untagged) {
        setSpendingTag('');
        setSpendingUntagged(true);
        if (activeGroupIdRef.current && tabRef.current === 'spending') {
          navigate(
            buildSpendingRoute(activeGroupIdRef.current, {
              spendingView: 'tags',
              tag: '',
              untagged: true,
            }),
            { replace: true },
          );
        }
        return;
      }
      const normalized = normalizeSpendingTag(tag);
      if (!normalized) {
        return;
      }
      setSpendingTag(normalized);
      setSpendingUntagged(false);
      if (activeGroupIdRef.current && tabRef.current === 'spending') {
        navigate(
          buildSpendingRoute(activeGroupIdRef.current, {
            spendingView: 'tags',
            tag: normalized,
            untagged: false,
          }),
          { replace: true },
        );
      }
    },
    [buildSpendingRoute, navigate],
  );

  const handleChangeSpendingPeriod = useCallback(
    (nextPeriod: SpendingPeriod) => {
      setSpendingPeriod(nextPeriod);
      if (activeGroupIdRef.current && tabRef.current === 'spending') {
        navigate(buildSpendingRoute(activeGroupIdRef.current, { period: nextPeriod }), {
          replace: true,
        });
      }
    },
    [buildSpendingRoute, navigate],
  );

  const handleChangeSpendingMonth = useCallback(
    (nextMonth: string) => {
      const valid = parseValidYearMonth(nextMonth) ?? currentYearMonth();
      setSpendingMonth(valid);
      if (activeGroupIdRef.current && tabRef.current === 'spending') {
        navigate(buildSpendingRoute(activeGroupIdRef.current, { month: valid }), {
          replace: true,
        });
      }
    },
    [buildSpendingRoute, navigate],
  );

  const handleChangeSpendingQuarter = useCallback(
    (nextQuarter: string) => {
      const valid = parseValidYearQuarter(nextQuarter) ?? currentYearQuarter();
      setSpendingQuarter(valid);
      if (activeGroupIdRef.current && tabRef.current === 'spending') {
        navigate(buildSpendingRoute(activeGroupIdRef.current, { quarter: valid }), {
          replace: true,
        });
      }
    },
    [buildSpendingRoute, navigate],
  );

  const handleChangeSpendingYear = useCallback(
    (nextYear: string) => {
      const valid = parseValidYear(nextYear) ?? currentYear();
      setSpendingYear(valid);
      if (activeGroupIdRef.current && tabRef.current === 'spending') {
        navigate(buildSpendingRoute(activeGroupIdRef.current, { year: valid }), {
          replace: true,
        });
      }
    },
    [buildSpendingRoute, navigate],
  );

  const handleChangeSpendingScope = useCallback(
    (nextScope: SpendingScope) => {
      setSpendingScope(nextScope);
      if (nextScope === 'my_share') {
        setSpendingInvolvedOnly(false);
      }
      if (activeGroupIdRef.current && tabRef.current === 'spending') {
        navigate(
          buildSpendingRoute(activeGroupIdRef.current, {
            scope: nextScope,
            ...(nextScope === 'my_share' ? { involvedOnly: false } : {}),
          }),
          { replace: true },
        );
      }
    },
    [buildSpendingRoute, navigate],
  );

  const handleDrillDownSpendingMonth = useCallback(
    (targetMonth: string) => {
      const valid = parseValidYearMonth(targetMonth) ?? currentYearMonth();
      setSpendingPeriod('month');
      setSpendingMonth(valid);
      if (activeGroupIdRef.current && tabRef.current === 'spending') {
        navigate(
          buildSpendingRoute(activeGroupIdRef.current, { period: 'month', month: valid }),
          { replace: true },
        );
      }
    },
    [buildSpendingRoute, navigate],
  );

  const handleDrillDownSpendingYear = useCallback(
    (targetYear: string) => {
      const valid = parseValidYear(targetYear) ?? currentYear();
      setSpendingPeriod('year');
      setSpendingYear(valid);
      if (activeGroupIdRef.current && tabRef.current === 'spending') {
        navigate(
          buildSpendingRoute(activeGroupIdRef.current, { period: 'year', year: valid }),
          { replace: true },
        );
      }
    },
    [buildSpendingRoute, navigate],
  );

  const handleChangeSpendingInvolvedOnly = useCallback(
    (next: boolean) => {
      setSpendingInvolvedOnly(next);
      if (activeGroupIdRef.current && tabRef.current === 'spending') {
        navigate(
          buildSpendingRoute(activeGroupIdRef.current, { involvedOnly: next }),
          { replace: true },
        );
      }
    },
    [buildSpendingRoute, navigate],
  );

  const handleSelectSpendingCategory = useCallback(
    (nextCategory: string) => {
      const normalized = normalizeSpendingCategory(nextCategory);
      setSpendingCategory(normalized);
      if (activeGroupIdRef.current && tabRef.current === 'spending') {
        navigate(
          buildSpendingRoute(activeGroupIdRef.current, { category: normalized }),
          { replace: true },
        );
      }
    },
    [buildSpendingRoute, navigate],
  );

  const handleSelectSpendingTag = useCallback(
    (nextTag: string) => {
      const normalized = normalizeSpendingTag(nextTag);
      setSpendingTag(normalized);
      if (normalized) {
        setSpendingUntagged(false);
      }
      if (activeGroupIdRef.current && tabRef.current === 'spending') {
        navigate(
          buildSpendingRoute(activeGroupIdRef.current, {
            tag: normalized,
            ...(normalized ? { untagged: false } : {}),
          }),
          { replace: true },
        );
      }
    },
    [buildSpendingRoute, navigate],
  );

  const handleSelectSpendingUntagged = useCallback(
    (nextUntagged: boolean) => {
      setSpendingUntagged(nextUntagged);
      if (nextUntagged) {
        setSpendingTag('');
      }
      if (activeGroupIdRef.current && tabRef.current === 'spending') {
        navigate(
          buildSpendingRoute(activeGroupIdRef.current, {
            untagged: nextUntagged,
            ...(nextUntagged ? { tag: '' } : {}),
          }),
          { replace: true },
        );
      }
    },
    [buildSpendingRoute, navigate],
  );

  const handleClearSpendingFilters = useCallback(() => {
    setSpendingCategory('');
    setSpendingTag('');
    setSpendingUntagged(false);
    setSpendingInvolvedOnly(false);
    if (activeGroupIdRef.current && tabRef.current === 'spending') {
      navigate(
        buildSpendingRoute(activeGroupIdRef.current, {
          category: '',
          tag: '',
          untagged: false,
          involvedOnly: false,
        }),
        { replace: true },
      );
    }
  }, [buildSpendingRoute, navigate]);

  const handleChangeLedgerView = useCallback(
    (nextView: LedgerViewMode) => {
      if (nextView === ledgerViewRef.current) {
        return;
      }
      preserveLedgerErrorRef.current = false;
      setLedgerError('');
      setLedgerView(nextView);
      if (activeGroupIdRef.current && tabRef.current === 'ledger') {
        navigate(
          nextView === 'chronological'
            ? {
                kind: 'tab',
                groupId: activeGroupIdRef.current,
                tab: 'ledger',
                ledgerView: 'chronological',
              }
            : {
                kind: 'tab',
                groupId: activeGroupIdRef.current,
                tab: 'ledger',
              },
          { replace: true },
        );
      }
    },
    [navigate],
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
  }, [switchTab, scrollAndFocusRecurringSection]);

  useEffect(() => {
    const hasCurrentGroup = groupDetail !== null && groupDetail.id === activeGroupId;
    const hasCurrentRecurring =
      recurringRulesState !== null && recurringRulesState.groupId === activeGroupId;
    if (
      tab !== 'recurring' ||
      !hasCurrentGroup ||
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
    groupDetail,
    recurringRulesState,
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
    const hasCurrentGroup = groupDetail !== null && groupDetail.id === activeGroupId;
    if (tab !== 'settings' || !hasCurrentGroup || !pendingScrollToBackupsRef.current) {
      return;
    }
    const frame = window.requestAnimationFrame(() => {
      if (scrollAndFocusSettingsBackups()) {
        pendingScrollToBackupsRef.current = false;
      }
    });
    return () => window.cancelAnimationFrame(frame);
  }, [tab, groupDetail, activeGroupId, scrollAndFocusSettingsBackups]);

  const tabBarVisible =
    auth.kind === 'signed_in' &&
    !inviteToken &&
    Boolean(activeGroupId) &&
    !selectedExpenseId &&
    !selectedCheckpointId &&
    !selectedRecurringRuleId;

  useEffect(() => {
    if (
      !tabBarVisible ||
      pendingScrollToRecurringRef.current ||
      pendingScrollToBackupsRef.current
    ) {
      return;
    }
    const refs: Record<ActiveTab, RefObject<HTMLButtonElement | null>> = {
      ledger: ledgerTabRef,
      spending: spendingTabRef,
      activity: activityTabRef,
      import: importTabRef,
      recurring: recurringTabRef,
      settings: settingsTabRef,
    };
    const activeTabEl = refs[tab].current;
    if (!activeTabEl || typeof activeTabEl.scrollIntoView !== 'function') {
      return;
    }
    activeTabEl.scrollIntoView({ block: 'nearest', inline: 'nearest' });
  }, [tab, tabBarVisible]);

  const resetGroupViewState = useCallback((opts?: { preserveScanReceipt?: boolean }) => {
    const preserveScan = Boolean(opts?.preserveScanReceipt);
    if (!preserveScan) {
      setGroupDetail(null);
    }
    setLedger(null);
    setSpending(null);
    setSpendingView('periods');
    setSpendingPeriod('month');
    setSpendingMonth(currentYearMonth());
    setSpendingQuarter(currentYearQuarter());
    setSpendingYear(currentYear());
    setSpendingScope('group');
    setSpendingInvolvedOnly(false);
    setSpendingCategory('');
    setSpendingTag('');
    setSpendingUntagged(false);
    setRecurringRulesState(null);
    setImportDraftsState(null);
    setImportDraftsLoading(false);
    setImportDraftsError('');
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
    setStopConfirmTarget(null);
    setSkipConfirmTarget(null);
    setSkipConfirmError('');
    setAddExpenseOpen(false);
    setDuplicateExpense(null);
    if (!preserveScan) {
      setScanReceiptOpen(false);
      setSharedReceiptFiles(undefined);
    }
    setInvitePartnerOpen(false);
    setSearchQuery('');
    setActiveCategory('all');
    setKnownCategories([]);
    setActiveTag('all');
    setKnownTags([]);
    setGroupSuggestions(null);
    setLedgerView('grouped');
    setChronologicalLoading(false);
    setChronologicalLoadingMore(false);
    setChronologicalLoadMoreError('');
    setShowSettled(false);
    settledLoadMoreAbortRef.current?.abort();
    settledLoadMoreAbortRef.current = null;
    setSettledLoadingMore(false);
    setSettledLoadMoreError('');
    confirmingRefundIdsRef.current.clear();
    setConfirmingRefundIds(new Set());
    busyRecurringIdsRef.current.clear();
    setBusyRecurringIds(new Set());
    pendingScrollToRecurringRef.current = false;
    pendingScrollToBackupsRef.current = false;
    preserveLedgerErrorRef.current = false;
    preserveRecurringErrorRef.current = false;
    setLedgerError('');
    setSpendingError('');
    setRecurringError('');
    setRecurringStatus('');
    setPendingLiveUpdate(false);
    setInlineEditActive(false);
    lastGroupDetailIdRef.current = '';
    lastLedgerQueryKeyRef.current = '';
    lastSpendingQueryKeyRef.current = '';
    lastRecurringGroupIdRef.current = '';
    lastImportDraftsGroupIdRef.current = '';
  }, []);

  // Initial auth + maintenance bootstrap: single 200 OK session probe avoids 401/403 console errors.
  useEffect(() => {
    const controller = new AbortController();
    let cancelled = false;

    async function bootstrap() {
      const maintenancePromise = api
        .getMaintenanceStatus(controller.signal)
        .catch(() => null);
      try {
        const [session, maintStatus] = await Promise.all([
          api.getSession(controller.signal),
          maintenancePromise,
        ]);
        let devUsers: UserDTO[] = [];
        if (session.dev_auth_enabled) {
          const res = await api.listDevUsers(controller.signal);
          devUsers = res.users;
        }
        if (cancelled) {
          return;
        }
        if (maintStatus) {
          setMaintenance(maintStatus);
        }
        setMcpConfig({
          enabled: Boolean(session.mcp_enabled),
          url: session.mcp_url ?? '',
        });
        if (session.authenticated && session.user) {
          setAuthLost(false);
          setOfflineSnapshotSavedAt(null);
          setOfflineRetrying(false);
          setAuth({
            kind: 'signed_in',
            user: session.user,
            devUsers,
            devAuthEnabled: session.dev_auth_enabled,
          });
          bumpRefresh();
        } else {
          setOfflineSnapshotSavedAt(null);
          setOfflineRetrying(false);
          clearOfflineSnapshot();
          clearAllExpenseDrafts();
          setAuth({
            kind: 'signed_out',
            devUsers,
            devAuthEnabled: session.dev_auth_enabled,
          });
        }
      } catch (err) {
        if (cancelled) {
          return;
        }
        setOfflineRetrying(false);
        const maintStatus = await maintenancePromise;
        if (!cancelled && maintStatus) {
          setMaintenance(maintStatus);
        }
        if (isNetworkError(err)) {
          const snapshot = loadOfflineSnapshot();
          if (snapshot) {
            setAuthError('');
            setGroupsError('');
            setLedgerError('');
            setOfflineSnapshotSavedAt(snapshot.savedAt);
            setGroups([snapshot.group]);
            setGroupDetail(snapshot.group);
            setLedger(snapshot.ledger);
            setActiveGroupId(snapshot.group.id);
            setGroupsReadyForUser(snapshot.user.id);
            setTab('ledger');
            setAuth({
              kind: 'signed_in',
              user: snapshot.user,
              devUsers: [],
              devAuthEnabled: false,
            });
            return;
          }
        }
        setAuthError(
          err instanceof Error ? err.message : 'Unable to reach backend server.',
        );
        setAuth({ kind: 'signed_out', devUsers: [], devAuthEnabled: false });
      }
    }

    void bootstrap();
    return () => {
      cancelled = true;
      controller.abort();
    };
  }, [bootstrapTick, bumpRefresh]);

  // Clear cached offline snapshot, drafts, and live event stream immediately on any 401 response.
  // Queued offline expenses remain stored under the same user's id until they re-auth
  // (or are cleared automatically if a different user signs in).
  useEffect(() => {
    return onUnauthorized(() => {
      setAuthLost(true);
      offlineAuthPausedRef.current = true;
      closeActiveEventSource();
      lastSeenGroupRevRef.current = { groupId: '', rev: null, epoch: null };
      setPendingLiveUpdate(false);
      setInlineEditActive(false);
      clearOfflineSnapshot();
      clearAllExpenseDrafts();
      setOfflineSnapshotSavedAt(null);
      setEditingQueuedItem(null);
      setAddExpenseOpen(false);
    });
  }, [closeActiveEventSource]);

  // Track browser online/offline state and automatically retry when connectivity returns.
  useEffect(() => {
    const handleOnline = () => {
      setIsBrowserOnline(true);
      if (offlineSnapshotSavedAtRef.current) {
        setOfflineRetrying(true);
        setBootstrapTick((t) => t + 1);
      }
    };
    const handleOffline = () => {
      setIsBrowserOnline(false);
    };
    window.addEventListener('online', handleOnline);
    window.addEventListener('offline', handleOffline);
    return () => {
      window.removeEventListener('online', handleOnline);
      window.removeEventListener('offline', handleOffline);
    };
  }, []);

  const isCurrentUserAdmin = auth.kind === 'signed_in' && Boolean(auth.user.is_admin);
  const isCurrentUserAdminRef = useRef(isCurrentUserAdmin);
  isCurrentUserAdminRef.current = isCurrentUserAdmin;
  const maintenanceBlocksCurrentUser = Boolean(maintenance?.enabled && !isCurrentUserAdmin);

  // Immediately flip into splash screen if any API call returns 503 with maintenance state.
  useEffect(() => {
    return onMaintenanceBlocked((next) => {
      setMaintenance(next);
      setMaintenanceFeedback('');
      if (!isCurrentUserAdminRef.current) {
        switchSeqRef.current += 1;
        setAddExpenseOpen(false);
        setDuplicateExpense(null);
        setScanReceiptOpen(false);
        setSettleUpOpen(false);
        setNewGroupOpen(false);
        setInvitePartnerOpen(false);
        setAddMemberOpen(false);
        setProfileOpen(false);
        setMenuOpen(false);
        setMaintenanceDialogOpen(false);
        setStopConfirmTarget(null);
        setSkipConfirmTarget(null);
        setSkipConfirmError('');
        resetGroupViewState();
        setGroups([]);
        setGroupsError('');
        setActiveGroupId(null);
        setGroupsReadyForUser(null);
      }
    });
  }, [resetGroupViewState]);

  // Gentle periodic check while a non-admin or signed-out user is on the maintenance splash page.
  useEffect(() => {
    if (!maintenanceBlocksCurrentUser || auth.kind === 'loading') {
      return;
    }
    let activeController: AbortController | null = null;
    const id = window.setInterval(() => {
      if (document.hidden) {
        return;
      }
      activeController?.abort();
      const controller = new AbortController();
      activeController = controller;
      void api
        .getMaintenanceStatus(controller.signal)
        .then((next) => {
          if (controller.signal.aborted) {
            return;
          }
          setMaintenance(next);
          if (!next.enabled) {
            setMaintenanceFeedback('');
            bumpRefresh();
          }
        })
        .catch(() => {
          // Keep showing current splash state until next check succeeds.
        });
    }, 60_000);
    return () => {
      window.clearInterval(id);
      activeController?.abort();
    };
  }, [maintenanceBlocksCurrentUser, auth.kind, bumpRefresh]);

  const currentUserId = auth.kind === 'signed_in' ? auth.user.id : null;
  const [groupsReadyForUser, setGroupsReadyForUser] = useState<string | null>(null);
  const currentUserIdRef = useRef(currentUserId);
  currentUserIdRef.current = currentUserId;
  const groupsReadyForUserRef = useRef(groupsReadyForUser);
  groupsReadyForUserRef.current = groupsReadyForUser;

  const offlineQueueFlushingRef = useRef(false);

  const runOfflineQueueFlush = useCallback(
    async (opts?: { groupId?: string; onlyIds?: string[]; retryFailed?: boolean }) => {
      const uid = currentUserIdRef.current;
      if (!uid || offlineAuthPausedRef.current || !isBrowserOnlineRef.current) {
        return;
      }
      if (offlineQueueFlushingRef.current) {
        const prev = pendingFlushOptsRef.current;
        pendingFlushOptsRef.current = prev
          ? {
              retryFailed: Boolean(prev.retryFailed || opts?.retryFailed),
            }
          : { ...(opts ?? {}) };
        return;
      }
      offlineQueueFlushingRef.current = true;
      setOfflineQueueSyncing(true);
      try {
        let nextOpts: { groupId?: string; onlyIds?: string[]; retryFailed?: boolean } | undefined =
          opts;
        for (;;) {
          const activeUid = currentUserIdRef.current;
          if (!activeUid || offlineAuthPausedRef.current || !isBrowserOnlineRef.current) {
            break;
          }
          const result = await flushOfflineQueue({
            userId: activeUid,
            createExpense: (groupId, body, idempotencyKey) =>
              api.createExpense(groupId, body, idempotencyKey),
            groupId: nextOpts?.groupId,
            onlyIds: nextOpts?.onlyIds,
            retryFailed: nextOpts?.retryFailed,
            isOnline: () =>
              typeof navigator === 'undefined'
                ? isBrowserOnlineRef.current
                : navigator.onLine !== false,
            onUpdate: (items) => {
              if (currentUserIdRef.current === activeUid) {
                setOfflineQueue(items);
              }
            },
            onItemSynced: () => {
              if (currentUserIdRef.current === activeUid) {
                bumpRefresh();
              }
            },
            onUnauthorized: () => {
              offlineAuthPausedRef.current = true;
            },
          });
          if (currentUserIdRef.current === activeUid && !result.skipped) {
            setOfflineQueue(result.items);
          }
          const queued = pendingFlushOptsRef.current;
          pendingFlushOptsRef.current = null;
          if (!queued || result.pausedReason) {
            break;
          }
          nextOpts = queued;
        }
      } finally {
        offlineQueueFlushingRef.current = false;
        pendingFlushOptsRef.current = null;
        if (currentUserIdRef.current === uid) {
          setOfflineQueueSyncing(false);
        }
      }
    },
    [bumpRefresh],
  );

  // Load current user's offline queue and clear any other user's queue immediately on sign-in.
  useEffect(() => {
    if (!currentUserId) {
      setOfflineQueue([]);
      setEditingQueuedItem(null);
      return;
    }
    offlineAuthPausedRef.current = false;
    clearOtherUsersOfflineQueues(currentUserId);
    setOfflineQueue(loadOfflineQueue(currentUserId));
  }, [currentUserId]);

  // Auto-flush queued offline expenses on initial online signed-in load, online event,
  // visibilitychange (foreground), and window focus (no Service Worker Background Sync).
  useEffect(() => {
    if (!currentUserId || maintenanceBlocksCurrentUser || offlineSnapshotSavedAt || !isBrowserOnline) {
      return;
    }
    const triggerFlush = () => {
      if (offlineAuthPausedRef.current) {
        return;
      }
      if (loadOfflineQueue(currentUserId).some((it) => it.status === 'pending')) {
        void runOfflineQueueFlush();
      }
    };
    triggerFlush();

    const handleVisibility = () => {
      if (document.visibilityState === 'visible') {
        triggerFlush();
      }
    };
    const handleFocus = () => {
      triggerFlush();
    };
    window.addEventListener('online', triggerFlush);
    document.addEventListener('visibilitychange', handleVisibility);
    window.addEventListener('focus', handleFocus);
    return () => {
      window.removeEventListener('online', triggerFlush);
      document.removeEventListener('visibilitychange', handleVisibility);
      window.removeEventListener('focus', handleFocus);
    };
  }, [currentUserId, maintenanceBlocksCurrentUser, offlineSnapshotSavedAt, isBrowserOnline, runOfflineQueueFlush]);

  // Sync browser Back/Forward (popstate) into app state without ever calling pushState.
  useEffect(() => {
    const closeTransientModals = () => {
      setAddExpenseOpen(false);
      setDuplicateExpense(null);
      setScanReceiptOpen(false);
      setSettleUpOpen(false);
      setNewGroupOpen(false);
      setInvitePartnerOpen(false);
      setAddMemberOpen(false);
      setProfileOpen(false);
      setMenuOpen(false);
      setMaintenanceDialogOpen(false);
      setStopConfirmTarget(null);
      setSkipConfirmTarget(null);
      setSkipConfirmError('');
    };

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
        if (isAuthorizedReady && authorizedGroups.length > 0) {
          const fallbackId = authorizedGroups[0].id;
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
          setLedgerView('grouped');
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
          setLedgerView('grouped');
        }
        return;
      }

      let targetGroupId: string | null = parsed.groupId;
      let nextTab: ActiveTab = 'ledger';
      let nextExpenseId: string | null = null;
      let nextCheckpointId: string | null = null;
      let nextRecurringRuleId: string | null = null;
      let nextSpendingView: SpendingViewMode | null = null;
      let nextPeriod: SpendingPeriod | null = null;
      let nextMonth: string | null = null;
      let nextQuarter: string | null = null;
      let nextYear: string | null = null;
      let nextScope: SpendingScope | null = null;
      let nextSpendingCategory: string | null = null;
      let nextSpendingTag: string | null = null;
      let nextSpendingUntagged: boolean | null = null;
      let nextInvolvedOnly: boolean | null = null;
      let nextLedgerView: LedgerViewMode | null = null;
      let canonicalRoute: AppRoute | null = null;

      if (parsed.kind === 'group-root') {
        nextTab = 'ledger';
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
          nextSpendingView = parsed.spendingView === 'tags' ? 'tags' : 'periods';
          nextPeriod = parsed.period ?? 'month';
          nextMonth = parsed.month ?? currentYearMonth();
          nextQuarter = parsed.quarter ?? currentYearQuarter();
          nextYear = parsed.year ?? currentYear();
          nextScope = parsed.scope === 'my_share' ? 'my_share' : 'group';
          nextSpendingCategory = parsed.category ?? '';
          nextSpendingTag = parsed.tag ?? '';
          nextSpendingUntagged = !parsed.tag && Boolean(parsed.untagged);
          nextInvolvedOnly =
            nextSpendingView === 'periods' &&
            nextScope === 'group' &&
            Boolean(parsed.involvedOnly);
        } else if (parsed.tab === 'ledger') {
          nextLedgerView = parsed.ledgerView ?? 'grouped';
        }
        canonicalRoute = parsed;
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
          if (authorizedGroups.length === 0) {
            if (activeGroupIdRef.current !== null) {
              switchSeqRef.current += 1;
              resetGroupViewState();
            }
            setActiveGroupId(null);
            setTab('ledger');
            window.history.replaceState(makeHistoryState(nextDepth), '', '/');
            return;
          }
          targetGroupId = authorizedGroups[0].id;
          nextTab = 'ledger';
          nextExpenseId = null;
          nextCheckpointId = null;
          nextRecurringRuleId = null;
          nextSpendingView = null;
          nextMonth = null;
          nextSpendingCategory = null;
          nextSpendingTag = null;
          nextSpendingUntagged = null;
          nextInvolvedOnly = null;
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
      if (nextSpendingView !== null) {
        setSpendingView(nextSpendingView);
      }
      if (nextPeriod !== null) {
        setSpendingPeriod(nextPeriod);
      }
      if (nextMonth) {
        setSpendingMonth(nextMonth);
      }
      if (nextQuarter) {
        setSpendingQuarter(nextQuarter);
      }
      if (nextYear) {
        setSpendingYear(nextYear);
      }
      if (nextScope !== null) {
        setSpendingScope(nextScope);
      }
      if (nextSpendingCategory !== null) {
        setSpendingCategory(nextSpendingCategory);
      }
      if (nextSpendingTag !== null) {
        setSpendingTag(nextSpendingTag);
      }
      if (nextSpendingUntagged !== null) {
        setSpendingUntagged(nextSpendingUntagged);
      }
      if (nextInvolvedOnly !== null) {
        setSpendingInvolvedOnly(nextInvolvedOnly);
      }
      if (nextLedgerView !== null) {
        setLedgerView(nextLedgerView);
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
  }, [resetGroupViewState, bumpImportDrafts]);

  // Load groups first whenever the authenticated user changes or refreshes,
  // sequencing before groupDetail/ledger/activity fetches so switching users
  // never fires 403/404 against a group the new user does not belong to.
  useEffect(() => {
    if (!currentUserId || maintenanceBlocksCurrentUser) {
      if (!currentUserId) {
        setGroups([]);
        setGroupsError('');
        setActiveGroupId(null);
        setGroupDetail(null);
        setLedger(null);
        setImportDraftsState(null);
        setImportDraftsLoading(false);
        setImportDraftsError('');
        setGroupsReadyForUser(null);
      }
      return;
    }
    if (offlineSnapshotSavedAt) {
      return;
    }
    const controller = new AbortController();
    setGroupsError('');
    api
      .listGroups(controller.signal)
      .then((res) => {
        if (controller.signal.aborted) {
          return;
        }
        setGroupsError('');
        const sorted = [...res.groups].sort((a, b) =>
          a.created_at.localeCompare(b.created_at),
        );
        setGroups(sorted);

        const currentRoute = parseLocation(window.location);
        if (currentRoute.kind === 'invite') {
          setGroupsReadyForUser(currentUserId);
          return;
        }

        if (sorted.length === 0) {
          if (activeGroupIdRef.current !== null) {
            switchSeqRef.current += 1;
            resetGroupViewState();
          }
          setActiveGroupId(null);
          setTab('ledger');
          setSelectedExpenseId(null);
          setSelectedRefundId(null);
          if (window.location.pathname + window.location.search !== '/') {
            navigate({ kind: 'root' }, { replace: true });
          }
          setGroupsReadyForUser(currentUserId);
          return;
        }

        let targetGroupId = sorted[0].id;
        let targetTab: ActiveTab = 'ledger';
        let targetExpenseId: string | null = null;
        let targetCheckpointId: string | null = null;
        let targetRecurringRuleId: string | null = null;
        let targetSpendingView: SpendingViewMode | undefined;
        let targetPeriod: SpendingPeriod | undefined;
        let targetMonth: string | undefined;
        let targetQuarter: string | undefined;
        let targetYear: string | undefined;
        let targetScope: SpendingScope | undefined;
        let targetSpendingCategory: string | undefined;
        let targetSpendingTag: string | undefined;
        let targetSpendingUntagged: boolean | undefined;
        let targetInvolvedOnly: boolean | undefined;
        let targetLedgerView: LedgerViewMode | undefined;
        let canonicalRoute: AppRoute = {
          kind: 'tab',
          groupId: targetGroupId,
          tab: 'ledger',
        };
        let preserveTabOnSameExpense = false;

        if (currentRoute.kind === 'legacy-deep-link') {
          if (
            currentRoute.groupId &&
            sorted.some((g) => g.id === currentRoute.groupId)
          ) {
            targetGroupId = currentRoute.groupId;
            targetExpenseId = currentRoute.expenseId;
            canonicalRoute = targetExpenseId
              ? {
                  kind: 'expense',
                  groupId: targetGroupId,
                  expenseId: targetExpenseId,
                }
              : { kind: 'tab', groupId: targetGroupId, tab: 'ledger' };
          }
        } else if (
          currentRoute.kind !== 'root' &&
          sorted.some((g) => g.id === currentRoute.groupId)
        ) {
          targetGroupId = currentRoute.groupId;
          if (currentRoute.kind === 'group-root') {
            targetTab = 'ledger';
            canonicalRoute = { kind: 'tab', groupId: targetGroupId, tab: 'ledger' };
          } else if (currentRoute.kind === 'settlement') {
            targetTab = 'ledger';
            targetCheckpointId = currentRoute.checkpointId;
            canonicalRoute = currentRoute;
          } else if (currentRoute.kind === 'recurring') {
            targetTab = 'recurring';
            targetRecurringRuleId = currentRoute.ruleId;
            canonicalRoute = currentRoute;
          } else if (currentRoute.kind === 'tab') {
            targetTab = currentRoute.tab;
            targetSpendingView =
              currentRoute.tab === 'spending'
                ? (currentRoute.spendingView === 'tags' ? 'tags' : 'periods')
                : undefined;
            targetPeriod =
              currentRoute.tab === 'spending'
                ? (currentRoute.period ?? 'month')
                : undefined;
            targetMonth =
              currentRoute.tab === 'spending'
                ? (currentRoute.month ?? currentYearMonth())
                : undefined;
            targetQuarter =
              currentRoute.tab === 'spending'
                ? (currentRoute.quarter ?? currentYearQuarter())
                : undefined;
            targetYear =
              currentRoute.tab === 'spending'
                ? (currentRoute.year ?? currentYear())
                : undefined;
            targetScope =
              currentRoute.tab === 'spending'
                ? (currentRoute.scope === 'my_share' ? 'my_share' : 'group')
                : undefined;
            targetSpendingCategory =
              currentRoute.tab === 'spending'
                ? (currentRoute.category ?? '')
                : undefined;
            targetSpendingTag =
              currentRoute.tab === 'spending'
                ? (currentRoute.tag ?? '')
                : undefined;
            targetSpendingUntagged =
              currentRoute.tab === 'spending'
                ? !currentRoute.tag && Boolean(currentRoute.untagged)
                : undefined;
            targetInvolvedOnly =
              currentRoute.tab === 'spending'
                ? targetSpendingView === 'periods' &&
                  targetScope !== 'my_share' &&
                  Boolean(currentRoute.involvedOnly)
                : undefined;
            targetLedgerView =
              currentRoute.tab === 'ledger' ? currentRoute.ledgerView : undefined;
            canonicalRoute = currentRoute;
          } else if (currentRoute.kind === 'expense') {
            targetTab = 'ledger';
            targetExpenseId = currentRoute.expenseId;
            canonicalRoute = currentRoute;
            preserveTabOnSameExpense =
              activeGroupIdRef.current === targetGroupId;
          }
        }

        if (activeGroupIdRef.current !== targetGroupId) {
          switchSeqRef.current += 1;
          resetGroupViewState();
        }
        setActiveGroupId(targetGroupId);
        if (!preserveTabOnSameExpense) {
          setTab(targetTab);
        }
        setSelectedExpenseId(targetExpenseId);
        setSelectedRefundId(
          canonicalRoute?.kind === 'expense' ? (canonicalRoute.refundId ?? null) : null,
        );
        setSelectedCheckpointId(targetCheckpointId);
        setSelectedRecurringRuleId(targetRecurringRuleId);
        if (targetExpenseId) {
          setExpenseBackLabel(computeBackLabel(window.history.state));
        } else {
          setExpenseBackLabel('Back to Ledger');
        }
        if (targetCheckpointId) {
          setSettlementBackLabel(computeBackLabel(window.history.state));
        } else {
          setSettlementLabel('');
          setSettlementBackLabel('Back to Ledger');
        }
        if (targetRecurringRuleId) {
          setRecurringBackLabel(
            computeBackLabel(window.history.state, 'Back to Recurring'),
          );
        } else {
          setRecurringRuleTitle('');
          setRecurringBackLabel('Back to Recurring');
        }
        if (targetSpendingView !== undefined) {
          setSpendingView(targetSpendingView);
        }
        if (targetPeriod !== undefined) {
          setSpendingPeriod(targetPeriod);
        }
        if (targetMonth !== undefined) {
          setSpendingMonth(targetMonth);
        }
        if (targetQuarter !== undefined) {
          setSpendingQuarter(targetQuarter);
        }
        if (targetYear !== undefined) {
          setSpendingYear(targetYear);
        }
        if (targetScope !== undefined) {
          setSpendingScope(targetScope);
        }
        if (targetSpendingCategory !== undefined) {
          setSpendingCategory(targetSpendingCategory);
        }
        if (targetSpendingTag !== undefined) {
          setSpendingTag(targetSpendingTag);
        }
        if (targetSpendingUntagged !== undefined) {
          setSpendingUntagged(targetSpendingUntagged);
        }
        if (targetInvolvedOnly !== undefined) {
          setSpendingInvolvedOnly(targetInvolvedOnly);
        }
        if (targetLedgerView !== undefined) {
          setLedgerView(targetLedgerView);
        }

        const canonicalUrl = buildRoutePath(canonicalRoute);
        if (window.location.pathname + window.location.search !== canonicalUrl) {
          navigate(canonicalRoute, { replace: true });
        }
        setGroupsReadyForUser(currentUserId);
      })
      .catch((err) => {
        if (!controller.signal.aborted) {
          setGroups([]);
          setActiveGroupId(null);
          setGroupsError(
            err instanceof Error ? err.message : 'Failed to load groups.',
          );
        }
      });
    return () => controller.abort();
  }, [currentUserId, maintenanceBlocksCurrentUser, offlineSnapshotSavedAt, refreshTick, navigate, resetGroupViewState]);

  const activeGroupAuthorized =
    Boolean(currentUserId) &&
    Boolean(activeGroupId) &&
    groupsReadyForUser === currentUserId &&
    groups.some((g) => g.id === activeGroupId);

  // Track open native <dialog> elements via ModalDialog notifications.
  useEffect(() => {
    const syncDialogState = () => {
      const top = readTopOpenDialog();
      setTopOpenDialog(top);
      setHasOpenDialog(top !== null);
    };
    syncDialogState();
    window.addEventListener(DIALOG_STATE_EVENT_NAME, syncDialogState);
    return () => {
      window.removeEventListener(DIALOG_STATE_EVENT_NAME, syncDialogState);
    };
  }, [readTopOpenDialog]);

  // Auto-apply deferred live updates once all dialogs and inline editors close.
  useEffect(() => {
    if (shouldFlushPendingRefresh(pendingLiveUpdate, hasOpenDialog, inlineEditActive)) {
      applyLiveRefreshNow();
    }
  }, [pendingLiveUpdate, hasOpenDialog, inlineEditActive, applyLiveRefreshNow]);

  // Pause SSE while hidden and revalidate on visibilitychange/focus (throttled).
  useEffect(() => {
    const handleVisibilityOrFocus = () => {
      const visible = document.visibilityState !== 'hidden';
      setIsTabVisible(visible);
      if (!visible) {
        return;
      }
      if (
        authLostRef.current ||
        !activeGroupAuthorized ||
        !activeGroupId ||
        !isBrowserOnline ||
        maintenanceBlocksCurrentUser ||
        offlineSnapshotSavedAtRef.current
      ) {
        return;
      }
      if (revalidateThrottleRef.current.shouldRun(Date.now())) {
        requestLiveRefresh();
      }
    };
    document.addEventListener('visibilitychange', handleVisibilityOrFocus);
    window.addEventListener('focus', handleVisibilityOrFocus);
    return () => {
      document.removeEventListener('visibilitychange', handleVisibilityOrFocus);
      window.removeEventListener('focus', handleVisibilityOrFocus);
    };
  }, [activeGroupAuthorized, activeGroupId, isBrowserOnline, maintenanceBlocksCurrentUser, requestLiveRefresh]);

  // Listen for Service Worker push-refresh messages relayed when a Web Push arrives.
  useEffect(() => {
    if (typeof navigator === 'undefined' || !('serviceWorker' in navigator)) {
      return;
    }
    const handleSWMessage = (event: MessageEvent) => {
      const msg = parsePushRefreshMessage(event.data);
      if (!msg) {
        return;
      }
      if (
        authLostRef.current ||
        !activeGroupAuthorized ||
        !activeGroupIdRef.current ||
        maintenanceBlocksCurrentUser ||
        offlineSnapshotSavedAtRef.current
      ) {
        return;
      }
      if (msg.groupId && msg.groupId !== activeGroupIdRef.current) {
        return;
      }
      requestLiveRefresh({ fromEchoSource: true });
    };
    navigator.serviceWorker.addEventListener('message', handleSWMessage);
    return () => {
      navigator.serviceWorker.removeEventListener('message', handleSWMessage);
    };
  }, [activeGroupAuthorized, maintenanceBlocksCurrentUser, requestLiveRefresh]);

  // Reset tracked group revision when signing out or switching groups.
  useEffect(() => {
    if (!activeGroupAuthorized || !activeGroupId || authLost) {
      closeActiveEventSource();
      lastSeenGroupRevRef.current = { groupId: '', rev: null, epoch: null };
      return;
    }
    if (lastSeenGroupRevRef.current.groupId !== activeGroupId) {
      lastSeenGroupRevRef.current = { groupId: activeGroupId, rev: null, epoch: null };
      revalidateThrottleRef.current.reset();
    }
  }, [activeGroupAuthorized, activeGroupId, authLost, closeActiveEventSource]);

  // Maintain authenticated SSE stream for the active group when visible and online.
  useEffect(() => {
    const canStream = shouldMaintainEventStream({
      authenticated: auth.kind === 'signed_in',
      authLost,
      groupId: activeGroupAuthorized ? activeGroupId : null,
      online: isBrowserOnline,
      visible: isTabVisible,
      maintenanceBlocked: maintenanceBlocksCurrentUser,
      offlineSnapshotActive: Boolean(offlineSnapshotSavedAt),
    });
    if (!canStream || !activeGroupId || typeof EventSource === 'undefined') {
      closeActiveEventSource();
      return;
    }

    const groupId = activeGroupId;
    let disposed = false;
    let reconnectTimer: number | null = null;
    let probeController: AbortController | null = null;
    let attempt = 0;

    const clearReconnectTimer = () => {
      if (reconnectTimer !== null) {
        window.clearTimeout(reconnectTimer);
        reconnectTimer = null;
      }
    };

    const scheduleReconnect = () => {
      if (disposed || authLostRef.current) {
        return;
      }
      if (document.visibilityState === 'hidden' || navigator.onLine === false) {
        return;
      }
      const delayMs = computeReconnectDelayMs(attempt, undefined, undefined, Math.random);
      attempt += 1;
      clearReconnectTimer();
      reconnectTimer = window.setTimeout(connect, delayMs);
    };

    const connect = () => {
      if (disposed || authLostRef.current) {
        return;
      }
      closeActiveEventSource();
      const tracked = lastSeenGroupRevRef.current;
      const prevRev = tracked.groupId === groupId ? tracked.rev : null;
      const prevEpoch = tracked.groupId === groupId ? tracked.epoch : null;
      const es = new EventSource(buildGroupEventsURL(groupId, prevRev, prevEpoch), {
        withCredentials: true,
      });
      activeEventSourceRef.current = es;
      let established = false;

      const handleReady = (event: MessageEvent<string>) => {
        if (disposed) {
          return;
        }
        established = true;
        attempt = 0;
        const parsed = parseSSEGroupEvent(event.data);
        if (!parsed || parsed.group_id !== groupId) {
          return;
        }
        const cur = lastSeenGroupRevRef.current;
        if (didSSEStateAdvance(cur, parsed)) {
          requestLiveRefresh({ fromEchoSource: true });
        }
        lastSeenGroupRevRef.current = {
          groupId,
          rev: parsed.revision,
          epoch: parsed.epoch ?? null,
        };
      };

      const handleUpdate = (event: MessageEvent<string>) => {
        if (disposed) {
          return;
        }
        established = true;
        attempt = 0;
        const parsed = parseSSEGroupEvent(event.data);
        if (!parsed || parsed.group_id !== groupId) {
          return;
        }
        const cur = lastSeenGroupRevRef.current;
        if (
          cur.groupId === groupId &&
          cur.rev === parsed.revision &&
          (cur.epoch ?? null) === (parsed.epoch ?? null)
        ) {
          return;
        }
        lastSeenGroupRevRef.current = {
          groupId,
          rev: parsed.revision,
          epoch: parsed.epoch ?? null,
        };
        requestLiveRefresh({ fromEchoSource: true });
      };

      es.addEventListener('ready', handleReady as EventListener);
      es.addEventListener('update', handleUpdate as EventListener);
      es.onerror = () => {
        if (disposed) {
          return;
        }
        es.close();
        if (activeEventSourceRef.current === es) {
          activeEventSourceRef.current = null;
        }
        if (authLostRef.current || document.visibilityState === 'hidden' || navigator.onLine === false) {
          return;
        }
        const shouldProbe = established || attempt >= 1;
        if (!shouldProbe) {
          scheduleReconnect();
          return;
        }
        probeController?.abort();
        const pc = new AbortController();
        probeController = pc;
        api
          .getGroup(groupId, pc.signal)
          .then(() => {
            if (!disposed && !pc.signal.aborted) {
              scheduleReconnect();
            }
          })
          .catch((err) => {
            if (disposed || pc.signal.aborted) {
              return;
            }
            if (err instanceof ApiError && (err.status === 401 || err.status === 403 || err.status === 404)) {
              if (err.status === 401) {
                setAuthLost(true);
              }
              return;
            }
            scheduleReconnect();
          });
      };
    };

    connect();

    return () => {
      disposed = true;
      probeController?.abort();
      clearReconnectTimer();
      closeActiveEventSource();
    };
  }, [
    auth.kind,
    authLost,
    activeGroupAuthorized,
    activeGroupId,
    isBrowserOnline,
    isTabVisible,
    maintenanceBlocksCurrentUser,
    offlineSnapshotSavedAt,
    closeActiveEventSource,
    requestLiveRefresh,
  ]);

  // Load active group detail.
  useEffect(() => {
    if (!activeGroupAuthorized || !activeGroupId || offlineSnapshotSavedAt) {
      return;
    }
    const isSilentGroupRefresh = lastGroupDetailIdRef.current === activeGroupId;
    const controller = new AbortController();
    api
      .getGroup(activeGroupId, controller.signal)
      .then((detail) => {
        if (!controller.signal.aborted) {
          lastGroupDetailIdRef.current = activeGroupId;
          setGroupDetail(detail);
        }
      })
      .catch((err) => {
        if (!controller.signal.aborted && !isSilentGroupRefresh) {
          setLedgerError(
            err instanceof Error ? err.message : 'Failed to load group details.',
          );
        }
      });
    return () => controller.abort();
  }, [activeGroupAuthorized, activeGroupId, offlineSnapshotSavedAt, refreshTick]);

  // Load group tag and metadata-key autocomplete suggestions (refreshed on mutations).
  useEffect(() => {
    if (!activeGroupAuthorized || !activeGroupId || offlineSnapshotSavedAt) {
      return;
    }
    const controller = new AbortController();
    const targetGroupId = activeGroupId;
    api
      .getGroupSuggestions(targetGroupId, controller.signal)
      .then((res) => {
        if (!controller.signal.aborted && activeGroupIdRef.current === targetGroupId) {
          setGroupSuggestions({
            groupId: targetGroupId,
            tags: res.tags,
            metadataKeys: res.metadata_keys,
          });
        }
      })
      .catch(() => {
        // Non-critical autocomplete hint
      });
    return () => controller.abort();
  }, [activeGroupAuthorized, activeGroupId, offlineSnapshotSavedAt, refreshTick]);

  // Load ledger feed (with optional search/category/tag/view/include_settled).
  useEffect(() => {
    if (!activeGroupAuthorized || !activeGroupId || offlineSnapshotSavedAt) {
      return;
    }
    settledLoadMoreAbortRef.current?.abort();
    settledLoadMoreAbortRef.current = null;
    setSettledLoadingMore(false);
    setSettledLoadMoreError('');
    setChronologicalLoadingMore(false);
    setChronologicalLoadMoreError('');
    const ledgerQueryKey = JSON.stringify([
      activeGroupId,
      searchQuery,
      activeCategory,
      activeTag,
      ledgerView,
      showSettled,
    ]);
    const isSilentRefresh = lastLedgerQueryKeyRef.current === ledgerQueryKey;
    lastLedgerQueryKeyRef.current = ledgerQueryKey;
    const controller = new AbortController();
    const isChrono = ledgerView === 'chronological';
    if (!isSilentRefresh) {
      if (isChrono) {
        setChronologicalLoading(true);
      } else if (showSettled) {
        setSettledLoading(true);
      }
    }
    const timer = window.setTimeout(() => {
      settledLoadMoreAbortRef.current?.abort();
      settledLoadMoreAbortRef.current = null;
      api
        .getLedger(
          activeGroupId,
          {
            q: searchQuery,
            category: activeCategory,
            tag: activeTag,
            view: isChrono ? 'chronological' : undefined,
            includeSettled: isChrono ? true : showSettled,
          },
          controller.signal,
        )
        .then((res) => {
          if (controller.signal.aborted) {
            return;
          }
          setLedger(res);
          if (preserveLedgerErrorRef.current) {
            preserveLedgerErrorRef.current = false;
          } else {
            setLedgerError('');
          }
          setSettledLoading(false);
          setChronologicalLoading(false);
          setKnownTags((prev) => {
            const set = new Set(prev);
            for (const r of res.due_recurring) {
              for (const t of r.tags) set.add(t);
            }
            for (const e of res.open_expenses) {
              for (const t of e.tags) set.add(t);
            }
            for (const s of res.settled_items) {
              for (const t of s.tags) set.add(t);
            }
            return Array.from(set).sort();
          });
          setKnownCategories((prev) => {
            const map = new Map<string, string>();
            for (const c of prev) {
              map.set(c.toLowerCase(), c);
            }
            for (const r of res.due_recurring) {
              if (r.category) map.set(r.category.toLowerCase(), r.category);
            }
            for (const e of res.open_expenses) {
              if (e.category) map.set(e.category.toLowerCase(), e.category);
            }
            for (const s of res.settled_items) {
              if (s.category) map.set(s.category.toLowerCase(), s.category);
            }
            return Array.from(map.values());
          });
        })
        .catch((err) => {
          if (controller.signal.aborted) {
            return;
          }
          if (isNetworkError(err)) {
            const snapshot = loadOfflineSnapshot(currentUserId);
            if (snapshot && snapshot.group.id === activeGroupId) {
              setOfflineSnapshotSavedAt(snapshot.savedAt);
              setGroupDetail(snapshot.group);
              setLedger(snapshot.ledger);
              setSearchQuery('');
              setActiveCategory('all');
              setActiveTag('all');
              setLedgerView('grouped');
              setLedgerError('');
              setSettledLoading(false);
              setChronologicalLoading(false);
              return;
            }
          }
          setLedgerError(
            err instanceof Error ? err.message : 'Failed to load ledger.',
          );
          setSettledLoading(false);
          setChronologicalLoading(false);
        });
    }, searchQuery ? 180 : 0);

    return () => {
      window.clearTimeout(timer);
      controller.abort();
    };
  }, [
    activeGroupAuthorized,
    activeGroupId,
    currentUserId,
    offlineSnapshotSavedAt,
    searchQuery,
    activeCategory,
    activeTag,
    ledgerView,
    showSettled,
    refreshTick,
  ]);

  const handleLoadMoreSettled = useCallback(() => {
    if (
      !activeGroupAuthorized ||
      !activeGroupId ||
      !showSettled ||
      settledLoading ||
      !ledger ||
      ledger.group_id !== activeGroupId ||
      !ledger.settled_has_more ||
      !ledger.settled_next_cursor ||
      settledLoadingMore
    ) {
      return;
    }
    settledLoadMoreAbortRef.current?.abort();
    const controller = new AbortController();
    settledLoadMoreAbortRef.current = controller;
    setSettledLoadingMore(true);
    setSettledLoadMoreError('');
    const cursor = ledger.settled_next_cursor;
    const targetGroupId = activeGroupId;
    api
      .getLedger(
        targetGroupId,
        {
          q: searchQuery,
          category: activeCategory,
          tag: activeTag,
          includeSettled: true,
          settledCursor: cursor,
        },
        controller.signal,
      )
      .then((res) => {
        if (controller.signal.aborted) {
          return;
        }
        setLedger((prev) => {
          if (!prev || prev.group_id !== targetGroupId) {
            return prev;
          }
          const seenItemIds = new Set(prev.settled_items.map((it) => it.snapshot_id));
          const seenRefundIds = new Set(prev.settled_refunds.map((rf) => rf.snapshot_id));
          const seenStKeys = new Set(
            prev.settled_settlements.map((st) => `${st.id}:${st.checkpoint_id || 'other'}`),
          );
          const seenAdjIds = new Set(prev.settled_adjustments.map((adj) => adj.id));

          const cycleMap = new Map(prev.settled_cycles.map((c) => [c.checkpoint_id, c]));
          for (const c of res.settled_cycles) {
            cycleMap.set(c.checkpoint_id, c);
          }

          return {
            ...prev,
            settled_has_more: res.settled_has_more,
            settled_next_cursor: res.settled_next_cursor,
            settled_cycles: Array.from(cycleMap.values()).sort(
              (a, b) => b.checkpoint_seq - a.checkpoint_seq,
            ),
            settled_items: [
              ...prev.settled_items,
              ...res.settled_items.filter((it) => !seenItemIds.has(it.snapshot_id)),
            ],
            settled_refunds: [
              ...prev.settled_refunds,
              ...res.settled_refunds.filter((rf) => !seenRefundIds.has(rf.snapshot_id)),
            ],
            settled_settlements: [
              ...prev.settled_settlements,
              ...res.settled_settlements.filter(
                (st) => !seenStKeys.has(`${st.id}:${st.checkpoint_id || 'other'}`),
              ),
            ],
            settled_adjustments: [
              ...prev.settled_adjustments,
              ...res.settled_adjustments.filter((adj) => !seenAdjIds.has(adj.id)),
            ],
          };
        });
        setKnownTags((prev) => {
          const set = new Set(prev);
          for (const s of res.settled_items) {
            for (const t of s.tags) set.add(t);
          }
          return Array.from(set).sort();
        });
        setKnownCategories((prev) => {
          const map = new Map<string, string>();
          for (const c of prev) {
            map.set(c.toLowerCase(), c);
          }
          for (const s of res.settled_items) {
            if (s.category) map.set(s.category.toLowerCase(), s.category);
          }
          return Array.from(map.values());
        });
        setSettledLoadingMore(false);
      })
      .catch((err) => {
        if (controller.signal.aborted) {
          return;
        }
        setSettledLoadMoreError(
          err instanceof Error ? err.message : 'Failed to load older settled items.',
        );
        setSettledLoadingMore(false);
      });
  }, [
    activeGroupAuthorized,
    activeGroupId,
    showSettled,
    settledLoading,
    ledger,
    searchQuery,
    activeCategory,
    activeTag,
    settledLoadingMore,
  ]);

  const handleLoadMoreChronological = useCallback(() => {
    if (
      !activeGroupAuthorized ||
      !activeGroupId ||
      ledgerView !== 'chronological' ||
      chronologicalLoading ||
      !ledger ||
      ledger.group_id !== activeGroupId ||
      !ledger.chronological_has_more ||
      !ledger.chronological_next_cursor ||
      chronologicalLoadingMore
    ) {
      return;
    }
    settledLoadMoreAbortRef.current?.abort();
    const controller = new AbortController();
    settledLoadMoreAbortRef.current = controller;
    setChronologicalLoadingMore(true);
    setChronologicalLoadMoreError('');
    const cursor = ledger.chronological_next_cursor;
    const targetGroupId = activeGroupId;
    api
      .getLedger(
        targetGroupId,
        {
          q: searchQuery,
          category: activeCategory,
          tag: activeTag,
          view: 'chronological',
          cursor,
        },
        controller.signal,
      )
      .then((res) => {
        if (controller.signal.aborted) {
          return;
        }
        setLedger((prev) => {
          if (!prev || prev.group_id !== targetGroupId) {
            return prev;
          }
          const seenOpenExp = new Set(prev.open_expenses.map((e) => e.id));
          const seenOpenRef = new Set(prev.open_refunds.map((r) => r.id));
          const seenOpenAdj = new Set(prev.open_adjustments.map((a) => a.id));
          const seenOpenSt = new Set(prev.open_settlements.map((s) => s.id));
          const seenItemIds = new Set(prev.settled_items.map((it) => it.snapshot_id));
          const seenRefundIds = new Set(prev.settled_refunds.map((rf) => rf.snapshot_id));
          const seenStKeys = new Set(
            prev.settled_settlements.map((st) => `${st.id}:${st.checkpoint_id || ''}`),
          );
          const seenAdjIds = new Set(prev.settled_adjustments.map((adj) => adj.id));

          return {
            ...prev,
            chronological_total_count:
              res.chronological_total_count ?? prev.chronological_total_count,
            chronological_has_more: res.chronological_has_more,
            chronological_next_cursor: res.chronological_next_cursor,
            open_expenses: [
              ...prev.open_expenses,
              ...res.open_expenses.filter((e) => !seenOpenExp.has(e.id)),
            ],
            open_refunds: [
              ...prev.open_refunds,
              ...res.open_refunds.filter((r) => !seenOpenRef.has(r.id)),
            ],
            open_adjustments: [
              ...prev.open_adjustments,
              ...res.open_adjustments.filter((a) => !seenOpenAdj.has(a.id)),
            ],
            open_settlements: [
              ...prev.open_settlements,
              ...res.open_settlements.filter((s) => !seenOpenSt.has(s.id)),
            ],
            settled_items: [
              ...prev.settled_items,
              ...res.settled_items.filter((it) => !seenItemIds.has(it.snapshot_id)),
            ],
            settled_refunds: [
              ...prev.settled_refunds,
              ...res.settled_refunds.filter((rf) => !seenRefundIds.has(rf.snapshot_id)),
            ],
            settled_settlements: [
              ...prev.settled_settlements,
              ...res.settled_settlements.filter(
                (st) => !seenStKeys.has(`${st.id}:${st.checkpoint_id || ''}`),
              ),
            ],
            settled_adjustments: [
              ...prev.settled_adjustments,
              ...res.settled_adjustments.filter((adj) => !seenAdjIds.has(adj.id)),
            ],
          };
        });
        setKnownTags((prev) => {
          const set = new Set(prev);
          for (const e of res.open_expenses) {
            for (const t of e.tags) set.add(t);
          }
          for (const s of res.settled_items) {
            for (const t of s.tags) set.add(t);
          }
          return Array.from(set).sort();
        });
        setKnownCategories((prev) => {
          const map = new Map<string, string>();
          for (const c of prev) {
            map.set(c.toLowerCase(), c);
          }
          for (const e of res.open_expenses) {
            if (e.category) map.set(e.category.toLowerCase(), e.category);
          }
          for (const s of res.settled_items) {
            if (s.category) map.set(s.category.toLowerCase(), s.category);
          }
          return Array.from(map.values());
        });
        setChronologicalLoadingMore(false);
      })
      .catch((err) => {
        if (controller.signal.aborted) {
          return;
        }
        setChronologicalLoadMoreError(
          err instanceof Error ? err.message : 'Failed to load older items.',
        );
        setChronologicalLoadingMore(false);
      });
  }, [
    activeGroupAuthorized,
    activeGroupId,
    ledgerView,
    chronologicalLoading,
    ledger,
    searchQuery,
    activeCategory,
    activeTag,
    chronologicalLoadingMore,
  ]);

  // Load spending summary and adaptive trend buckets when Spending Periods mode is active.
  useEffect(() => {
    if (!activeGroupAuthorized || !activeGroupId || tab !== 'spending' || spendingView !== 'periods') {
      return;
    }
    const spendingQueryKey = JSON.stringify([
      activeGroupId,
      spendingPeriod,
      spendingMonth,
      spendingQuarter,
      spendingYear,
      spendingScope,
      spendingTrendMonths,
      spendingInvolvedOnly,
      spendingCategory,
      spendingTag,
      spendingUntagged,
    ]);
    const isSilentSpendingRefresh = lastSpendingQueryKeyRef.current === spendingQueryKey;
    lastSpendingQueryKeyRef.current = spendingQueryKey;
    const controller = new AbortController();
    if (!isSilentSpendingRefresh) {
      setSpendingLoading(true);
      setSpendingError('');
    }
    api
      .getSpending(
        activeGroupId,
        spendingMonth,
        {
          period: spendingPeriod,
          quarter: spendingQuarter,
          year: spendingYear,
          scope: spendingScope,
          trendMonths: spendingTrendMonths,
          category: spendingCategory,
          tag: spendingTag,
          untagged: spendingUntagged,
          involvedOnly: spendingScope === 'group' ? spendingInvolvedOnly : false,
          includeItems: Boolean(
            spendingCategory || spendingTag || spendingUntagged,
          ),
        },
        controller.signal,
      )
      .then((res) => {
        if (!controller.signal.aborted) {
          setSpending(res);
          setSpendingLoading(false);
        }
      })
      .catch((err) => {
        if (!controller.signal.aborted && !isSilentSpendingRefresh) {
          setSpendingError(
            err instanceof Error ? err.message : 'Failed to load spending summary.',
          );
          setSpendingLoading(false);
        }
      });
    return () => controller.abort();
  }, [
    activeGroupAuthorized,
    activeGroupId,
    tab,
    spendingView,
    spendingPeriod,
    spendingMonth,
    spendingQuarter,
    spendingYear,
    spendingScope,
    spendingTrendMonths,
    spendingInvolvedOnly,
    spendingCategory,
    spendingTag,
    spendingUntagged,
    refreshTick,
  ]);

  // Load recurring bills when Recurring tab, Settings tab (for currency lock), expense detail, or recurring detail is active.
  useEffect(() => {
    const needsRecurring =
      tab === 'recurring' ||
      tab === 'settings' ||
      selectedExpenseId !== null ||
      selectedRecurringRuleId !== null;
    if (!activeGroupAuthorized || !activeGroupId || !needsRecurring) {
      return;
    }
    const targetGroupId = activeGroupId;
    const isSilentRecurringRefresh = lastRecurringGroupIdRef.current === targetGroupId;
    lastRecurringGroupIdRef.current = targetGroupId;
    const controller = new AbortController();
    if (!isSilentRecurringRefresh) {
      setRecurringLoading(true);
      if (!preserveRecurringErrorRef.current) {
        setRecurringError('');
      }
    }
    api
      .listRecurring(targetGroupId, controller.signal)
      .then((res) => {
        if (!controller.signal.aborted) {
          setRecurringRulesState({ groupId: targetGroupId, rules: res.rules });
          if (preserveRecurringErrorRef.current) {
            preserveRecurringErrorRef.current = false;
          } else {
            setRecurringError('');
          }
          setRecurringLoading(false);
        }
      })
      .catch((err) => {
        if (!controller.signal.aborted && !isSilentRecurringRefresh) {
          setRecurringError(
            err instanceof Error ? err.message : 'Failed to load recurring bills.',
          );
          setRecurringLoading(false);
        }
      });
    return () => controller.abort();
  }, [
    activeGroupAuthorized,
    activeGroupId,
    tab,
    selectedExpenseId,
    selectedRecurringRuleId,
    refreshTick,
  ]);

  // Load caller's private active import drafts for the active group (powers tab count badge + ImportView).
  useEffect(() => {
    if (!activeGroupAuthorized || !activeGroupId || !currentUserId) {
      return;
    }
    const targetGroupId = activeGroupId;
    const targetUserId = currentUserId;
    const startSeq = switchSeqRef.current;
    const isSilentImportRefresh = lastImportDraftsGroupIdRef.current === targetGroupId;
    lastImportDraftsGroupIdRef.current = targetGroupId;
    const controller = new AbortController();
    if (!isSilentImportRefresh) {
      setImportDraftsLoading(true);
      setImportDraftsError('');
    }
    api
      .listImportDrafts(targetGroupId, false, controller.signal)
      .then((res) => {
        if (
          controller.signal.aborted ||
          activeGroupIdRef.current !== targetGroupId ||
          switchSeqRef.current !== startSeq
        ) {
          return;
        }
        setImportDraftsState({
          groupId: targetGroupId,
          userId: targetUserId,
          drafts: res.drafts,
        });
        setImportDraftsLoading(false);
      })
      .catch((err) => {
        if (
          controller.signal.aborted ||
          activeGroupIdRef.current !== targetGroupId ||
          switchSeqRef.current !== startSeq
        ) {
          return;
        }
        if (!isSilentImportRefresh) {
          setImportDraftsError(
            err instanceof Error ? err.message : 'Failed to load import drafts.',
          );
          setImportDraftsLoading(false);
        }
      });
    return () => controller.abort();
  }, [activeGroupAuthorized, activeGroupId, currentUserId, refreshTick, importRefreshTick]);

  const handleSelectGroup = (groupId: string) => {
    if (groupId === activeGroupId) {
      if (selectedExpenseId) {
        setSelectedExpenseId(null);
        setSelectedRefundId(null);
        switchTab('ledger', { groupId });
      }
      return;
    }
    switchSeqRef.current += 1;
    resetGroupViewState();
    setActiveGroupId(groupId);
    applyTabState('ledger');
    navigate({ kind: 'tab', groupId, tab: 'ledger' });
  };

  const handleSelectGroupInScanDialog = (groupId: string) => {
    if (groupId === activeGroupId) {
      return;
    }
    switchSeqRef.current += 1;
    resetGroupViewState({ preserveScanReceipt: true });
    setActiveGroupId(groupId);
    applyTabState('ledger');
    navigate({ kind: 'tab', groupId, tab: 'ledger' });
  };

  const handleDevSwitch = async (userId: string) => {
    const seq = ++switchSeqRef.current;
    const isSwitchingUser = auth.kind === 'signed_in';
    setAuthError('');
    try {
      const switched = await api.devSwitch(userId);
      if (seq !== switchSeqRef.current) {
        return;
      }
      resetGroupViewState();
      setConnectedAppsOpen(false);
      setSharedReceiptFiles(undefined);
      clearOfflineSnapshot();
      clearAllExpenseDrafts();
      setOfflineSnapshotSavedAt(null);
      if (isSwitchingUser) {
        consumingShareIdRef.current = null;
        setShareIntakeBanner('');
        clearPendingShareId();
        void clearAllSharedFiles();
      }
      setAuthLost(false);
      setGroups([]);
      setActiveGroupId(null);
      setGroupsError('');
      setGroupsReadyForUser(null);
      setAuth((prev) =>
        prev.kind === 'loading'
          ? prev
          : {
              kind: 'signed_in',
              user: switched,
              devUsers: prev.devUsers,
              devAuthEnabled: prev.devAuthEnabled,
            },
      );
      bumpRefresh();
    } catch (err) {
      if (seq === switchSeqRef.current) {
        setAuthError(err instanceof Error ? err.message : 'Switch user failed.');
      }
    }
  };

  const handleCheckMaintenance = async () => {
    if (maintenanceChecking) {
      return;
    }
    setMaintenanceChecking(true);
    setMaintenanceFeedback('');
    try {
      const next = await api.getMaintenanceStatus();
      setMaintenance(next);
      if (next.enabled) {
        setMaintenanceFeedback('Still in maintenance mode. Please check again shortly.');
      } else {
        setMaintenanceFeedback('');
        bumpRefresh();
      }
    } catch (err) {
      setMaintenanceFeedback(
        err instanceof Error ? err.message : 'Unable to check status right now.',
      );
    } finally {
      setMaintenanceChecking(false);
    }
  };

  const handleTurnOffMaintenance = async () => {
    if (maintenanceActionBusy) {
      return;
    }
    setMaintenanceActionBusy(true);
    setMaintenanceActionError('');
    try {
      const next = await api.updateMaintenanceStatus({ enabled: false });
      setMaintenance(next);
      bumpRefresh();
    } catch (err) {
      setMaintenanceActionError(
        err instanceof Error ? err.message : 'Failed to turn off maintenance mode.',
      );
    } finally {
      setMaintenanceActionBusy(false);
    }
  };

  const performLogout = async (options?: { discardQueue?: boolean }) => {
    const uid = currentUserIdRef.current;
    setAuthError('');
    setSignOutBusy(true);
    try {
      await api.logout();
    } catch (err) {
      setSignOutBusy(false);
      setAuthError(err instanceof Error ? err.message : 'Failed to sign out.');
      return;
    }
    setAuthLost(false);
    closeActiveEventSource();
    lastSeenGroupRevRef.current = { groupId: '', rev: null, epoch: null };
    setPendingLiveUpdate(false);
    setInlineEditActive(false);
    setSignOutBusy(false);
    setSignOutConfirmOpen(false);
    if (options?.discardQueue && uid) {
      clearUserOfflineQueue(uid);
    }
    offlineAuthPausedRef.current = false;
    setOfflineQueue([]);
    setEditingQueuedItem(null);
    switchSeqRef.current += 1;
    setMenuOpen(false);
    setProfileOpen(false);
    setConnectedAppsOpen(false);
    setSharedReceiptFiles(undefined);
    consumingShareIdRef.current = null;
    setShareIntakeBanner('');
    clearPendingShareId();
    void clearAllSharedFiles();
    clearOfflineSnapshot();
    clearAllExpenseDrafts();
    setOfflineSnapshotSavedAt(null);
    setMaintenanceDialogOpen(false);
    setAddExpenseOpen(false);
    setDuplicateExpense(null);
    setScanReceiptOpen(false);
    setSettleUpOpen(false);
    setNewGroupOpen(false);
    setInvitePartnerOpen(false);
    setAddMemberOpen(false);
    setInviteToken(null);
    clearPendingRoute();
    navDepthRef.current = 0;
    window.history.replaceState(makeHistoryState(0), '', '/');
    resetGroupViewState();
    setGroupsError('');
    setGroupsReadyForUser(null);
    setGroups([]);
    setActiveGroupId(null);
    applyTabState('ledger');
    setAuth((prev) =>
      prev.kind === 'loading'
        ? prev
        : {
            kind: 'signed_out',
            devUsers: prev.devUsers,
            devAuthEnabled: prev.devAuthEnabled,
          },
    );
  };

  const handleLogout = async () => {
    const uid = currentUserIdRef.current;
    if (uid) {
      const freshCount = countOfflineQueue(uid);
      if (freshCount > 0) {
        setAuthError('');
        setSignOutUnsyncedCount(freshCount);
        setSignOutConfirmOpen(true);
        return;
      }
    }
    await performLogout();
  };

  const handleEditQueuedItem = (item: QueuedExpenseItem) => {
    setDuplicateExpense(null);
    setEditingQueuedItem(item);
    setAddExpenseSession((s) => s + 1);
    setAddExpenseOpen(true);
  };

  const handleRetryQueuedItem = (item: QueuedExpenseItem) => {
    void runOfflineQueueFlush({ onlyIds: [item.id], retryFailed: true });
  };

  const handleRetryAllQueued = (groupId: string) => {
    void runOfflineQueueFlush({ groupId, retryFailed: true });
  };

  const handleDiscardQueuedItem = (item: QueuedExpenseItem) => {
    const uid = currentUserIdRef.current;
    if (!uid) {
      return;
    }
    setOfflineQueue(removeQueuedExpense(uid, item.id));
    if (editingQueuedItem?.id === item.id) {
      setEditingQueuedItem(null);
      setAddExpenseOpen(false);
    }
  };

  const handleToggleFeedReaction = async (
    expenseId: string,
    emoji: string,
    currentlyReacted: boolean,
  ) => {
    if (!activeGroupId) {
      return;
    }
    const targetGroupId = activeGroupId;
    try {
      const res = currentlyReacted
        ? await api.removeReaction(targetGroupId, 'expense', expenseId, emoji)
        : await api.addReaction(targetGroupId, 'expense', expenseId, emoji);
      setLedger((prev) =>
        prev && prev.group_id === targetGroupId
          ? {
              ...prev,
              open_expenses: prev.open_expenses.map((e) =>
                e.id === expenseId ? { ...e, reactions: res.reactions } : e,
              ),
            }
          : prev,
      );
    } catch (err) {
      setLedgerError(
        err instanceof Error ? err.message : 'Failed to update reaction.',
      );
    }
  };

  const handleConfirmFeedRefund = async (refundId: string) => {
    if (!activeGroupId || confirmingRefundIdsRef.current.has(refundId)) {
      return;
    }
    const targetGroupId = activeGroupId;
    const startSeq = switchSeqRef.current;
    confirmingRefundIdsRef.current.add(refundId);
    setConfirmingRefundIds(new Set(confirmingRefundIdsRef.current));
    setLedgerError('');
    try {
      await api.updateRefund(targetGroupId, refundId, { status: 'confirmed' });
      if (
        activeGroupIdRef.current !== targetGroupId ||
        switchSeqRef.current !== startSeq
      ) {
        return;
      }
      bumpMutationRefresh();
    } catch (err) {
      if (
        activeGroupIdRef.current === targetGroupId &&
        switchSeqRef.current === startSeq
      ) {
        setLedgerError(
          err instanceof Error ? err.message : 'Failed to confirm refund credit.',
        );
      }
    } finally {
      confirmingRefundIdsRef.current.delete(refundId);
      if (
        activeGroupIdRef.current === targetGroupId &&
        switchSeqRef.current === startSeq
      ) {
        setConfirmingRefundIds(new Set(confirmingRefundIdsRef.current));
      }
    }
  };

  const runRecurringAction = async (
    ruleId: string,
    source: 'ledger' | 'recurring',
    action: (groupId: string) => Promise<void>,
    fallbackMsg: string,
    options?: { onError?: (msg: string) => void },
  ): Promise<boolean> => {
    if (!activeGroupId || busyRecurringIdsRef.current.has(ruleId)) {
      return false;
    }
    const targetGroupId = activeGroupId;
    const startSeq = switchSeqRef.current;
    busyRecurringIdsRef.current.add(ruleId);
    setBusyRecurringIds(new Set(busyRecurringIdsRef.current));
    if (source === 'ledger') {
      preserveLedgerErrorRef.current = false;
      setLedgerError('');
    } else {
      preserveRecurringErrorRef.current = false;
      setRecurringError('');
      setRecurringStatus('');
    }
    try {
      await action(targetGroupId);
      if (
        activeGroupIdRef.current !== targetGroupId ||
        switchSeqRef.current !== startSeq
      ) {
        return false;
      }
      bumpMutationRefresh();
      return true;
    } catch (err) {
      if (
        activeGroupIdRef.current === targetGroupId &&
        switchSeqRef.current === startSeq
      ) {
        const msg = err instanceof Error ? err.message : fallbackMsg;
        if (options?.onError) {
          options.onError(msg);
          if (err instanceof ApiError && err.status === 409) {
            const routeToRecurring =
              source === 'recurring' || tabRef.current === 'recurring';
            if (routeToRecurring) {
              preserveRecurringErrorRef.current = true;
            } else {
              preserveLedgerErrorRef.current = true;
            }
            bumpMutationRefresh();
          }
        } else {
          const routeToRecurring =
            source === 'recurring' || tabRef.current === 'recurring';
          if (routeToRecurring) {
            setRecurringError(msg);
            if (err instanceof ApiError && err.status === 409) {
              preserveRecurringErrorRef.current = true;
              bumpMutationRefresh();
            }
          } else {
            setLedgerError(msg);
            if (err instanceof ApiError && err.status === 409) {
              preserveLedgerErrorRef.current = true;
              bumpMutationRefresh();
            }
          }
        }
      }
      return false;
    } finally {
      busyRecurringIdsRef.current.delete(ruleId);
      if (
        activeGroupIdRef.current === targetGroupId &&
        switchSeqRef.current === startSeq
      ) {
        setBusyRecurringIds(new Set(busyRecurringIdsRef.current));
      }
    }
  };

  const handleConfirmRecurring = (
    rule: RecurringRuleDTO,
    amountMinor: number,
  ): Promise<boolean> =>
    runRecurringAction(
      rule.id,
      'recurring',
      async (gid) => {
        await api.confirmRecurring(gid, rule.id, {
          expected_run_date: rule.next_run_date,
          amount_minor: amountMinor,
        });
      },
      'Failed to confirm recurring bill.',
    );

  const handleSkipRecurring = (rule: RecurringRuleDTO) => {
    setSkipConfirmError('');
    setSkipConfirmTarget(rule);
  };

  const handleConfirmSkipRecurring = async () => {
    if (!skipConfirmTarget || busyRecurringIdsRef.current.has(skipConfirmTarget.id)) {
      return;
    }
    const rule = skipConfirmTarget;
    setSkipConfirmError('');
    const ok = await runRecurringAction(
      rule.id,
      'recurring',
      async (gid) => {
        await api.skipRecurring(gid, rule.id, rule.next_run_date);
      },
      'Failed to skip recurring bill.',
      { onError: setSkipConfirmError },
    );
    if (ok) {
      setSkipConfirmTarget(null);
      setSkipConfirmError('');
      setRecurringStatus(`Skipped occurrence due ${formatDateWithYear(rule.next_run_date)}.`);
    }
  };

  const handleConfirmStopRecurring = () => {
    if (!stopConfirmTarget) {
      return;
    }
    const { rule, source } = stopConfirmTarget;
    setStopConfirmTarget(null);
    void runRecurringAction(
      rule.id,
      source,
      async (gid) => {
        await api.stopRecurring(gid, rule.id);
      },
      'Failed to stop recurring bill.',
    );
  };

  const handleRestoreActivity = async (activity: ActivityLogDTO) => {
    if (!activeGroupId) {
      return;
    }
    const targetGroupId = activeGroupId;
    const startSeq = switchSeqRef.current;
    if (activity.action === 'refund_deleted') {
      const refundId = extractRefundIdFromAudit(activity);
      if (!refundId) {
        throw new Error('Unable to identify refund to restore.');
      }
      await api.restoreRefund(targetGroupId, refundId);
    } else {
      await api.restoreExpense(targetGroupId, activity.entity_id);
    }
    if (
      activeGroupIdRef.current !== targetGroupId ||
      switchSeqRef.current !== startSeq
    ) {
      return;
    }
    bumpMutationRefresh();
  };

  const handleTabKeyDown = (e: KeyboardEvent<HTMLDivElement>) => {
    const order: ActiveTab[] = offlineSnapshotSavedAt
      ? ['ledger']
      : ['ledger', 'spending', 'activity', 'import', 'recurring', 'settings'];
    const refs: Record<ActiveTab, RefObject<HTMLButtonElement | null>> = {
      ledger: ledgerTabRef,
      spending: spendingTabRef,
      activity: activityTabRef,
      import: importTabRef,
      recurring: recurringTabRef,
      settings: settingsTabRef,
    };
    const idx = order.indexOf(tab);
    let nextIdx = -1;
    if (e.key === 'ArrowRight') {
      nextIdx = (idx + 1) % order.length;
    } else if (e.key === 'ArrowLeft') {
      nextIdx = (idx - 1 + order.length) % order.length;
    } else if (e.key === 'Home') {
      nextIdx = 0;
    } else if (e.key === 'End') {
      nextIdx = order.length - 1;
    }
    if (nextIdx >= 0) {
      e.preventDefault();
      const next = order[nextIdx];
      switchTab(next);
      refs[next].current?.focus();
    }
  };

  const visibleDevUsers = useMemo(() => {
    if (auth.kind !== 'signed_in' || !auth.devAuthEnabled) {
      return [];
    }
    if (groupDetail && groupDetail.id === activeGroupId) {
      const ids = new Set(groupDetail.members.map((m) => m.id));
      const inGroup = auth.devUsers.filter((u) => ids.has(u.id));
      if (inGroup.length > 0) {
        return inGroup;
      }
    }
    return auth.devUsers;
  }, [auth, groupDetail, activeGroupId]);

  const syncedGroup =
    groupDetail && groupDetail.id === activeGroupId ? groupDetail : null;
  const syncedLedger =
    ledger && ledger.group_id === activeGroupId ? ledger : null;
  const syncedRecurringRules =
    recurringRulesState && recurringRulesState.groupId === activeGroupId
      ? recurringRulesState.rules
      : [];
  const syncedImportDrafts =
    importDraftsState &&
    importDraftsState.groupId === activeGroupId &&
    importDraftsState.userId === currentUserId
      ? importDraftsState.drafts
      : [];
  const activeGroupCurrency = normalizeCurrency(
    syncedLedger?.currency ?? syncedGroup?.currency,
  );
  const hasFinancialHistory = Boolean(
    syncedLedger &&
      (syncedLedger.open_expenses.length > 0 ||
        syncedLedger.open_settlements.length > 0 ||
        syncedLedger.checkpoints.length > 0 ||
        syncedLedger.settled_count > 0 ||
        syncedRecurringRules.length > 0 ||
        syncedImportDrafts.length > 0),
  );

  const hasSyncedGroup = Boolean(syncedGroup);

  // Cache the last viewed group's unfiltered ledger read-only for offline viewing.
  useEffect(() => {
    if (
      auth.kind !== 'signed_in' ||
      offlineSnapshotSavedAt ||
      !syncedGroup ||
      !syncedLedger ||
      ledgerView !== 'grouped' ||
      searchQuery.trim() !== '' ||
      activeCategory !== 'all' ||
      activeTag !== 'all'
    ) {
      return;
    }
    saveOfflineSnapshot(auth.user, syncedGroup, syncedLedger);
  }, [
    auth,
    offlineSnapshotSavedAt,
    syncedGroup,
    syncedLedger,
    ledgerView,
    searchQuery,
    activeCategory,
    activeTag,
  ]);

  // Capture Android PWA share_id or share_error from URL immediately,
  // stripping query params so reloads never re-trigger or leak identifiers.
  useEffect(() => {
    const params = new URLSearchParams(window.location.search);
    const shareError = params.get('share_error');
    const shareId = params.get('share_id');
    let changed = false;
    if (shareError) {
      params.delete('share_error');
      changed = true;
      const msg =
        shareError === 'too_large'
          ? 'Shared files exceeded the 14 MiB total upload limit.'
          : shareError === 'too_many'
            ? 'You can share at most 10 receipt files at once.'
            : shareError === 'unsupported'
              ? 'Only JPEG, PNG, WebP, and PDF receipt files are supported.'
              : shareError === 'empty'
                ? 'No supported receipt photo or PDF was found in the share.'
                : 'Could not read the shared receipt. Please try sharing again.';
      setShareIntakeBanner(msg);
    }
    if (shareId) {
      setPendingShareId(shareId);
      params.delete('share_id');
      changed = true;
    }
    if (changed) {
      const qs = params.toString();
      const nextUrl = `${window.location.pathname}${qs ? `?${qs}` : ''}${window.location.hash}`;
      window.history.replaceState(window.history.state, '', nextUrl);
      setShareIntakeTick((t) => t + 1);
    }
  }, []);

  // Consume any pending share_id once the user is signed in and a group is loaded.
  // Avoid clearing sessionStorage or deleting IndexedDB before the async read settles so
  // React StrictMode double-mounts or unrelated re-renders never drop the shared receipt.
  useEffect(() => {
    if (auth.kind !== 'signed_in') {
      return;
    }
    const pendingShare = getPendingShareId();
    if (!hasSyncedGroup) {
      if (groupsReadyForUser === currentUserId && groups.length === 0 && pendingShare) {
        setShareIntakeBanner('Create or join a group first to scan your shared receipt.');
      }
      return;
    }
    if (pendingShare) {
      if (consumingShareIdRef.current === pendingShare) {
        return;
      }
      consumingShareIdRef.current = pendingShare;
      const startSeq = switchSeqRef.current;
      void readSharedFiles(pendingShare)
        .then((files) => {
          if (consumingShareIdRef.current === pendingShare) {
            consumingShareIdRef.current = null;
          }
          if (switchSeqRef.current !== startSeq) {
            return;
          }
          clearPendingShareId();
          void deleteSharedFiles(pendingShare);
          if (files.length === 0) {
            setShareIntakeBanner('Shared receipt expired or was empty. Please share it again.');
            return;
          }
          setShareIntakeBanner('');
          setSharedReceiptFiles(files);
          setScanReceiptOpen(true);
        })
        .catch(() => {
          if (consumingShareIdRef.current === pendingShare) {
            consumingShareIdRef.current = null;
          }
          if (switchSeqRef.current !== startSeq) {
            return;
          }
          clearPendingShareId();
          void deleteSharedFiles(pendingShare);
          setShareIntakeBanner('Could not open the shared receipt. Please share it again.');
        });
    }
  }, [auth.kind, hasSyncedGroup, groupsReadyForUser, currentUserId, groups.length, shareIntakeTick]);

  useEffect(() => {
    if (auth.kind !== 'signed_in') {
      document.title = inviteToken ? 'Group Invite · SplitLedger' : 'SplitLedger';
      return;
    }
    if (inviteToken) {
      document.title = 'Group Invite · SplitLedger';
      return;
    }
    if (!activeGroupId) {
      document.title = 'SplitLedger';
      return;
    }
    const groupName =
      syncedGroup?.name ?? groups.find((g) => g.id === activeGroupId)?.name ?? null;
    const viewLabel = selectedExpenseId
      ? 'Expense'
      : selectedCheckpointId
        ? settlementLabel
          ? `Settlement ${settlementLabel}`
          : 'Settlement'
        : selectedRecurringRuleId
          ? recurringRuleTitle
            ? `${recurringRuleTitle} (Recurring)`
            : 'Recurring Bill'
          : tab === 'ledger'
            ? 'Ledger'
            : tab === 'spending'
              ? 'Spending'
              : tab === 'activity'
                ? 'Activity'
                : tab === 'import'
                  ? 'Import'
                  : tab === 'recurring'
                    ? 'Recurring'
                    : 'Settings';
    document.title = groupName
      ? `${viewLabel} · ${groupName} · SplitLedger`
      : `${viewLabel} · SplitLedger`;
  }, [
    auth.kind,
    inviteToken,
    activeGroupId,
    syncedGroup?.name,
    groups,
    selectedExpenseId,
    selectedCheckpointId,
    selectedRecurringRuleId,
    recurringRuleTitle,
    settlementLabel,
    tab,
  ]);

  if (auth.kind === 'loading') {
    return (
      <main className="auth-shell">
        <div className="card auth-card">
          <div className="brand-link">
            <img className="brand-mark" src="/icon.svg" alt="" width={32} height={32} />
            <div>
              <h1 className="brand-title">SplitLedger</h1>
              <p className="brand-subtitle">Loading your ledger…</p>
            </div>
          </div>
        </div>
      </main>
    );
  }

  if (auth.kind === 'signed_out') {
    const signInControls = (
      <>
        {authError && (
          <div className="alert alert-danger" role="alert">
            {authError}
          </div>
        )}

        {auth.devAuthEnabled && auth.devUsers.length > 0 ? (
          <div className="stack-sm">
            <div className="section-label">
              <span>Local Dev Sign-In</span>
            </div>
            <div className="dev-user-list">
              {auth.devUsers.map((u) => (
                <button
                  key={u.id}
                  type="button"
                  className="btn dev-user-btn"
                  onClick={() => handleDevSwitch(u.id)}
                >
                  <span className="avatar-inline">
                    <UserAvatar user={u} size="sm" />
                    <span>
                      <strong>{u.name}</strong>{' '}
                      <span className="muted" style={{ fontWeight: 400 }}>
                        {u.email}
                      </span>
                    </span>
                  </span>
                  <span className="muted mono">
                    {u.venmo_handle ? `@${u.venmo_handle}` : 'Sign in →'}
                  </span>
                </button>
              ))}
            </div>
          </div>
        ) : (
          <a
            className="btn btn-primary"
            href="/api/auth/google/login"
            onClick={() => {
              const candidate = inviteToken
                ? buildRoutePath({ kind: 'invite', token: inviteToken })
                : window.location.pathname + window.location.search;
              savePendingRoute(candidate);
            }}
          >
            Sign in with Google
          </a>
        )}
      </>
    );

    if (maintenance?.enabled) {
      return (
        <MaintenanceSplash
          maintenance={maintenance}
          isSignedIn={false}
          checking={maintenanceChecking}
          checkFeedback={maintenanceFeedback}
          onCheckAgain={() => void handleCheckMaintenance()}
          signInControls={signInControls}
        />
      );
    }

    return (
      <main className="auth-shell">
        <article className="card auth-card">
          <div className="brand-link">
            <img className="brand-mark" src="/icon.svg" alt="" width={32} height={32} />
            <div>
              <h1 className="brand-title">SplitLedger</h1>
              <p className="brand-subtitle">
                Shared expense ledger for splitting bills and settling up.
              </p>
            </div>
          </div>
          {shareIntakeBanner && (
            <div className="alert alert-warn flex-between" role="alert">
              <span>{shareIntakeBanner}</span>
              <button
                type="button"
                className="btn btn-sm btn-ghost"
                onClick={() => setShareIntakeBanner('')}
              >
                Dismiss
              </button>
            </div>
          )}
          {signInControls}
        </article>
      </main>
    );
  }

  const user = auth.user;
  const activeGroupQueuedItems = syncedGroup
    ? offlineQueue.filter((item) => item.groupId === syncedGroup.id)
    : [];
  const signOutConfirmDialog = (
    <OfflineSignOutConfirmDialog
      open={signOutConfirmOpen}
      unsyncedCount={signOutUnsyncedCount}
      busy={signOutBusy}
      error={authError}
      onCancel={() => {
        if (!signOutBusy) {
          setSignOutConfirmOpen(false);
        }
      }}
      onKeepAndSignOut={() => void performLogout({ discardQueue: false })}
      onDiscardAndSignOut={() => void performLogout({ discardQueue: true })}
    />
  );

  if (maintenance?.enabled && !user.is_admin) {
    return (
      <>
        <MaintenanceSplash
          maintenance={maintenance}
          isSignedIn
          userName={user.name}
          checking={maintenanceChecking}
          checkFeedback={maintenanceFeedback}
          authError={authError}
          onCheckAgain={() => void handleCheckMaintenance()}
          onLogout={() => void handleLogout()}
        />
        {signOutConfirmDialog}
      </>
    );
  }

  const renderAdminMaintenanceBanner = (isStatic = false) =>
    maintenance?.enabled && user.is_admin ? (
      <MaintenanceAdminBanner
        maintenance={maintenance}
        busy={maintenanceActionBusy}
        error={maintenanceActionError}
        isStatic={isStatic}
        onEdit={() => {
          setMaintenanceActionError('');
          setMaintenanceDialogOpen(true);
        }}
        onTurnOff={() => void handleTurnOffMaintenance()}
      />
    ) : null;

  const adminMaintenanceDialog = user.is_admin ? (
    <MaintenanceControlDialog
      open={maintenanceDialogOpen}
      maintenance={maintenance}
      onClose={() => setMaintenanceDialogOpen(false)}
      onUpdated={(next) => {
        setMaintenance(next);
        setMaintenanceActionError('');
        setMaintenanceDialogOpen(false);
        if (!next.enabled) {
          bumpMutationRefresh();
        }
      }}
    />
  ) : null;

  if (inviteToken) {
    const inviteBanner = renderAdminMaintenanceBanner(true);
    return (
      <>
        {inviteBanner && (
          <div className="app-container" style={{ paddingBottom: 0 }}>
            {inviteBanner}
          </div>
        )}
        <InviteAcceptView
          token={inviteToken}
          userName={user.name}
          onJoined={(joinedGroup) => {
            clearPendingRoute();
            switchSeqRef.current += 1;
            resetGroupViewState();
            setGroupDetail(joinedGroup);
            setGroups((prev) =>
              prev.some((g) => g.id === joinedGroup.id) ? prev : [...prev, joinedGroup],
            );
            setActiveGroupId(joinedGroup.id);
            setGroupsReadyForUser(user.id);
            setInviteToken(null);
            applyTabState('ledger');
            navigate({ kind: 'tab', groupId: joinedGroup.id, tab: 'ledger' }, { replace: true });
            bumpMutationRefresh();
          }}
          onGoHome={() => {
            clearPendingRoute();
            setInviteToken(null);
            setSelectedExpenseId(null);
            setSelectedRefundId(null);
            const targetId =
              groupsReadyForUser === user.id && groups.length > 0
                ? activeGroupId && groups.some((g) => g.id === activeGroupId)
                  ? activeGroupId
                  : groups[0].id
                : null;
            if (targetId) {
              if (activeGroupId !== targetId) {
                switchSeqRef.current += 1;
                resetGroupViewState();
              }
              setActiveGroupId(targetId);
              applyTabState('ledger');
              navigate({ kind: 'tab', groupId: targetId, tab: 'ledger' }, { replace: true });
            } else {
              applyTabState('ledger');
              navigate({ kind: 'root' }, { replace: true });
            }
          }}
          onLogout={() => {
            void handleLogout();
          }}
        />
        {adminMaintenanceDialog}
        {signOutConfirmDialog}
      </>
    );
  }

  const isOffline = Boolean(offlineSnapshotSavedAt) || !isBrowserOnline;
  const uncachedTabsDisabled = Boolean(offlineSnapshotSavedAt);

  return (
    <div className="app-container">
      {renderAdminMaintenanceBanner(false)}
      <header className="top-header">
        <div className="brand-link">
          <img className="brand-mark" src="/icon.svg" alt="" width={32} height={32} />
          <h1 className="brand-title">SplitLedger</h1>
        </div>
        <AppMenu
          open={menuOpen}
          onToggle={() => setMenuOpen((prev) => !prev)}
          onClose={closeMenu}
          groups={groups}
          activeGroupId={activeGroupId}
          onSelectGroup={handleSelectGroup}
          onNewGroup={() => setNewGroupOpen(true)}
          devUsers={visibleDevUsers}
          user={user}
          onDevSwitch={handleDevSwitch}
          onOpenProfile={() => setProfileOpen(true)}
          mcpEnabled={mcpConfig.enabled}
          onOpenConnectedApps={() => setConnectedAppsOpen(true)}
          onLogout={() => void handleLogout()}
          offline={isOffline}
        />
      </header>

      {(offlineSnapshotSavedAt || !isBrowserOnline) && (
        <div className="alert alert-warn flex-between" role="status" aria-live="polite">
          <span>
            {offlineSnapshotSavedAt ? (
              <>
                <strong>Offline mode.</strong> Showing cached snapshot from{' '}
                {new Date(offlineSnapshotSavedAt).toLocaleString(undefined, {
                  month: 'short',
                  day: 'numeric',
                  hour: 'numeric',
                  minute: '2-digit',
                })}{' '}
                — new expenses will queue on this device and sync automatically when you reconnect.
              </>
            ) : (
              <>
                <strong>You appear to be offline.</strong> New expenses will be queued on this
                device and synced automatically when you reconnect.
              </>
            )}
          </span>
          <button
            type="button"
            className="btn btn-sm"
            disabled={offlineRetrying}
            onClick={() => {
              setOfflineRetrying(true);
              setBootstrapTick((t) => t + 1);
            }}
          >
            {offlineRetrying ? 'Retrying…' : 'Retry'}
          </button>
        </div>
      )}
      {shareIntakeBanner && (
        <div className="alert alert-warn flex-between" role="alert">
          <span>{shareIntakeBanner}</span>
          <button
            type="button"
            className="btn btn-sm btn-ghost"
            onClick={() => setShareIntakeBanner('')}
          >
            Dismiss
          </button>
        </div>
      )}
      {authError && (
        <div className="alert alert-danger" role="alert">
          {authError}
        </div>
      )}
      {groupsError && (
        <div className="alert alert-danger" role="alert">
          {groupsError}
        </div>
      )}
      {ledgerError && tab === 'ledger' && !selectedExpenseId && (
        <div className="alert alert-danger" role="alert">
          {ledgerError}
        </div>
      )}

      <main className="stack-md">
        {!activeGroupId ? (
          groupsError ? null : groupsReadyForUser !== currentUserId ? (
            <div className="card">
              <p className="muted" style={{ margin: 0 }}>
                Loading groups…
              </p>
            </div>
          ) : (
            <section className="card stack-sm" style={{ textAlign: 'center', padding: '2rem 1rem' }}>
              <p className="muted" style={{ margin: 0 }}>
                You aren&apos;t in any groups yet. Create your first group to start tracking shared expenses.
              </p>
              <div>
                <button
                  type="button"
                  className="btn btn-primary"
                  disabled={isOffline}
                  title={isOffline ? 'Requires an internet connection' : undefined}
                  onClick={() => setNewGroupOpen(true)}
                >
                  + Create Group
                </button>
              </div>
            </section>
          )
        ) : selectedExpenseId && syncedGroup ? (
          <ItemDetailView
            key={`${syncedGroup.id}:${expenseDetailRefreshTick}`}
            groupId={syncedGroup.id}
            expenseId={selectedExpenseId}
            focusRefundId={selectedRefundId ?? undefined}
            groupCurrency={activeGroupCurrency}
            members={syncedGroup.members}
            groupCategories={syncedGroup.categories}
            groupCategoryIcons={syncedGroup.category_icons}
            groupDefaultSplitMode={syncedGroup.default_split_mode}
            groupDefaultSplitConfig={syncedGroup.default_split_config}
            groupDefaultSplitLabel={defaultSplitRatioLabel(syncedGroup)}
            suggestedTags={
              groupSuggestions?.groupId === syncedGroup.id ? groupSuggestions.tags : knownTags
            }
            suggestedMetadataKeys={
              groupSuggestions?.groupId === syncedGroup.id
                ? groupSuggestions.metadataKeys
                : []
            }
            recurringRules={syncedRecurringRules}
            currentUserId={user.id}
            currentUserName={user.name}
            backLabel={expenseBackLabel}
            onBack={handleBackFromExpense}
            onDuplicate={(expense) => {
              setDuplicateExpense(expense);
              setAddExpenseSession((s) => s + 1);
              setAddExpenseOpen(true);
            }}
            onOpenRecurring={(rid) =>
              handleOpenRecurring(rid, {
                origin: 'expense',
                backExpenseId: selectedExpenseId,
              })
            }
            onConvertedToRefund={(parentExpenseId, refundId) => {
              setSelectedExpenseId(parentExpenseId);
              setSelectedRefundId(refundId ?? null);
              setSelectedCheckpointId(null);
              setSelectedRecurringRuleId(null);
              setRecurringInitialEdit(false);
              setExpenseBackLabel('Back to Ledger');
              navigate(
                {
                  kind: 'expense',
                  groupId: syncedGroup.id,
                  expenseId: parentExpenseId,
                  ...(refundId ? { refundId } : {}),
                },
                { backTo: 'ledger', replace: true },
              );
            }}
            onMutated={bumpMutationRefresh}
            refreshTick={refreshTick}
            onEditingChange={setInlineEditActive}
            offline={isOffline}
          />
        ) : selectedCheckpointId && syncedGroup ? (
          <SettlementDetailView
            key={`${syncedGroup.id}:${selectedCheckpointId}`}
            groupId={syncedGroup.id}
            checkpointId={selectedCheckpointId}
            groupCurrency={activeGroupCurrency}
            groupCategoryIcons={syncedGroup.category_icons}
            currentUserId={user.id}
            backLabel={settlementBackLabel}
            onBack={handleBackFromSettlement}
            onBackToLedger={handleBackToLedgerFromSettlement}
            onNavigateCheckpoint={handleNavigateSettlementCheckpoint}
            onOpenExpense={(expenseId) =>
              handleOpenExpense(expenseId, 'settlement', selectedCheckpointId)
            }
            onLoadedLabel={setSettlementLabel}
          />
        ) : selectedRecurringRuleId && syncedGroup ? (
          <RecurringDetailView
            key={`${syncedGroup.id}:${selectedRecurringRuleId}`}
            groupId={syncedGroup.id}
            ruleId={selectedRecurringRuleId}
            groupCurrency={activeGroupCurrency}
            members={syncedGroup.members}
            groupCategories={syncedGroup.categories}
            groupCategoryIcons={syncedGroup.category_icons}
            suggestedTags={
              groupSuggestions?.groupId === syncedGroup.id ? groupSuggestions.tags : knownTags
            }
            currentUserId={user.id}
            backLabel={recurringBackLabel}
            initialEdit={recurringInitialEdit}
            onInitialEditConsumed={() => setRecurringInitialEdit(false)}
            onBack={handleBackFromRecurring}
            onOpenExpense={(expenseId) =>
              handleOpenExpense(expenseId, 'recurring', undefined, selectedRecurringRuleId)
            }
            onConfirmRecurring={handleConfirmRecurring}
            onSkipRecurring={handleSkipRecurring}
            onStopRecurring={(rule) =>
              setStopConfirmTarget({ rule, source: 'recurring' })
            }
            busyRecurringIds={busyRecurringIds}
            externalError={recurringError}
            externalStatus={recurringStatus}
            onClearExternalStatus={() => setRecurringStatus('')}
            onMutated={bumpMutationRefresh}
            onLoadedTitle={setRecurringRuleTitle}
            refreshTick={refreshTick}
            onEditingChange={setInlineEditActive}
            offline={isOffline}
          />
        ) : (
          <>
            {syncedGroup && syncedLedger && (
              <BalanceCard
                group={syncedGroup}
                ledger={syncedLedger}
                currentUserId={user.id}
                readOnlyOffline={isOffline}
                pendingSyncCount={activeGroupQueuedItems.length}
                onAddExpense={() => {
                  setDuplicateExpense(null);
                  setEditingQueuedItem(null);
                  setAddExpenseSession((s) => s + 1);
                  setAddExpenseOpen(true);
                }}
                onScanReceipt={() => setScanReceiptOpen(true)}
                onSettleUp={() => setSettleUpOpen(true)}
              />
            )}

            <div
              className="tab-bar"
              role="tablist"
              aria-label="Group views"
              onKeyDown={handleTabKeyDown}
            >
              <button
                ref={ledgerTabRef}
                id="tab-ledger"
                type="button"
                role="tab"
                className="tab-btn"
                aria-selected={tab === 'ledger'}
                aria-controls="panel-ledger"
                tabIndex={tab === 'ledger' ? 0 : -1}
                onClick={() => switchTab('ledger')}
              >
                Ledger
              </button>
              <button
                ref={spendingTabRef}
                id="tab-spending"
                type="button"
                role="tab"
                className="tab-btn"
                aria-selected={tab === 'spending'}
                aria-controls="panel-spending"
                tabIndex={tab === 'spending' ? 0 : -1}
                disabled={uncachedTabsDisabled}
                title={uncachedTabsDisabled ? 'Available when online' : undefined}
                onClick={() => switchTab('spending')}
              >
                Spending
              </button>
              <button
                ref={activityTabRef}
                id="tab-activity"
                type="button"
                role="tab"
                className="tab-btn"
                aria-selected={tab === 'activity'}
                aria-controls="panel-activity"
                tabIndex={tab === 'activity' ? 0 : -1}
                disabled={uncachedTabsDisabled}
                title={uncachedTabsDisabled ? 'Available when online' : undefined}
                onClick={() => switchTab('activity')}
              >
                Activity
              </button>
              <button
                ref={importTabRef}
                id="tab-import"
                type="button"
                role="tab"
                className="tab-btn"
                aria-selected={tab === 'import'}
                aria-controls="panel-import"
                tabIndex={tab === 'import' ? 0 : -1}
                disabled={uncachedTabsDisabled}
                title={uncachedTabsDisabled ? 'Available when online' : undefined}
                onClick={() => switchTab('import')}
              >
                Import
                {syncedImportDrafts.length > 0 && (
                  <>
                    <span className="tab-count tabular" aria-hidden="true">
                      {syncedImportDrafts.length}
                    </span>
                    <span className="visually-hidden">
                      {' '}
                      ({syncedImportDrafts.length} private{' '}
                      {syncedImportDrafts.length === 1 ? 'draft' : 'drafts'})
                    </span>
                  </>
                )}
              </button>
              <button
                ref={recurringTabRef}
                id="tab-recurring"
                type="button"
                role="tab"
                className="tab-btn"
                aria-selected={tab === 'recurring'}
                aria-controls="panel-recurring"
                tabIndex={tab === 'recurring' ? 0 : -1}
                disabled={uncachedTabsDisabled}
                title={uncachedTabsDisabled ? 'Available when online' : undefined}
                onClick={() => switchTab('recurring')}
              >
                Recurring
              </button>
              <button
                ref={settingsTabRef}
                id="tab-settings"
                type="button"
                role="tab"
                className="tab-btn"
                aria-selected={tab === 'settings'}
                aria-controls="panel-settings"
                tabIndex={tab === 'settings' ? 0 : -1}
                disabled={uncachedTabsDisabled}
                title={uncachedTabsDisabled ? 'Available when online' : undefined}
                onClick={() => switchTab('settings')}
              >
                Settings
              </button>
            </div>

            {tab === 'ledger' ? (
              <div id="panel-ledger" role="tabpanel" aria-labelledby="tab-ledger">
                {syncedGroup && activeGroupQueuedItems.length > 0 && (
                  <PendingSyncSection
                    items={activeGroupQueuedItems}
                    online={isBrowserOnline && !offlineSnapshotSavedAt}
                    syncing={offlineQueueSyncing}
                    onEdit={handleEditQueuedItem}
                    onRetryItem={handleRetryQueuedItem}
                    onRetryAll={() => handleRetryAllQueued(syncedGroup.id)}
                    onDiscard={handleDiscardQueuedItem}
                  />
                )}
                {syncedGroup && syncedLedger ? (
                  <LedgerFeed
                    groupId={syncedGroup.id}
                    groupCategoryIcons={syncedGroup.category_icons}
                    ledger={syncedLedger}
                    members={syncedGroup.members}
                    currentUserId={user.id}
                    searchQuery={searchQuery}
                    onSearchChange={setSearchQuery}
                    activeCategory={activeCategory}
                    onCategoryChange={setActiveCategory}
                    availableCategories={Array.from(
                      new Map(
                        [
                          ...syncedGroup.categories,
                          ...knownCategories,
                          ...(activeCategory !== 'all' ? [activeCategory] : []),
                        ].map((c) => [c.toLowerCase(), c]),
                      ).values(),
                    )}
                    activeTag={activeTag}
                    onTagChange={setActiveTag}
                    availableTags={knownTags}
                    availableMetadataKeys={
                      groupSuggestions?.groupId === syncedGroup.id
                        ? groupSuggestions.metadataKeys
                        : []
                    }
                    recurringRules={syncedRecurringRules}
                    onBulkEdited={() => bumpMutationRefresh()}
                    ledgerView={ledgerView}
                    onChangeLedgerView={handleChangeLedgerView}
                    chronologicalLoading={chronologicalLoading}
                    chronologicalLoadingMore={chronologicalLoadingMore}
                    chronologicalLoadMoreError={chronologicalLoadMoreError}
                    onLoadMoreChronological={handleLoadMoreChronological}
                    ledgerViewError={ledgerError}
                    onRetryLedger={bumpRefresh}
                    showSettled={showSettled}
                    settledLoading={settledLoading}
                    settledLoadingMore={settledLoadingMore}
                    settledLoadMoreError={settledLoadMoreError}
                    onToggleSettled={() => setShowSettled((prev) => !prev)}
                    onLoadMoreSettled={handleLoadMoreSettled}
                    onOpenExpense={(id) => handleOpenExpense(id, 'ledger')}
                    onOpenSettlement={(cpId) => handleOpenSettlement(cpId, 'ledger')}
                    onToggleReaction={handleToggleFeedReaction}
                    onConfirmRefund={handleConfirmFeedRefund}
                    confirmingRefundIds={confirmingRefundIds}
                    onOpenRecurring={(rid, opts) =>
                      handleOpenRecurring(rid, { ...opts, origin: 'ledger' })
                    }
                    offline={isOffline}
                  />
                ) : (
                  <div className="card">
                    <p className="muted" style={{ margin: 0 }}>
                      Loading ledger…
                    </p>
                  </div>
                )}
              </div>
            ) : tab === 'spending' ? (
              <div id="panel-spending" role="tabpanel" aria-labelledby="tab-spending">
                <SpendingView
                  groupId={syncedGroup?.id ?? null}
                  groupCurrency={activeGroupCurrency}
                  groupCategoryIcons={syncedGroup?.category_icons}
                  currentUserId={user.id}
                  viewMode={spendingView}
                  onChangeViewMode={handleChangeSpendingView}
                  period={spendingPeriod}
                  onChangePeriod={handleChangeSpendingPeriod}
                  month={spendingMonth}
                  onChangeMonth={handleChangeSpendingMonth}
                  quarter={spendingQuarter}
                  onChangeQuarter={handleChangeSpendingQuarter}
                  year={spendingYear}
                  onChangeYear={handleChangeSpendingYear}
                  scope={spendingScope}
                  onChangeScope={handleChangeSpendingScope}
                  onDrillDownMonth={handleDrillDownSpendingMonth}
                  onDrillDownYear={handleDrillDownSpendingYear}
                  involvedOnly={spendingInvolvedOnly}
                  onChangeInvolvedOnly={handleChangeSpendingInvolvedOnly}
                  activeCategory={spendingCategory}
                  activeTag={spendingTag}
                  activeUntagged={spendingUntagged}
                  onSelectCategory={handleSelectSpendingCategory}
                  onSelectTag={handleSelectSpendingTag}
                  onSelectUntagged={handleSelectSpendingUntagged}
                  onAutoSelectTag={handleAutoSelectSpendingTag}
                  onClearFilters={handleClearSpendingFilters}
                  onOpenExpense={(id) => handleOpenExpense(id, 'spending')}
                  onOpenSettings={handleOpenSettingsBackups}
                  summary={
                    spending &&
                    spending.group_id === activeGroupId &&
                    (spending.period || 'month') === spendingPeriod &&
                    (spending.scope || 'group') === spendingScope &&
                    (spendingPeriod === 'all_time' ||
                      spending.month ===
                        (spendingPeriod === 'month'
                          ? spendingMonth
                          : spendingPeriod === 'quarter'
                            ? spendingQuarter
                            : spendingYear)) &&
                    Boolean(spending.involved_only) ===
                      (spendingScope === 'group' ? spendingInvolvedOnly : false)
                      ? spending
                      : null
                  }
                  loading={spendingLoading}
                  error={spendingError}
                  trendMonths={spendingTrendMonths}
                  onChangeTrendMonths={setSpendingTrendMonths}
                  refreshTick={refreshTick}
                  offline={isOffline}
                />
              </div>
            ) : tab === 'activity' ? (
              <div id="panel-activity" role="tabpanel" aria-labelledby="tab-activity">
                <ActivityView
                  key={`${activeGroupId ?? ''}:${user.id}`}
                  groupId={activeGroupId ?? ''}
                  refreshTick={refreshTick}
                  groupCurrency={activeGroupCurrency}
                  members={syncedGroup?.members ?? []}
                  openSettlements={syncedLedger?.open_settlements ?? []}
                  checkpoints={syncedLedger?.checkpoints ?? []}
                  onRestore={handleRestoreActivity}
                  onOpenExpense={(id) => handleOpenExpense(id, 'activity')}
                  onOpenSettlement={(cpId) => handleOpenSettlement(cpId, 'activity')}
                  onViewLedger={() => switchTab('ledger')}
                  onViewRecurring={handleViewRecurring}
                  onOpenRecurring={(rid) =>
                    handleOpenRecurring(rid, { origin: 'activity' })
                  }
                  offline={isOffline}
                />
              </div>
            ) : tab === 'import' ? (
              <div id="panel-import" role="tabpanel" aria-labelledby="tab-import">
                {syncedGroup ? (
                  <ImportView
                    key={`${syncedGroup.id}:${user.id}`}
                    group={syncedGroup}
                    currentUserId={user.id}
                    drafts={syncedImportDrafts}
                    draftsLoading={importDraftsLoading}
                    draftsError={importDraftsError}
                    suggestedTags={
                      groupSuggestions?.groupId === syncedGroup.id
                        ? groupSuggestions.tags
                        : knownTags
                    }
                    suggestedMetadataKeys={
                      groupSuggestions?.groupId === syncedGroup.id
                        ? groupSuggestions.metadataKeys
                        : []
                    }
                    onDraftsChanged={bumpImportDrafts}
                    onCommitted={bumpMutationRefresh}
                    onViewLedger={() => switchTab('ledger')}
                    offline={isOffline}
                  />
                ) : (
                  <div className="card">
                    <p className="muted" style={{ margin: 0 }}>
                      Loading group details…
                    </p>
                  </div>
                )}
              </div>
            ) : tab === 'recurring' ? (
              <div id="panel-recurring" role="tabpanel" aria-labelledby="tab-recurring">
                {syncedGroup ? (
                  <RecurringView
                    group={syncedGroup}
                    currentUserId={user.id}
                    suggestedTags={
                      groupSuggestions?.groupId === syncedGroup.id
                        ? groupSuggestions.tags
                        : knownTags
                    }
                    recurringRules={syncedRecurringRules}
                    recurringLoading={recurringLoading}
                    recurringError={recurringError}
                    onOpenRecurring={(rid, opts) =>
                      handleOpenRecurring(rid, { ...opts, origin: 'recurring' })
                    }
                    onStopRecurring={(rule) =>
                      setStopConfirmTarget({ rule, source: 'recurring' })
                    }
                    onRecurringCreated={bumpMutationRefresh}
                    busyRecurringIds={busyRecurringIds}
                    offline={isOffline}
                  />
                ) : (
                  <div className="card">
                    <p className="muted" style={{ margin: 0 }}>
                      Loading recurring bills…
                    </p>
                  </div>
                )}
              </div>
            ) : (
              <div id="panel-settings" role="tabpanel" aria-labelledby="tab-settings">
                {syncedGroup ? (
                  <GroupSettingsView
                    group={syncedGroup}
                    hasFinancialHistory={hasFinancialHistory}
                    recurringRules={syncedRecurringRules}
                    currentUserId={user.id}
                    onGroupUpdated={(updated) => {
                      setGroups((prev) =>
                        prev.map((g) => (g.id === updated.id ? updated : g)),
                      );
                      if (activeGroupIdRef.current === updated.id) {
                        setGroupDetail(updated);
                        bumpMutationRefresh();
                      }
                    }}
                    onOpenInvite={() => setInvitePartnerOpen(true)}
                    onOpenAddMember={() => setAddMemberOpen(true)}
                    offline={isOffline}
                  />
                ) : (
                  <div className="card">
                    <p className="muted" style={{ margin: 0 }}>
                      Loading group settings…
                    </p>
                  </div>
                )}
              </div>
            )}
          </>
        )}
      </main>

      {(() => {
        const scanDialogGroup = syncedGroup ?? (scanReceiptOpen ? groupDetail : null);
        if (!scanDialogGroup) {
          return null;
        }
        const scanGroupSwitching = Boolean(
          scanReceiptOpen && activeGroupId && scanDialogGroup.id !== activeGroupId,
        );
        return (
          <ScanReceiptDialog
            open={scanReceiptOpen}
            onClose={() => {
              setScanReceiptOpen(false);
              setSharedReceiptFiles(undefined);
            }}
            group={scanDialogGroup}
            selectedGroupId={activeGroupId ?? scanDialogGroup.id}
            groupSwitching={scanGroupSwitching}
            groups={groups}
            onSelectGroup={handleSelectGroupInScanDialog}
            currentUserId={user.id}
            suggestedTags={
              groupSuggestions?.groupId === scanDialogGroup.id ? groupSuggestions.tags : knownTags
            }
            suggestedMetadataKeys={
              groupSuggestions?.groupId === scanDialogGroup.id
                ? groupSuggestions.metadataKeys
                : []
            }
            initialFiles={sharedReceiptFiles}
            onCreated={(opts) => {
              if (!opts?.keepOpen) {
                setScanReceiptOpen(false);
                setSharedReceiptFiles(undefined);
              }
              bumpMutationRefresh();
            }}
          />
        );
      })()}

      {syncedGroup && (
        <>
          <AddExpenseDialog
            open={addExpenseOpen}
            onClose={() => {
              setAddExpenseOpen(false);
              setDuplicateExpense(null);
              setEditingQueuedItem(null);
            }}
            group={syncedGroup}
            currentUserId={user.id}
            suggestedTags={
              groupSuggestions?.groupId === syncedGroup.id ? groupSuggestions.tags : knownTags
            }
            suggestedMetadataKeys={
              groupSuggestions?.groupId === syncedGroup.id
                ? groupSuggestions.metadataKeys
                : []
            }
            duplicateExpense={duplicateExpense}
            editingQueuedItem={editingQueuedItem}
            sessionKey={addExpenseSession}
            readOnlyOffline={Boolean(offlineSnapshotSavedAt) || !isBrowserOnline}
            onCreated={(created) => {
              const wasDuplicate = duplicateExpense !== null;
              const prevExpenseId = selectedExpenseId;
              setAddExpenseOpen(false);
              setDuplicateExpense(null);
              setEditingQueuedItem(null);
              bumpMutationRefresh();
              if (wasDuplicate && activeGroupIdRef.current) {
                const gid = activeGroupIdRef.current;
                setSelectedExpenseId(created.id);
                setSelectedRefundId(null);
                setSelectedCheckpointId(null);
                setSelectedRecurringRuleId(null);
                setRecurringInitialEdit(false);
                if (created.id === prevExpenseId) {
                  setExpenseDetailRefreshTick((t) => t + 1);
                }
                navigate(
                  { kind: 'expense', groupId: gid, expenseId: created.id },
                  {
                    replace: true,
                    backTo: readHistoryBackTo(window.history.state),
                    backCheckpointId: readHistoryBackCheckpointId(window.history.state),
                    backRuleId: readHistoryBackRuleId(window.history.state),
                  },
                );
              }
            }}
            onQueued={(item, mode) => {
              setAddExpenseOpen(false);
              setDuplicateExpense(null);
              setEditingQueuedItem(null);
              const uid = currentUserIdRef.current;
              if (uid) {
                setOfflineQueue(loadOfflineQueue(uid));
              }
              if (mode === 'updated' && isBrowserOnlineRef.current && !offlineSnapshotSavedAtRef.current && !offlineAuthPausedRef.current) {
                void runOfflineQueueFlush({ onlyIds: [item.id], retryFailed: true });
              }
            }}
          />

          {syncedLedger && (
            <SettleUpDialog
              open={settleUpOpen}
              onClose={() => setSettleUpOpen(false)}
              group={syncedGroup}
              ledger={syncedLedger}
              currentUserId={user.id}
              onSettled={() => {
                setSettleUpOpen(false);
                bumpMutationRefresh();
              }}
            />
          )}

          <InvitePartnerDialog
            open={invitePartnerOpen}
            onClose={() => setInvitePartnerOpen(false)}
            group={syncedGroup}
          />

          <AddMemberDialog
            open={addMemberOpen}
            onClose={() => setAddMemberOpen(false)}
            group={syncedGroup}
            onUpdated={(updated) => {
              setGroupDetail(updated);
              setGroups((prev) =>
                prev.map((g) => (g.id === updated.id ? updated : g)),
              );
              setAddMemberOpen(false);
              bumpMutationRefresh();
            }}
          />
        </>
      )}

      <ModalDialog
        open={stopConfirmTarget !== null}
        onClose={() => setStopConfirmTarget(null)}
        title={
          stopConfirmTarget
            ? `Stop repeating ${formatFrequencyAdjective(stopConfirmTarget.rule.frequency)} bill?`
            : 'Stop repeating bill?'
        }
        subtitle={
          stopConfirmTarget
            ? `${formatExpenseTitle(stopConfirmTarget.rule.payee, stopConfirmTarget.rule.description)} · Next due ${formatDateWithYear(stopConfirmTarget.rule.next_run_date)}`
            : undefined
        }
      >
        {stopConfirmTarget && (
          <div className="form-stack">
            <p style={{ margin: 0, fontSize: '0.9rem' }}>
              <strong>{formatExpenseTitle(stopConfirmTarget.rule.payee, stopConfirmTarget.rule.description)}</strong> (
              {formatMinor(stopConfirmTarget.rule.amount_minor, activeGroupCurrency)}/{formatFrequencyPerUnit(stopConfirmTarget.rule.frequency)}) will no
              longer appear as a suggested recurring bill. Existing expenses in
              your ledger will not be affected.
            </p>
            <div className="form-actions">
              <button
                type="button"
                className="btn"
                data-initial-focus="true"
                onClick={() => setStopConfirmTarget(null)}
              >
                Cancel
              </button>
              <button
                type="button"
                className="btn btn-danger"
                disabled={isOffline || busyRecurringIds.has(stopConfirmTarget.rule.id)}
                title={isOffline ? 'Requires an internet connection' : undefined}
                onClick={handleConfirmStopRecurring}
              >
                Stop repeating
              </button>
            </div>
          </div>
        )}
      </ModalDialog>

      <ConfirmDialog
        open={skipConfirmTarget !== null}
        title="Skip this occurrence?"
        subtitle={
          skipConfirmTarget
            ? `${formatExpenseTitle(skipConfirmTarget.payee, skipConfirmTarget.description)} · Due ${formatDateWithYear(skipConfirmTarget.next_run_date)}`
            : undefined
        }
        description={
          skipConfirmTarget ? (
            <>
              Skip{' '}
              <strong>
                {formatExpenseTitle(skipConfirmTarget.payee, skipConfirmTarget.description)}
              </strong>{' '}
              ({formatMinor(skipConfirmTarget.amount_minor, activeGroupCurrency)}) due{' '}
              <strong>{formatDateWithYear(skipConfirmTarget.next_run_date)}</strong>? This will
              advance the next due date without recording an expense. You can adjust it in the
              Recurring tab.
            </>
          ) : null
        }
        confirmLabel="Skip Occurrence"
        confirmVariant="primary"
        busy={skipConfirmTarget ? busyRecurringIds.has(skipConfirmTarget.id) : false}
        busyLabel="Skipping…"
        confirmDisabled={isOffline}
        confirmDisabledTitle="Requires an internet connection"
        error={skipConfirmError}
        onConfirm={handleConfirmSkipRecurring}
        onCancel={() => {
          setSkipConfirmTarget(null);
          setSkipConfirmError('');
        }}
      />

      <CreateGroupDialog
        open={newGroupOpen}
        onClose={() => setNewGroupOpen(false)}
        onCreated={(created) => {
          setNewGroupOpen(false);
          switchSeqRef.current += 1;
          resetGroupViewState();
          setGroupDetail(created);
          setGroups((prev) =>
            prev.some((g) => g.id === created.id) ? prev : [...prev, created],
          );
          setActiveGroupId(created.id);
          applyTabState('ledger');
          navigate({ kind: 'tab', groupId: created.id, tab: 'ledger' });
          bumpMutationRefresh();
        }}
      />

      <ProfileSettingsDialog
        open={profileOpen}
        onClose={() => setProfileOpen(false)}
        user={user}
        onSynced={(updated) => {
          setAuth((prev) =>
            prev.kind === 'signed_in'
              ? {
                  ...prev,
                  user: updated,
                  devUsers: prev.devUsers.map((u) => (u.id === updated.id ? updated : u)),
                }
              : prev,
          );
          setGroupDetail((prev) =>
            prev
              ? {
                  ...prev,
                  members: prev.members.map((m) =>
                    m.id === updated.id
                      ? {
                          ...m,
                          name: updated.name,
                          venmo_handle: updated.venmo_handle,
                          avatar_emoji: updated.avatar_emoji,
                          avatar_color: updated.avatar_color,
                          avatar_photo_url: updated.avatar_photo_url,
                          avatar_url: updated.avatar_url,
                        }
                      : m,
                  ),
                }
              : prev,
          );
        }}
        onUpdated={(updated) => {
          setAuth((prev) =>
            prev.kind === 'signed_in'
              ? {
                  ...prev,
                  user: updated,
                  devUsers: prev.devUsers.map((u) => (u.id === updated.id ? updated : u)),
                }
              : prev,
          );
          setGroupDetail((prev) =>
            prev
              ? {
                  ...prev,
                  members: prev.members.map((m) =>
                    m.id === updated.id
                      ? {
                          ...m,
                          name: updated.name,
                          venmo_handle: updated.venmo_handle,
                          avatar_emoji: updated.avatar_emoji,
                          avatar_color: updated.avatar_color,
                          avatar_photo_url: updated.avatar_photo_url,
                          avatar_url: updated.avatar_url,
                        }
                      : m,
                  ),
                }
              : prev,
          );
          setProfileOpen(false);
          bumpMutationRefresh();
        }}
        onLogout={handleLogout}
        maintenanceEnabled={Boolean(maintenance?.enabled)}
        onOpenMaintenance={() => {
          setProfileOpen(false);
          setMaintenanceActionError('');
          setMaintenanceDialogOpen(true);
        }}
      />
      {mcpConfig.enabled && (
        <ConnectedAppsDialog
          key={user.id}
          open={connectedAppsOpen}
          onClose={() => setConnectedAppsOpen(false)}
          mcpUrl={mcpConfig.url}
        />
      )}
      {adminMaintenanceDialog}
      {pendingLiveUpdate && (() => {
        const portalTarget = topOpenDialog?.isConnected && topOpenDialog.open ? topOpenDialog : null;
        const pill = (
          <div
            className={`live-refresh-pill${portalTarget ? ' live-refresh-pill-in-dialog' : ''}`}
            role="status"
            aria-live="polite"
          >
            <span className="live-refresh-pill-dot" aria-hidden="true" />
            <span className="live-refresh-pill-text">New updates available</span>
            <button
              type="button"
              className="live-refresh-pill-action"
              onClick={applyLiveRefreshNow}
            >
              Refresh
            </button>
            <button
              type="button"
              className="live-refresh-pill-dismiss"
              aria-label="Dismiss update notice"
              onClick={() => setPendingLiveUpdate(false)}
            >
              ×
            </button>
          </div>
        );
        return portalTarget ? createPortal(pill, portalTarget) : pill;
      })()}
      {signOutConfirmDialog}
    </div>
  );
}
