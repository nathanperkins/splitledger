export const SSE_BACKOFF_BASE_MS = 1000;
export const SSE_BACKOFF_MAX_MS = 30_000;
export const REVALIDATE_MIN_INTERVAL_MS = 2500;
export const LOCAL_MUTATION_ECHO_SUPPRESS_MS = 2000;
export const PUSH_REFRESH_MESSAGE_TYPE = 'splitledger:push-refresh';
export const DIALOG_STATE_EVENT_NAME = 'splitledger:dialog-state';

export interface EventStreamEligibility {
  authenticated: boolean;
  authLost?: boolean;
  groupId: string | null;
  online: boolean;
  visible: boolean;
  maintenanceBlocked: boolean;
  offlineSnapshotActive: boolean;
}

export interface SSEGroupEventPayload {
  group_id: string;
  revision: number;
  epoch?: string;
}

export interface SSETrackedState {
  groupId: string;
  rev: number | null;
  epoch: string | null;
}

export interface PushRefreshMessage {
  type: typeof PUSH_REFRESH_MESSAGE_TYPE;
  url?: string;
  tag?: string;
  groupId?: string;
  badgeCount?: number;
}

/**
 * Computes exponential reconnect delay (1s -> 2s -> 4s -> ... capped at 30s)
 * with optional bounded jitter (+/-20%, never exceeding maxMs).
 */
export function computeReconnectDelayMs(
  attempt: number,
  baseMs: number = SSE_BACKOFF_BASE_MS,
  maxMs: number = SSE_BACKOFF_MAX_MS,
  rand?: () => number,
): number {
  const safeBase = Number.isFinite(baseMs) && baseMs > 0 ? baseMs : SSE_BACKOFF_BASE_MS;
  const safeMax =
    Number.isFinite(maxMs) && maxMs >= safeBase ? maxMs : Math.max(safeBase, SSE_BACKOFF_MAX_MS);
  const safeAttempt = Number.isFinite(attempt) && attempt > 0 ? Math.floor(attempt) : 0;
  const delay = Math.min(safeMax, safeBase * Math.pow(2, Math.min(safeAttempt, 30)));
  if (typeof rand !== 'function') {
    return delay;
  }
  const r = rand();
  const clamped = Number.isFinite(r) ? Math.min(1, Math.max(0, r)) : 0.5;
  const jitterFactor = 0.8 + clamped * 0.4;
  return Math.min(safeMax, Math.max(0, Math.round(delay * jitterFactor)));
}

/**
 * Determines whether the client should maintain an active SSE stream.
 * Streams are paused while hidden, offline, signed out, after 401 auth loss,
 * blocked by maintenance, or displaying an offline snapshot.
 */
export function shouldMaintainEventStream(state: EventStreamEligibility): boolean {
  return (
    state.authenticated &&
    !state.authLost &&
    Boolean(state.groupId && state.groupId.trim()) &&
    state.online &&
    state.visible &&
    !state.maintenanceBlocked &&
    !state.offlineSnapshotActive
  );
}

/**
 * Builds the group SSE stream URL, passing optional numeric catch-up revision
 * and boot epoch so restarts trigger catch-up even when revision counters match.
 */
export function buildGroupEventsURL(
  groupId: string,
  sinceRevision: number | null | undefined,
  sinceEpoch?: string | null | undefined,
): string {
  const base = `/api/groups/${encodeURIComponent(groupId)}/events`;
  const params = new URLSearchParams();
  if (typeof sinceRevision === 'number' && Number.isInteger(sinceRevision) && sinceRevision >= 0) {
    params.set('since', String(sinceRevision));
  }
  if (typeof sinceEpoch === 'string' && sinceEpoch.trim()) {
    params.set('epoch', sinceEpoch.trim());
  }
  const query = params.toString();
  return query ? `${base}?${query}` : base;
}

/**
 * Returns true when an incoming SSE `ready` event indicates the client missed
 * updates while disconnected or the server restarted (different boot epoch).
 */
export function didSSEStateAdvance(
  tracked: SSETrackedState,
  incoming: SSEGroupEventPayload,
): boolean {
  if (tracked.groupId !== incoming.group_id) {
    return false;
  }
  if (tracked.epoch && incoming.epoch && tracked.epoch !== incoming.epoch) {
    return true;
  }
  return tracked.rev !== null && incoming.revision !== tracked.rev;
}

/**
 * Safely parses an SSE `ready` or `update` payload emitted by GET /api/groups/{groupId}/events.
 */
export function parseSSEGroupEvent(rawData: string): SSEGroupEventPayload | null {
  if (typeof rawData !== 'string' || !rawData.trim()) {
    return null;
  }
  try {
    const parsed: unknown = JSON.parse(rawData);
    if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
      return null;
    }
    const rec = parsed as Record<string, unknown>;
    const groupId = typeof rec.group_id === 'string' ? rec.group_id.trim() : '';
    const revision = rec.revision;
    if (!groupId || typeof revision !== 'number' || !Number.isInteger(revision) || revision < 0) {
      return null;
    }
    const epoch = typeof rec.epoch === 'string' && rec.epoch.trim() ? rec.epoch.trim() : undefined;
    return epoch ? { group_id: groupId, revision, epoch } : { group_id: groupId, revision };
  } catch {
    return null;
  }
}

