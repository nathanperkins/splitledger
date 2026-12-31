import {
  useEffect,
  useRef,
  type KeyboardEvent,
  type MutableRefObject,
  type ReactNode,
  type RefObject,
} from 'react';
import { createPortal } from 'react-dom';
import type { GroupSummaryDTO, UserDTO } from '../../api/client';
import { formatBadgeCount } from '../../lib/appBadge';
import { AppMenu } from '../ui/AppMenu';
import type { ActiveTab } from './shellHelpers';

interface AppTopBarProps {
  adminMaintenanceBanner: ReactNode;
  menuOpen: boolean;
  onToggleMenu: () => void;
  onCloseMenu: () => void;
  groups: GroupSummaryDTO[];
  activeGroupId: string | null;
  unreadByGroup?: Record<string, number>;
  onSelectGroup: (groupId: string) => void;
  onNewGroup: () => void;
  devUsers: UserDTO[];
  user: UserDTO;
  onDevSwitch: (userId: string) => void;
  onOpenProfile: () => void;
  mcpEnabled: boolean;
  onOpenConnectedApps: () => void;
  onLogout: () => void;
  isOffline: boolean;
  offlineSnapshotSavedAt: string | null;
  isBrowserOnline: boolean;
  offlineRetrying: boolean;
  onRetryOffline: () => void;
  shareIntakeBanner: string;
  onDismissShareBanner: () => void;
  authError: string;
  groupsError: string;
  ledgerError: string;
  showLedgerError: boolean;
}

export function AppTopBar({
  adminMaintenanceBanner,
  menuOpen,
  onToggleMenu,
  onCloseMenu,
  groups,
  activeGroupId,
  unreadByGroup,
  onSelectGroup,
  onNewGroup,
  devUsers,
  user,
  onDevSwitch,
  onOpenProfile,
  mcpEnabled,
  onOpenConnectedApps,
  onLogout,
  isOffline,
  offlineSnapshotSavedAt,
  isBrowserOnline,
  offlineRetrying,
  onRetryOffline,
  shareIntakeBanner,
  onDismissShareBanner,
  authError,
  groupsError,
  ledgerError,
  showLedgerError,
}: AppTopBarProps) {
  return (
    <>
      {adminMaintenanceBanner}
      <header className="top-header">
        <div className="brand-link">
          <img className="brand-mark" src="/icon.svg" alt="" width={32} height={32} />
          <h1 className="brand-title">SplitLedger</h1>
        </div>
        <AppMenu
          open={menuOpen}
          onToggle={onToggleMenu}
          onClose={onCloseMenu}
          groups={groups}
          activeGroupId={activeGroupId}
          unreadByGroup={unreadByGroup}
          onSelectGroup={onSelectGroup}
          onNewGroup={onNewGroup}
          devUsers={devUsers}
          user={user}
          onDevSwitch={onDevSwitch}
          onOpenProfile={onOpenProfile}
          mcpEnabled={mcpEnabled}
          onOpenConnectedApps={onOpenConnectedApps}
          onLogout={onLogout}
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
            onClick={onRetryOffline}
          >
            {offlineRetrying ? 'Retrying…' : 'Retry'}
          </button>
        </div>
      )}
      {shareIntakeBanner && (
        <div className="alert alert-warn flex-between" role="alert">
          <span>{shareIntakeBanner}</span>
          <button type="button" className="btn btn-sm btn-ghost" onClick={onDismissShareBanner}>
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
      {showLedgerError && ledgerError && (
        <div className="alert alert-danger" role="alert">
          {ledgerError}
        </div>
      )}
    </>
  );
}

interface AppTabBarProps {
  tab: ActiveTab;
  tabBarVisible: boolean;
  uncachedTabsDisabled: boolean;
  importDraftCount: number;
  unreadActivityCount?: number;
  pendingScrollToRecurringRef: MutableRefObject<boolean>;
  pendingScrollToBackupsRef: MutableRefObject<boolean>;
  onSwitchTab: (nextTab: ActiveTab) => void;
}

