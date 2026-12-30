import type { MutableRefObject } from 'react';
import type { ActivityLogDTO, GroupDetailDTO, UserDTO } from '../../api/client';
import {
  buildRoutePath,
  clearPendingRoute,
  consumePendingRoute,
  isAppHistoryState,
  makeHistoryState,
  parseLocation,
  readHistoryBackRuleId,
  readHistoryBackTo,
  readHistoryDepth,
  type AppRoute,
  type AppTab,
  type ExpenseBackOrigin,
} from '../../lib/router';

export type AuthState =
  | { kind: 'loading' }
  | { kind: 'signed_out'; devUsers: UserDTO[]; devAuthEnabled: boolean }
  | { kind: 'signed_in'; user: UserDTO; devUsers: UserDTO[]; devAuthEnabled: boolean };

export type ActiveTab = AppTab;

export interface NavigateOptions {
  replace?: boolean;
  backTo?: ExpenseBackOrigin;
  backCheckpointId?: string;
  backRuleId?: string;
  backExpenseId?: string;
}

export type NavigateFn = (route: AppRoute, options?: NavigateOptions) => void;

export function performNavigate(
  route: AppRoute,
  navDepthRef: MutableRefObject<number>,
  options?: NavigateOptions,
): void {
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
}

export function readInitialRoute(): AppRoute {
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

export function extractRefundIdFromAudit(activity: ActivityLogDTO): string | null {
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

export function computeBackLabel(state: unknown, fallbackLabel = 'Back to Ledger'): string {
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

export function getExpenseBackLabel(origin: ExpenseBackOrigin): string {
  return origin === 'spending'
    ? 'Back to Spending'
    : origin === 'activity'
      ? 'Back to Activity'
      : origin === 'settlement'
        ? 'Back to Settlement'
        : origin === 'recurring'
          ? 'Back to Recurring Bill'
          : origin === 'settings'
            ? 'Back to Settings'
            : 'Back to Ledger';
}

export function getRecurringBackLabel(origin: ExpenseBackOrigin): string {
  return origin === 'activity'
    ? 'Back to Activity'
    : origin === 'recurring'
      ? 'Back to Recurring'
      : origin === 'settings'
        ? 'Back to Settings'
        : origin === 'expense'
          ? 'Back to Expense'
          : 'Back to Ledger';
}

export function getShareErrorMessage(shareError: string): string {
  return shareError === 'too_large'
    ? 'Shared files exceeded the 14 MiB total upload limit.'
    : shareError === 'too_many'
      ? 'You can share at most 10 receipt files at once.'
      : shareError === 'unsupported'
        ? 'Only JPEG, PNG, WebP, and PDF receipt files are supported.'
        : shareError === 'empty'
          ? 'No supported receipt photo or PDF was found in the share.'
          : 'Could not read the shared receipt. Please try sharing again.';
}

export function patchGroupMemberFromUser(
  prev: GroupDetailDTO | null,
  updated: UserDTO,
): GroupDetailDTO | null {
  if (!prev) {
    return prev;
  }
  return {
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
  };
}

const TAB_TITLES: Record<ActiveTab, string> = {
  ledger: 'Ledger',
  spending: 'Spending',
  activity: 'Activity',
  import: 'Import',
  recurring: 'Recurring',
  settings: 'Settings',
};

export function computeDocumentTitle(params: {
  signedIn: boolean;
  inviteToken: string | null;
  activeGroupId: string | null;
  groupName: string | null;
  selectedExpenseId: string | null;
  selectedCheckpointId: string | null;
  settlementLabel: string;
  selectedRecurringRuleId: string | null;
  recurringRuleTitle: string;
  tab: ActiveTab;
}): string {
  if (!params.signedIn || params.inviteToken) {
    return params.inviteToken ? 'Group Invite · SplitLedger' : 'SplitLedger';
  }
  if (!params.activeGroupId) {
    return 'SplitLedger';
  }
  const viewLabel = params.selectedExpenseId
    ? 'Expense'
    : params.selectedCheckpointId
      ? params.settlementLabel
        ? `Settlement ${params.settlementLabel}`
        : 'Settlement'
      : params.selectedRecurringRuleId
        ? params.recurringRuleTitle
          ? `${params.recurringRuleTitle} (Recurring)`
          : 'Recurring Bill'
        : TAB_TITLES[params.tab];
  return params.groupName
    ? `${viewLabel} · ${params.groupName} · SplitLedger`
    : `${viewLabel} · SplitLedger`;
}

