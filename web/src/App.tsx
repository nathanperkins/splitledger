import { useCallback, useEffect, useMemo, useRef, useState, type KeyboardEvent, type RefObject } from 'react';
import {
  api,
  ApiError,
  type ActivityLogDTO,
  type GroupDetailDTO,
  type GroupSummaryDTO,
  type ImportDraftSummaryDTO,
  type LedgerResponse,
  type RecurringRuleDTO,
  type SpendingSummaryDTO,
  type UserDTO,
} from './api/client';
import { currentYearMonth, formatDateWithYear } from './lib/dates';
import { formatCents } from './lib/money';
import { ActivityView } from './components/ActivityView';
import { AddExpenseDialog } from './components/AddExpenseDialog';
import { BalanceCard } from './components/BalanceCard';
import {
  AddMemberDialog,
  CreateGroupDialog,
  DefaultSplitDialog,
  ProfileSettingsDialog,
} from './components/GroupDialogs';
import { ImportView } from './components/ImportView';
import { InviteAcceptView } from './components/InviteAcceptView';
import { InvitePartnerDialog } from './components/InvitePartnerDialog';
import { ItemDetailView } from './components/ItemDetailView';
import { LedgerFeed } from './components/LedgerFeed';
import { ModalDialog } from './components/ModalDialog';
import { ScanReceiptDialog } from './components/ScanReceiptDialog';
import { SettleUpDialog } from './components/SettleUpDialog';
import { SpendingView } from './components/SpendingView';

type AuthState =
  | { kind: 'loading' }
  | { kind: 'signed_out'; devUsers: UserDTO[]; devAuthEnabled: boolean }
  | { kind: 'signed_in'; user: UserDTO; devUsers: UserDTO[]; devAuthEnabled: boolean };

type ActiveTab = 'ledger' | 'spending' | 'activity' | 'import';

const INVITE_PATH_RE = /^\/invite\/([^/]+)\/?$/;
const PENDING_INVITE_KEY = 'splitledger.pending_invite';

function clearPendingInviteStorage() {
  try {
    window.sessionStorage.removeItem(PENDING_INVITE_KEY);
  } catch {
    // Ignore storage access errors.
  }
}

function extractInviteToken(pathname: string): string | null {
  const m = INVITE_PATH_RE.exec(pathname);
  if (!m) {
    return null;
  }
  try {
    return decodeURIComponent(m[1]).trim() || null;
  } catch {
    return m[1].trim() || null;
  }
}

function readInitialInviteToken(): string | null {
  if (typeof window === 'undefined') {
    return null;
  }
  const direct = extractInviteToken(window.location.pathname);
  if (direct) {
    clearPendingInviteStorage();
    return direct;
  }
  if (window.location.pathname === '/') {
    try {
      const saved = window.sessionStorage.getItem(PENDING_INVITE_KEY);
      window.sessionStorage.removeItem(PENDING_INVITE_KEY);
      if (saved) {
        const token = extractInviteToken(saved);
        if (token) {
          window.history.replaceState({}, '', saved);
          return token;
        }
      }
    } catch {
      // Ignore storage access errors.
    }
  }
  return null;
}