export function AppTabBar({
  tab,
  tabBarVisible,
  uncachedTabsDisabled,
  importDraftCount,
  unreadActivityCount = 0,
  pendingScrollToRecurringRef,
  pendingScrollToBackupsRef,
  onSwitchTab,
}: AppTabBarProps) {
  const ledgerTabRef = useRef<HTMLButtonElement>(null);
  const spendingTabRef = useRef<HTMLButtonElement>(null);
  const activityTabRef = useRef<HTMLButtonElement>(null);
  const importTabRef = useRef<HTMLButtonElement>(null);
  const recurringTabRef = useRef<HTMLButtonElement>(null);
  const settingsTabRef = useRef<HTMLButtonElement>(null);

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
  }, [tab, tabBarVisible, pendingScrollToRecurringRef, pendingScrollToBackupsRef]);

  const handleTabKeyDown = (e: KeyboardEvent<HTMLDivElement>) => {
    const order: ActiveTab[] = uncachedTabsDisabled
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
      const next = order[nextIdx];
      if (!next) {
        return;
      }
      e.preventDefault();
      onSwitchTab(next);
      refs[next].current?.focus();
    }
  };

  return (
    <div className="tab-bar" role="tablist" aria-label="Group views" onKeyDown={handleTabKeyDown}>
      <button
        ref={ledgerTabRef}
        id="tab-ledger"
        type="button"
        role="tab"
        className="tab-btn"
        aria-selected={tab === 'ledger'}
        aria-controls="panel-ledger"
        tabIndex={tab === 'ledger' ? 0 : -1}
        onClick={() => onSwitchTab('ledger')}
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
        onClick={() => onSwitchTab('spending')}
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
        onClick={() => onSwitchTab('activity')}
      >
        Activity
        {unreadActivityCount > 0 && (
          <>
            <span className="tab-count tab-count-notify tabular" aria-hidden="true">
              {formatBadgeCount(unreadActivityCount)}
            </span>
            <span className="visually-hidden">
              {' '}
              ({unreadActivityCount} unread{' '}
              {unreadActivityCount === 1 ? 'notification' : 'notifications'})
            </span>
          </>
        )}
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
        onClick={() => onSwitchTab('import')}
      >
        Import
        {importDraftCount > 0 && (
          <>
            <span className="tab-count tabular" aria-hidden="true">
              {importDraftCount}
            </span>
            <span className="visually-hidden">
              {' '}
              ({importDraftCount} private {importDraftCount === 1 ? 'draft' : 'drafts'})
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
        onClick={() => onSwitchTab('recurring')}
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
        onClick={() => onSwitchTab('settings')}
      >
        Settings
      </button>
    </div>
  );
}

interface LiveRefreshPillProps {
  visible: boolean;
  topOpenDialog: HTMLDialogElement | null;
  onRefresh: () => void;
  onDismiss: () => void;
}

export function LiveRefreshPill({
  visible,
  topOpenDialog,
  onRefresh,
  onDismiss,
}: LiveRefreshPillProps) {
  if (!visible) {
    return null;
  }
  const portalTarget = topOpenDialog?.isConnected && topOpenDialog.open ? topOpenDialog : null;
  const pill = (
    <div
      className={`live-refresh-pill${portalTarget ? ' live-refresh-pill-in-dialog' : ''}`}
      role="status"
      aria-live="polite"
    >
      <span className="live-refresh-pill-dot" aria-hidden="true" />
      <span className="live-refresh-pill-text">Ledger updated</span>
      <button type="button" className="live-refresh-pill-action" onClick={onRefresh}>
        Refresh
      </button>
      <button
        type="button"
        className="live-refresh-pill-dismiss"
        aria-label="Dismiss ledger update notice"
        onClick={onDismiss}
      >
        ×
      </button>
    </div>
  );
  return portalTarget ? createPortal(pill, portalTarget) : pill;
}
