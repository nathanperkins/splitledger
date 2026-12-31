export interface AppBadgeNavigator {
  setAppBadge?: (contents?: number) => Promise<void>;
  clearAppBadge?: () => Promise<void>;
}

export interface NotificationBadgeState {
  inSessionByGroup: Record<string, number>;
  liveByGroup: Record<string, number>;
}

export interface DisplayUnreadSummary {
  byGroup: Record<string, number>;
  total: number;
}

export const EMPTY_NOTIFICATION_BADGE_STATE: NotificationBadgeState = {
  inSessionByGroup: {},
  liveByGroup: {},
};

function defaultNavigator(): AppBadgeNavigator | null {
  if (typeof navigator === 'undefined') {
    return null;
  }
  return navigator as AppBadgeNavigator;
}

export function isAppBadgeSupported(nav: AppBadgeNavigator | null = defaultNavigator()): boolean {
  return Boolean(
    nav && typeof nav.setAppBadge === 'function' && typeof nav.clearAppBadge === 'function',
  );
}

export function syncAppBadge(
  count: number,
  nav: AppBadgeNavigator | null = defaultNavigator(),
): Promise<boolean> {
  if (!nav) {
    return Promise.resolve(false);
  }
  const normalized = Number.isFinite(count) ? Math.max(0, Math.floor(count)) : 0;
  if (normalized <= 0) {
    return clearAppBadge(nav);
  }
  if (typeof nav.setAppBadge !== 'function') {
    return Promise.resolve(false);
  }
  try {
    return Promise.resolve(nav.setAppBadge(normalized))
      .then(() => true)
      .catch(() => false);
  } catch {
    return Promise.resolve(false);
  }
}

export function clearAppBadge(
  nav: AppBadgeNavigator | null = defaultNavigator(),
): Promise<boolean> {
  if (!nav || typeof nav.clearAppBadge !== 'function') {
    return Promise.resolve(false);
  }
  try {
    return Promise.resolve(nav.clearAppBadge())
      .then(() => true)
      .catch(() => false);
  } catch {
    return Promise.resolve(false);
  }
}

export function formatBadgeCount(count: number): string {
  if (!Number.isFinite(count) || count <= 0) {
    return '';
  }
  const n = Math.floor(count);
  return n > 99 ? '99+' : String(n);
}

function normalizeCountsMap(
  raw: Record<string, number> | undefined | null,
): Record<string, number> {
  if (!raw || typeof raw !== 'object') {
    return {};
  }
  const out: Record<string, number> = {};
  for (const [groupId, value] of Object.entries(raw)) {
    if (!groupId || !Number.isFinite(value)) {
      continue;
    }
    const count = Math.floor(value);
    if (count > 0) {
      out[groupId] = count;
    }
  }
  return out;
}

/**
 * Merges server-cleared unread counts into the in-session Activity badge map
 * (except skipGroupId, e.g. when the user is already viewing that group's Activity tab)
 * and clears liveByGroup so opening/focusing never double-counts or flashes away badges.
 */
export function mergeClearedIntoSession(
  inSessionByGroup: Record<string, number>,
  clearedByGroup: Record<string, number> | undefined | null,
  skipGroupId?: string | null,
): NotificationBadgeState {
  const nextSession = normalizeCountsMap(inSessionByGroup);
  const cleared = normalizeCountsMap(clearedByGroup);
  for (const [groupId, count] of Object.entries(cleared)) {
    if (skipGroupId && groupId === skipGroupId) {
      continue;
    }
    nextSession[groupId] = (nextSession[groupId] ?? 0) + count;
  }
  if (skipGroupId) {
    delete nextSession[skipGroupId];
  }
  return {
    inSessionByGroup: nextSession,
    liveByGroup: {},
  };
}

/**
 * Zeros unread counts for a single group in both in-session and live maps.
 */
export function clearGroupSessionUnread(
  state: NotificationBadgeState,
  groupId: string,
): NotificationBadgeState {
  if (!groupId) {
    return state;
  }
  const hasSession = Object.prototype.hasOwnProperty.call(state.inSessionByGroup, groupId);
  const hasLive = Object.prototype.hasOwnProperty.call(state.liveByGroup, groupId);
  if (!hasSession && !hasLive) {
    return state;
  }
  const nextSession = { ...state.inSessionByGroup };
  const nextLive = { ...state.liveByGroup };
  delete nextSession[groupId];
  delete nextLive[groupId];
  return {
    inSessionByGroup: nextSession,
    liveByGroup: nextLive,
  };
}

/**
 * Sums in-session and live unread counts per group for UI display.
 */
export function computeDisplayUnreadByGroup(state: NotificationBadgeState): DisplayUnreadSummary {
  const byGroup: Record<string, number> = {};
  for (const [groupId, count] of Object.entries(state.inSessionByGroup)) {
    if (Number.isFinite(count) && count > 0) {
      byGroup[groupId] = (byGroup[groupId] ?? 0) + Math.floor(count);
    }
  }
  for (const [groupId, count] of Object.entries(state.liveByGroup)) {
    if (Number.isFinite(count) && count > 0) {
      byGroup[groupId] = (byGroup[groupId] ?? 0) + Math.floor(count);
    }
  }
  let total = 0;
  for (const count of Object.values(byGroup)) {
    total += count;
  }
  return { byGroup, total };
}

export function otherGroupsUnreadTotal(
  byGroup: Record<string, number>,
  activeGroupId: string | null | undefined,
): number {
  let total = 0;
  for (const [groupId, count] of Object.entries(byGroup)) {
    if (activeGroupId && groupId === activeGroupId) {
      continue;
    }
    if (Number.isFinite(count) && count > 0) {
      total += Math.floor(count);
    }
  }
  return total;
}

export function normalizeServerUnreadMap(
  raw: Record<string, number> | undefined | null,
): Record<string, number> {
  return normalizeCountsMap(raw);
}