function isValidGroupIdSegment(id: string): boolean {
  if (!id || id === '.' || id === '..') {
    return false;
  }
  return !id.includes('/') && !id.includes('\\');
}

/**
 * Extracts a groupId from a safe relative `/groups/{groupId}/...` URL path.
 */
export function extractGroupIdFromRouteURL(rawUrl: string | undefined): string | undefined {
  if (typeof rawUrl !== 'string') {
    return undefined;
  }
  const trimmed = rawUrl.trim();
  if (!trimmed.startsWith('/') || trimmed.startsWith('//') || trimmed.includes('\\')) {
    return undefined;
  }
  const match = /^\/groups\/([^/?#]+)/.exec(trimmed);
  if (!match || !match[1]) {
    return undefined;
  }
  try {
    const decoded = decodeURIComponent(match[1]).trim();
    return isValidGroupIdSegment(decoded) ? decoded : undefined;
  } catch {
    return undefined;
  }
}

/**
 * Validates a postMessage payload relayed by the service worker when a push arrives.
 */
export function parsePushRefreshMessage(data: unknown): PushRefreshMessage | null {
  if (!data || typeof data !== 'object' || Array.isArray(data)) {
    return null;
  }
  const rec = data as Record<string, unknown>;
  if (rec.type !== PUSH_REFRESH_MESSAGE_TYPE) {
    return null;
  }
  const url = typeof rec.url === 'string' && rec.url.trim() ? rec.url.trim() : undefined;
  const tag = typeof rec.tag === 'string' && rec.tag.trim() ? rec.tag.trim() : undefined;
  const explicitRaw =
    typeof rec.groupId === 'string' && rec.groupId.trim() ? rec.groupId.trim() : undefined;
  const explicitGroupId =
    explicitRaw && isValidGroupIdSegment(explicitRaw) ? explicitRaw : undefined;
  const groupId = explicitGroupId ?? extractGroupIdFromRouteURL(url);
  const badgeCount =
    typeof rec.badgeCount === 'number' && Number.isInteger(rec.badgeCount) && rec.badgeCount >= 0
      ? rec.badgeCount
      : undefined;
  return {
    type: PUSH_REFRESH_MESSAGE_TYPE,
    ...(url ? { url } : {}),
    ...(tag ? { tag } : {}),
    ...(groupId ? { groupId } : {}),
    ...(badgeCount !== undefined ? { badgeCount } : {}),
  };
}

/**
 * Throttles focus/visibility revalidation calls to avoid duplicate fetches.
 */
export function createRevalidationThrottle(minIntervalMs: number = REVALIDATE_MIN_INTERVAL_MS) {
  const safeMin =
    Number.isFinite(minIntervalMs) && minIntervalMs >= 0
      ? minIntervalMs
      : REVALIDATE_MIN_INTERVAL_MS;
  let lastRunMs: number | null = null;
  return {
    shouldRun(nowMs: number): boolean {
      if (!Number.isFinite(nowMs)) {
        return false;
      }
      if (lastRunMs !== null && nowMs - lastRunMs < safeMin) {
        return false;
      }
      lastRunMs = nowMs;
      return true;
    },
    markRun(nowMs: number): void {
      if (Number.isFinite(nowMs)) {
        lastRunMs = nowMs;
      }
    },
    reset(): void {
      lastRunMs = null;
    },
  };
}

/**
 * Returns true when an open dialog, active inline editor, or active bulk selection
 * should defer automatic live refreshes so forms, input, and selections remain undisturbed.
 */
export function shouldDeferLiveRefresh(
  hasOpenDialog: boolean,
  hasActiveInlineEdit: boolean,
  hasActiveBulkSelection = false,
): boolean {
  return hasOpenDialog || hasActiveInlineEdit || hasActiveBulkSelection;
}

/**
 * Returns true when deferred updates should automatically apply after
 * all dialogs, inline editors, and bulk selection modes close.
 */
export function shouldFlushPendingRefresh(
  hasPendingUpdate: boolean,
  hasOpenDialog: boolean,
  hasActiveInlineEdit: boolean,
  hasActiveBulkSelection = false,
): boolean {
  return (
    hasPendingUpdate &&
    !shouldDeferLiveRefresh(hasOpenDialog, hasActiveInlineEdit, hasActiveBulkSelection)
  );
}

/**
 * Returns true when focus/visibility events may run a speculative silent
 * revalidation. Deferred while dialogs, inline edits, or bulk selection are active
 * so refocusing the window (e.g. closing a file picker or switching apps) never raises a
 * false-positive update pill or collapses paginated selections; SSE catch-up (`?since=&epoch=`)
 * and Web Push still surface genuine server updates.
 */
export function shouldTriggerFocusRevalidation(
  hasOpenDialog: boolean,
  hasActiveInlineEdit: boolean,
  hasActiveBulkSelection = false,
): boolean {
  return !shouldDeferLiveRefresh(hasOpenDialog, hasActiveInlineEdit, hasActiveBulkSelection);
}