function readInitialDeepLink(): { groupId: string | null; expenseId: string | null } | null {
  if (typeof window === 'undefined' || window.location.pathname !== '/') {
    return null;
  }
  const params = new URLSearchParams(window.location.search);
  const groupId = params.get('group')?.trim() || null;
  const expenseId = params.get('expense')?.trim() || null;
  if (!groupId && !expenseId) {
    return null;
  }
  return { groupId, expenseId };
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

export function App() {
  const [auth, setAuth] = useState<AuthState>({ kind: 'loading' });
  const [authError, setAuthError] = useState('');
  const [inviteToken, setInviteToken] = useState<string | null>(() => readInitialInviteToken());
  const pendingDeepLinkRef = useRef<{ groupId: string | null; expenseId: string | null } | null>(
    readInitialDeepLink(),
  );

  const [groups, setGroups] = useState<GroupSummaryDTO[]>([]);
  const [activeGroupId, setActiveGroupId] = useState<string | null>(null);
  const [groupDetail, setGroupDetail] = useState<GroupDetailDTO | null>(null);
  const [ledger, setLedger] = useState<LedgerResponse | null>(null);
  const [ledgerError, setLedgerError] = useState('');
  const [refreshTick, setRefreshTick] = useState(0);

  const [tab, setTab] = useState<ActiveTab>('ledger');
  const [selectedExpenseId, setSelectedExpenseId] = useState<string | null>(null);
  const [searchQuery, setSearchQuery] = useState('');
  const [activeTag, setActiveTag] = useState('all');
  const [knownTags, setKnownTags] = useState<string[]>([]);
  const [showSettled, setShowSettled] = useState(false);
  const [settledLoading, setSettledLoading] = useState(false);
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
    source: 'ledger' | 'spending';
  } | null>(null);

  const [spendingMonth, setSpendingMonth] = useState(() => currentYearMonth());
  const [spending, setSpending] = useState<SpendingSummaryDTO | null>(null);
  const [spendingLoading, setSpendingLoading] = useState(false);
  const [spendingError, setSpendingError] = useState('');
  const [recurringRulesState, setRecurringRulesState] = useState<{
    groupId: string;
    rules: RecurringRuleDTO[];
  } | null>(null);
  const [recurringLoading, setRecurringLoading] = useState(false);
  const [recurringError, setRecurringError] = useState('');

  const [activities, setActivities] = useState<ActivityLogDTO[]>([]);
  const [activityLoading, setActivityLoading] = useState(false);
  const [activityError, setActivityError] = useState('');

  const [importDraftsState, setImportDraftsState] = useState<{
    groupId: string;
    userId: string;
    drafts: ImportDraftSummaryDTO[];
  } | null>(null);
  const [importDraftsLoading, setImportDraftsLoading] = useState(false);
  const [importDraftsError, setImportDraftsError] = useState('');

  const [addExpenseOpen, setAddExpenseOpen] = useState(false);
  const [scanReceiptOpen, setScanReceiptOpen] = useState(false);
  const [settleUpOpen, setSettleUpOpen] = useState(false);
  const [newGroupOpen, setNewGroupOpen] = useState(false);
  const [defaultSplitOpen, setDefaultSplitOpen] = useState(false);
  const [invitePartnerOpen, setInvitePartnerOpen] = useState(false);
  const [addMemberOpen, setAddMemberOpen] = useState(false);
  const [profileOpen, setProfileOpen] = useState(false);

  const switchSeqRef = useRef(0);
  const activeGroupIdRef = useRef(activeGroupId);
  activeGroupIdRef.current = activeGroupId;
  const tabRef = useRef<ActiveTab>(tab);
  tabRef.current = tab;
  const preserveLedgerErrorRef = useRef(false);
  const preserveRecurringErrorRef = useRef(false);
  const pendingScrollToRecurringRef = useRef(false);
  const ledgerTabRef = useRef<HTMLButtonElement>(null);
  const spendingTabRef = useRef<HTMLButtonElement>(null);
  const activityTabRef = useRef<HTMLButtonElement>(null);
  const importTabRef = useRef<HTMLButtonElement>(null);

  const bumpRefresh = useCallback(() => {
    setRefreshTick((t) => t + 1);
  }, []);

  const switchTab = useCallback((nextTab: ActiveTab) => {
    setTab(nextTab);
    if (nextTab !== 'ledger') {
      preserveLedgerErrorRef.current = false;
      setLedgerError('');
    }
    if (nextTab !== 'spending') {
      pendingScrollToRecurringRef.current = false;
      preserveRecurringErrorRef.current = false;
      setRecurringError('');
    }
    if (nextTab !== 'import') {
      setImportDraftsError('');
    } else {
      setImportRefreshTick((t) => t + 1);
    }
  }, []);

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

  const handleViewSpendingRecurring = useCallback(() => {
    setSelectedExpenseId(null);
    pendingScrollToRecurringRef.current = true;
    switchTab('spending');
    window.requestAnimationFrame(() => {
      scrollAndFocusRecurringSection();
    });
  }, [switchTab, scrollAndFocusRecurringSection]);

  useEffect(() => {
    const hasCurrentSpending =
      spending !== null &&
      spending.group_id === activeGroupId &&
      spending.month === spendingMonth;
    if (
      tab !== 'spending' ||
      spendingLoading ||
      (!hasCurrentSpending && !spendingError) ||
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
    spending,
    spendingLoading,
    spendingError,
    activeGroupId,
    spendingMonth,
    scrollAndFocusRecurringSection,
  ]);

  const resetGroupViewState = useCallback(() => {
    setGroupDetail(null);
    setLedger(null);
    setSpending(null);
    setRecurringRulesState(null);
    setActivities([]);
    setImportDraftsState(null);
    setImportDraftsLoading(false);
    setImportDraftsError('');
    setSelectedExpenseId(null);
    setStopConfirmTarget(null);
    setScanReceiptOpen(false);
    setInvitePartnerOpen(false);
    setSearchQuery('');
    setActiveTag('all');
    setKnownTags([]);
    setShowSettled(false);
    confirmingRefundIdsRef.current.clear();
    setConfirmingRefundIds(new Set());
    busyRecurringIdsRef.current.clear();
    setBusyRecurringIds(new Set());
    preserveLedgerErrorRef.current = false;
    preserveRecurringErrorRef.current = false;
    setLedgerError('');
    setSpendingError('');
    setRecurringError('');
    setActivityError('');
  }, []);

  // Initial auth bootstrap: single 200 OK session probe avoids 401/403 console errors.
  useEffect(() => {
    const controller = new AbortController();
    let cancelled = false;

    async function bootstrap() {
      try {
        const session = await api.getSession(controller.signal);
        let devUsers: UserDTO[] = [];
        if (session.dev_auth_enabled) {
          const res = await api.listDevUsers(controller.signal);
          devUsers = res.users;
        }
        if (cancelled) {
          return;
        }
        if (session.authenticated && session.user) {
          setAuth({
            kind: 'signed_in',
            user: session.user,
            devUsers,
            devAuthEnabled: session.dev_auth_enabled,
          });
        } else {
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
  }, []);

  const currentUserId = auth.kind === 'signed_in' ? auth.user.id : null;
  const [groupsReadyForUser, setGroupsReadyForUser] = useState<string | null>(null);

  // Load groups first whenever the authenticated user changes or refreshes,
  // sequencing before groupDetail/ledger/activity fetches so switching users
  // never fires 403/404 against a group the new user does not belong to.
  useEffect(() => {
    if (!currentUserId) {
      setGroups([]);
      setActiveGroupId(null);
      setGroupDetail(null);
      setLedger(null);
      setActivities([]);
      setImportDraftsState(null);
      setImportDraftsLoading(false);
      setImportDraftsError('');
      setGroupsReadyForUser(null);
      return;
    }
    const controller = new AbortController();
    api
      .listGroups(controller.signal)
      .then((res) => {
        if (controller.signal.aborted) {
          return;
        }
        const sorted = [...res.groups].sort((a, b) =>
          a.created_at.localeCompare(b.created_at),
        );
        setGroups(sorted);
        const deepLink = pendingDeepLinkRef.current;
        if (deepLink) {
          pendingDeepLinkRef.current = null;
          if (deepLink.groupId && sorted.some((g) => g.id === deepLink.groupId)) {
            setActiveGroupId(deepLink.groupId);
            if (deepLink.expenseId) {
              setSelectedExpenseId(deepLink.expenseId);
            }
          } else {
            setActiveGroupId((prev) => {
              if (prev && sorted.some((g) => g.id === prev)) {
                return prev;
              }
              return sorted[0]?.id ?? null;
            });
          }
          if (window.location.pathname === '/' && window.location.search) {
            window.history.replaceState({}, '', '/');
          }
        } else {
          setActiveGroupId((prev) => {
            if (prev && sorted.some((g) => g.id === prev)) {
              return prev;
            }
            return sorted[0]?.id ?? null;
          });
        }
        setGroupsReadyForUser(currentUserId);
      })
      .catch((err) => {
        if (!controller.signal.aborted) {
          setLedgerError(
            err instanceof Error ? err.message : 'Failed to load groups.',
          );
          setGroupsReadyForUser(currentUserId);
        }
      });
    return () => controller.abort();
  }, [currentUserId, refreshTick]);

  const activeGroupAuthorized =
    Boolean(currentUserId) &&
    Boolean(activeGroupId) &&
    groupsReadyForUser === currentUserId &&
    groups.some((g) => g.id === activeGroupId);

  // Load active group detail.
  useEffect(() => {
    if (!activeGroupAuthorized || !activeGroupId) {
      return;
    }
    const controller = new AbortController();
    api
      .getGroup(activeGroupId, controller.signal)
      .then((detail) => {
        if (!controller.signal.aborted) {
          setGroupDetail(detail);
        }
      })
      .catch((err) => {
        if (!controller.signal.aborted) {
          setLedgerError(
            err instanceof Error ? err.message : 'Failed to load group details.',
          );
        }
      });
    return () => controller.abort();
  }, [activeGroupAuthorized, activeGroupId, refreshTick]);

  // Load ledger feed (with optional search/tag/include_settled).
  useEffect(() => {
    if (!activeGroupAuthorized || !activeGroupId) {
      return;
    }
    const controller = new AbortController();
    if (showSettled) {
      setSettledLoading(true);
    }
    const timer = window.setTimeout(() => {
      api
        .getLedger(
          activeGroupId,
          { q: searchQuery, tag: activeTag, includeSettled: showSettled },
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
        })
        .catch((err) => {
          if (controller.signal.aborted) {
            return;
          }
          setLedgerError(
            err instanceof Error ? err.message : 'Failed to load ledger.',
          );
          setSettledLoading(false);
        });
    }, searchQuery ? 180 : 0);

    return () => {
      window.clearTimeout(timer);
      controller.abort();
    };
  }, [activeGroupAuthorized, activeGroupId, searchQuery, activeTag, showSettled, refreshTick]);

  // Load monthly net spending summary when Spending tab is active.
  useEffect(() => {
    if (!activeGroupAuthorized || !activeGroupId || tab !== 'spending') {
      return;
    }
    const controller = new AbortController();
    setSpendingLoading(true);
    setSpendingError('');
    api
      .getSpending(activeGroupId, spendingMonth, controller.signal)
      .then((res) => {
        if (!controller.signal.aborted) {
          setSpending(res);
          setSpendingLoading(false);
        }
      })
      .catch((err) => {
        if (!controller.signal.aborted) {
          setSpendingError(
            err instanceof Error ? err.message : 'Failed to load monthly spending.',
          );
          setSpendingLoading(false);
        }
      });
    return () => controller.abort();
  }, [activeGroupAuthorized, activeGroupId, tab, spendingMonth, refreshTick]);

  // Load active recurring bills when Spending tab is active.
  useEffect(() => {
    if (!activeGroupAuthorized || !activeGroupId || tab !== 'spending') {
      return;
    }
    const targetGroupId = activeGroupId;
    const controller = new AbortController();
    setRecurringLoading(true);
    if (!preserveRecurringErrorRef.current) {
      setRecurringError('');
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
        if (!controller.signal.aborted) {
          setRecurringError(
            err instanceof Error ? err.message : 'Failed to load recurring bills.',
          );
          setRecurringLoading(false);
        }
      });
    return () => controller.abort();
  }, [activeGroupAuthorized, activeGroupId, tab, refreshTick]);

  // Load activity log when Activity tab is active.
  useEffect(() => {
    if (!activeGroupAuthorized || !activeGroupId || tab !== 'activity') {
      return;
    }
    const controller = new AbortController();
    setActivityLoading(true);
    setActivityError('');
    api
      .getActivity(activeGroupId, controller.signal)
      .then((res) => {
        if (!controller.signal.aborted) {
          setActivities(res.activities);
          setActivityLoading(false);
        }
      })
      .catch((err) => {
        if (!controller.signal.aborted) {
          setActivityError(
            err instanceof Error ? err.message : 'Failed to load activity log.',
          );
          setActivityLoading(false);
        }
      });
    return () => controller.abort();
  }, [activeGroupAuthorized, activeGroupId, tab, refreshTick]);

  // Load caller's private active import drafts for the active group (powers tab count badge + ImportView).
  const [importRefreshTick, setImportRefreshTick] = useState(0);
  const bumpImportDrafts = useCallback(() => {
    setImportRefreshTick((t) => t + 1);
  }, []);

  useEffect(() => {
    if (!activeGroupAuthorized || !activeGroupId || !currentUserId) {
      return;
    }
    const targetGroupId = activeGroupId;
    const targetUserId = currentUserId;
    const startSeq = switchSeqRef.current;
    const controller = new AbortController();
    setImportDraftsLoading(true);
    setImportDraftsError('');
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
        setImportDraftsError(
          err instanceof Error ? err.message : 'Failed to load import drafts.',
        );
        setImportDraftsLoading(false);
      });
    return () => controller.abort();
  }, [activeGroupAuthorized, activeGroupId, currentUserId, refreshTick, importRefreshTick]);

  const handleSelectGroup = (groupId: string) => {
    if (groupId === activeGroupId) {
      setSelectedExpenseId(null);
      return;
    }
    switchSeqRef.current += 1;
    resetGroupViewState();
    setActiveGroupId(groupId);
    switchTab('ledger');
  };

  const handleDevSwitch = async (userId: string) => {
    const seq = ++switchSeqRef.current;
    setAuthError('');
    try {
      const switched = await api.devSwitch(userId);
      if (seq !== switchSeqRef.current) {
        return;
      }
      resetGroupViewState();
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

  const handleLogout = async () => {
    setAuthError('');
    try {
      await api.logout();
    } catch (err) {
      setAuthError(err instanceof Error ? err.message : 'Failed to sign out.');
      return;
    }
    switchSeqRef.current += 1;
    setProfileOpen(false);
    setAddExpenseOpen(false);
    setScanReceiptOpen(false);
    setSettleUpOpen(false);
    setNewGroupOpen(false);
    setDefaultSplitOpen(false);
    setInvitePartnerOpen(false);
    setAddMemberOpen(false);
    setInviteToken(null);
    pendingDeepLinkRef.current = null;
    clearPendingInviteStorage();
    if (window.location.pathname.startsWith('/invite/')) {
      window.history.replaceState({}, '', '/');
    }
    resetGroupViewState();
    setGroupsReadyForUser(null);
    setGroups([]);
    setActiveGroupId(null);
    switchTab('ledger');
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
      bumpRefresh();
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
    source: 'ledger' | 'spending',
    action: (groupId: string) => Promise<void>,
    fallbackMsg: string,
  ) => {
    if (!activeGroupId || busyRecurringIdsRef.current.has(ruleId)) {
      return;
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
    }
    try {
      await action(targetGroupId);
      if (
        activeGroupIdRef.current !== targetGroupId ||
        switchSeqRef.current !== startSeq
      ) {
        return;
      }
      bumpRefresh();
    } catch (err) {
      if (
        activeGroupIdRef.current === targetGroupId &&
        switchSeqRef.current === startSeq
      ) {
        const msg = err instanceof Error ? err.message : fallbackMsg;
        const routeToSpending = source === 'spending' || tabRef.current === 'spending';
        if (routeToSpending) {
          setRecurringError(msg);
          if (err instanceof ApiError && err.status === 409) {
            preserveRecurringErrorRef.current = true;
            bumpRefresh();
          }
        } else {
          setLedgerError(msg);
          if (err instanceof ApiError && err.status === 409) {
            preserveLedgerErrorRef.current = true;
            bumpRefresh();
          }
        }
      }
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

  const handleConfirmRecurring = (rule: RecurringRuleDTO, amountCents: number) => {
    void runRecurringAction(
      rule.id,
      'ledger',
      async (gid) => {
        await api.confirmRecurring(gid, rule.id, {
          expected_run_date: rule.next_run_date,
          amount_cents: amountCents,
        });
      },
      'Failed to confirm recurring bill.',
    );
  };

  const handleSkipRecurring = (rule: RecurringRuleDTO) => {
    void runRecurringAction(
      rule.id,
      'ledger',
      async (gid) => {
        await api.skipRecurring(gid, rule.id, rule.next_run_date);
      },
      'Failed to skip recurring bill.',
    );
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
    bumpRefresh();
  };

  const handleTabKeyDown = (e: KeyboardEvent<HTMLDivElement>) => {
    const order: ActiveTab[] = ['ledger', 'spending', 'activity', 'import'];
    const refs: Record<ActiveTab, RefObject<HTMLButtonElement | null>> = {
      ledger: ledgerTabRef,
      spending: spendingTabRef,
      activity: activityTabRef,
      import: importTabRef,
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
    return (
      <main className="auth-shell">
        <article className="card auth-card">
          <div className="brand-link">
            <img className="brand-mark" src="/icon.svg" alt="" width={32} height={32} />
            <div>
              <h1 className="brand-title">SplitLedger</h1>
              <p className="brand-subtitle">
                Couple-first shared expense ledger with per-user settlement lines.
              </p>
            </div>
          </div>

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
                    <span>
                      <strong>{u.name}</strong>{' '}
                      <span className="muted" style={{ fontWeight: 400 }}>
                        {u.email}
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
                if (inviteToken) {
                  try {
                    window.sessionStorage.setItem(PENDING_INVITE_KEY, `/invite/${inviteToken}`);
                  } catch {
                    // Ignore storage access errors.
                  }
                }
              }}
            >
              Sign in with Google
            </a>
          )}
        </article>
      </main>
    );
  }

  const user = auth.user;

  if (inviteToken) {
    return (
      <InviteAcceptView
        token={inviteToken}
        userName={user.name}
        onJoined={(joinedGroup) => {
          clearPendingInviteStorage();
          switchSeqRef.current += 1;
          resetGroupViewState();
          setGroupDetail(joinedGroup);
          setGroups((prev) =>
            prev.some((g) => g.id === joinedGroup.id) ? prev : [...prev, joinedGroup],
          );
          setActiveGroupId(joinedGroup.id);
          setGroupsReadyForUser(user.id);
          setInviteToken(null);
          window.history.replaceState({}, '', '/');
          switchTab('ledger');
          bumpRefresh();
        }}
        onGoHome={() => {
          clearPendingInviteStorage();
          setInviteToken(null);
          window.history.replaceState({}, '', '/');
        }}
        onLogout={() => {
          void handleLogout();
        }}
      />
    );
  }

  return (
    <div className="app-container">
      <header className="top-header">
        <div className="brand-link">
          <img className="brand-mark" src="/icon.svg" alt="" width={32} height={32} />
          <div>
            <h1 className="brand-title">SplitLedger</h1>
            <p className="brand-subtitle">
              Shared expenses &amp; personal settlement lines
            </p>
          </div>
        </div>
        <div className="header-actions">
          <button
            type="button"
            className="btn btn-sm"
            onClick={() => setNewGroupOpen(true)}
          >
            + Group
          </button>
          <button
            type="button"
            className="btn btn-sm"
            onClick={() => setProfileOpen(true)}
          >
            {user.name}
            {user.venmo_handle ? ` (@${user.venmo_handle})` : ''}
          </button>
        </div>
      </header>

      <nav className="switcher-bar" aria-label="Groups and active user">
        <div className="group-pills" role="group" aria-label="Groups">
          {groups.map((g) => (
            <button
              key={g.id}
              type="button"
              className="chip"
              aria-pressed={g.id === activeGroupId}
              onClick={() => handleSelectGroup(g.id)}
            >
              {g.icon ? `${g.icon} ` : ''}
              {g.name}
            </button>
          ))}
        </div>

        {visibleDevUsers.length > 0 && (
          <div className="viewer-pills" role="group" aria-label="Switch demo user">
            <span className="viewer-label">Signed in as:</span>
            {visibleDevUsers.map((u) => (
              <button
                key={u.id}
                type="button"
                className="viewer-pill"
                aria-pressed={u.id === user.id}
                onClick={() => handleDevSwitch(u.id)}
              >
                {u.name}
                {u.id === user.id ? ' (You)' : ''}
              </button>
            ))}
          </div>
        )}
      </nav>

      {authError && (
        <div className="alert alert-danger" role="alert">
          {authError}
        </div>
      )}
      {ledgerError && tab === 'ledger' && !selectedExpenseId && (
        <div className="alert alert-danger" role="alert">
          {ledgerError}
        </div>
      )}

      <main className="stack-md">
        {!activeGroupId ? (
          <section className="card stack-sm" style={{ textAlign: 'center', padding: '2rem 1rem' }}>
            <p className="muted" style={{ margin: 0 }}>
              You aren&apos;t in any groups yet. Create your first group to start tracking shared expenses.
            </p>
            <div>
              <button
                type="button"
                className="btn btn-primary"
                onClick={() => setNewGroupOpen(true)}
              >
                + Create Group
              </button>
            </div>
          </section>
        ) : selectedExpenseId && syncedGroup ? (
          <ItemDetailView
            groupId={syncedGroup.id}
            expenseId={selectedExpenseId}
            members={syncedGroup.members}
            currentUserId={user.id}
            currentUserName={user.name}
            onBack={() => setSelectedExpenseId(null)}
            onMutated={bumpRefresh}
          />
        ) : (
          <>
            {syncedGroup && syncedLedger && (
              <BalanceCard
                group={syncedGroup}
                ledger={syncedLedger}
                currentUserId={user.id}
                onAddExpense={() => setAddExpenseOpen(true)}
                onScanReceipt={() => setScanReceiptOpen(true)}
                onSettleUp={() => setSettleUpOpen(true)}
                onOpenDefaultSplit={() => setDefaultSplitOpen(true)}
                onInvitePartner={() => setInvitePartnerOpen(true)}
                onOpenActivity={() => switchTab('activity')}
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
            </div>

            {tab === 'ledger' ? (
              <div id="panel-ledger" role="tabpanel" aria-labelledby="tab-ledger">
                {syncedGroup && syncedLedger ? (
                  <LedgerFeed
                    ledger={syncedLedger}
                    members={syncedGroup.members}
                    currentUserId={user.id}
                    searchQuery={searchQuery}
                    onSearchChange={setSearchQuery}
                    activeTag={activeTag}
                    onTagChange={setActiveTag}
                    availableTags={knownTags}
                    showSettled={showSettled}
                    settledLoading={settledLoading}
                    onToggleSettled={() => setShowSettled((prev) => !prev)}
                    onOpenExpense={(id) => setSelectedExpenseId(id)}
                    onToggleReaction={handleToggleFeedReaction}
                    onConfirmRefund={handleConfirmFeedRefund}
                    confirmingRefundIds={confirmingRefundIds}
                    onConfirmRecurring={handleConfirmRecurring}
                    onSkipRecurring={handleSkipRecurring}
                    onStopRecurring={(rule) =>
                      setStopConfirmTarget({ rule, source: 'ledger' })
                    }
                    busyRecurringIds={busyRecurringIds}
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
                  groupId={activeGroupId}
                  month={spendingMonth}
                  onChangeMonth={setSpendingMonth}
                  summary={
                    spending &&
                    spending.group_id === activeGroupId &&
                    spending.month === spendingMonth
                      ? spending
                      : null
                  }
                  loading={spendingLoading}
                  error={spendingError}
                  recurringRules={syncedRecurringRules}
                  recurringLoading={recurringLoading}
                  recurringError={recurringError}
                  onStopRecurring={(rule) =>
                    setStopConfirmTarget({ rule, source: 'spending' })
                  }
                  busyRecurringIds={busyRecurringIds}
                />
              </div>
            ) : tab === 'activity' ? (
              <div id="panel-activity" role="tabpanel" aria-labelledby="tab-activity">
                <ActivityView
                  key={`${activeGroupId ?? ''}:${user.id}`}
                  activities={activities}
                  loading={activityLoading}
                  error={activityError}
                  members={syncedGroup?.members ?? []}
                  openSettlements={syncedLedger?.open_settlements ?? []}
                  checkpoints={syncedLedger?.checkpoints ?? []}
                  onRestore={handleRestoreActivity}
                  onOpenExpense={(id) => setSelectedExpenseId(id)}
                  onViewLedger={() => switchTab('ledger')}
                  onViewSpendingRecurring={handleViewSpendingRecurring}
                />
              </div>
            ) : (
              <div id="panel-import" role="tabpanel" aria-labelledby="tab-import">
                {syncedGroup ? (
                  <ImportView
                    key={`${syncedGroup.id}:${user.id}`}
                    group={syncedGroup}
                    currentUserId={user.id}
                    drafts={syncedImportDrafts}
                    draftsLoading={importDraftsLoading}
                    draftsError={importDraftsError}
                    onDraftsChanged={bumpImportDrafts}
                    onCommitted={bumpRefresh}
                    onViewLedger={() => switchTab('ledger')}
                  />
                ) : (
                  <div className="card">
                    <p className="muted" style={{ margin: 0 }}>
                      Loading group details…
                    </p>
                  </div>
                )}
              </div>
            )}
          </>
        )}
      </main>

      {syncedGroup && (
        <>
          <AddExpenseDialog
            open={addExpenseOpen}
            onClose={() => setAddExpenseOpen(false)}
            group={syncedGroup}
            currentUserId={user.id}
            onCreated={() => {
              setAddExpenseOpen(false);
              bumpRefresh();
            }}
          />

          <ScanReceiptDialog
            open={scanReceiptOpen}
            onClose={() => setScanReceiptOpen(false)}
            group={syncedGroup}
            currentUserId={user.id}
            onCreated={() => {
              setScanReceiptOpen(false);
              bumpRefresh();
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
                bumpRefresh();
              }}
            />
          )}

          <DefaultSplitDialog
            open={defaultSplitOpen}
            onClose={() => setDefaultSplitOpen(false)}
            group={syncedGroup}
            onUpdated={(updated) => {
              setGroupDetail(updated);
              setDefaultSplitOpen(false);
              bumpRefresh();
            }}
            onOpenAddMember={() => {
              setDefaultSplitOpen(false);
              setAddMemberOpen(true);
            }}
          />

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
              setAddMemberOpen(false);
              bumpRefresh();
            }}
          />
        </>
      )}

      <ModalDialog
        open={stopConfirmTarget !== null}
        onClose={() => setStopConfirmTarget(null)}
        title="Stop repeating monthly bill?"
        subtitle={
          stopConfirmTarget
            ? `${stopConfirmTarget.rule.description} · Next due ${formatDateWithYear(stopConfirmTarget.rule.next_run_date)}`
            : undefined
        }
      >
        {stopConfirmTarget && (
          <div className="form-stack">
            <p style={{ margin: 0, fontSize: '0.9rem' }}>
              <strong>{stopConfirmTarget.rule.description}</strong> (
              {formatCents(stopConfirmTarget.rule.amount_cents)}/month) will no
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
                disabled={busyRecurringIds.has(stopConfirmTarget.rule.id)}
                onClick={handleConfirmStopRecurring}
              >
                Stop repeating
              </button>
            </div>
          </div>
        )}
      </ModalDialog>

      <CreateGroupDialog
        open={newGroupOpen}
        onClose={() => setNewGroupOpen(false)}
        devUsers={auth.devUsers}
        currentUserId={user.id}
        onCreated={(created) => {
          setNewGroupOpen(false);
          switchSeqRef.current += 1;
          resetGroupViewState();
          setGroupDetail(created);
          setGroups((prev) =>
            prev.some((g) => g.id === created.id) ? prev : [...prev, created],
          );
          setActiveGroupId(created.id);
          switchTab('ledger');
          bumpRefresh();
        }}
      />

      <ProfileSettingsDialog
        open={profileOpen}
        onClose={() => setProfileOpen(false)}
        user={user}
        onUpdated={(updated) => {
          setAuth((prev) =>
            prev.kind === 'signed_in' ? { ...prev, user: updated } : prev,
          );
          setProfileOpen(false);
          bumpRefresh();
        }}
        onLogout={handleLogout}
      />
    </div>
  );
}
