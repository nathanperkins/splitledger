import { useEffect, useRef } from 'react';
import type { GroupSummaryDTO, UserDTO } from '../../api/client';
import { formatBadgeCount, otherGroupsUnreadTotal } from '../../lib/appBadge';
import { getAppBuildInfo } from '../../lib/buildInfo';
import { UserAvatar } from './UserAvatar';

const APP_BUILD_INFO = getAppBuildInfo();

interface AppMenuProps {
  open: boolean;
  onToggle: () => void;
  onClose: () => void;
  groups: GroupSummaryDTO[];
  activeGroupId: string | null;
  unreadByGroup?: Record<string, number>;
  onSelectGroup: (groupId: string) => void;
  onNewGroup: () => void;
  devUsers: UserDTO[];
  user: UserDTO;
  onDevSwitch: (userId: string) => void;
  onOpenProfile: () => void;
  mcpEnabled?: boolean;
  onOpenConnectedApps?: () => void;
  onLogout: () => void;
  offline?: boolean;
}

export function AppMenu({
  open,
  onToggle,
  onClose,
  groups,
  activeGroupId,
  unreadByGroup,
  onSelectGroup,
  onNewGroup,
  devUsers,
  user,
  onDevSwitch,
  onOpenProfile,
  mcpEnabled = false,
  onOpenConnectedApps,
  onLogout,
  offline = false,
}: AppMenuProps) {
  const containerRef = useRef<HTMLDivElement>(null);
  const triggerRef = useRef<HTMLButtonElement>(null);
  const otherUnread = unreadByGroup ? otherGroupsUnreadTotal(unreadByGroup, activeGroupId) : 0;

  useEffect(() => {
    if (!open) {
      return;
    }

    const handlePointerDown = (event: PointerEvent) => {
      const target = event.target;
      if (target instanceof Node && !containerRef.current?.contains(target)) {
        onClose();
      }
    };

    const handleKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape') {
        event.preventDefault();
        const shouldRestoreFocus = containerRef.current?.contains(document.activeElement);
        onClose();
        if (shouldRestoreFocus) {
          triggerRef.current?.focus();
        }
      }
    };

    document.addEventListener('pointerdown', handlePointerDown);
    document.addEventListener('keydown', handleKeyDown);
    return () => {
      document.removeEventListener('pointerdown', handlePointerDown);
      document.removeEventListener('keydown', handleKeyDown);
    };
  }, [open, onClose]);

  return (
    <div className="app-menu" ref={containerRef}>
      <button
        ref={triggerRef}
        type="button"
        className="app-menu-trigger"
        aria-label={
          otherUnread > 0
            ? `Open menu (${otherUnread} unread ${otherUnread === 1 ? 'notification' : 'notifications'} in other groups)`
            : 'Open menu'
        }
        aria-expanded={open}
        aria-controls="app-menu-panel"
        onClick={onToggle}
      >
        {open ? (
          <svg
            width={20}
            height={20}
            viewBox="0 0 24 24"
            fill="none"
            stroke="currentColor"
            strokeWidth={2}
            strokeLinecap="round"
            aria-hidden="true"
          >
            <line x1="6" y1="6" x2="18" y2="18" />
            <line x1="18" y1="6" x2="6" y2="18" />
          </svg>
        ) : (
          <svg
            width={20}
            height={20}
            viewBox="0 0 24 24"
            fill="none"
            stroke="currentColor"
            strokeWidth={2}
            strokeLinecap="round"
            aria-hidden="true"
          >
            <line x1="4" y1="6" x2="20" y2="6" />
            <line x1="4" y1="12" x2="20" y2="12" />
            <line x1="4" y1="18" x2="20" y2="18" />
          </svg>
        )}
        {!open && otherUnread > 0 && <span className="app-menu-unread-dot" aria-hidden="true" />}
      </button>

      {open && (
        <nav id="app-menu-panel" className="app-menu-panel" aria-label="App menu">
          {groups.length > 0 && (
            <div className="app-menu-section">
              <div className="app-menu-section-label">Groups</div>
              <div className="app-menu-list" role="group" aria-label="Groups">
                {groups.map((g) => {
                  const isActive = g.id === activeGroupId;
                  const groupUnread = unreadByGroup?.[g.id] ?? 0;
                  return (
                    <button
                      key={g.id}
                      type="button"
                      className="app-menu-item"
                      aria-current={isActive ? 'true' : undefined}
                      disabled={offline && !isActive}
                      title={offline && !isActive ? 'Requires an internet connection' : undefined}
                      onClick={() => {
                        onClose();
                        onSelectGroup(g.id);
                      }}
                    >
                      {g.icon ? (
                        <>
                          <span className="app-menu-item-icon">{g.icon}</span>{' '}
                        </>
                      ) : null}
                      <span className="app-menu-item-label">{g.name}</span>
                      {groupUnread > 0 && (
                        <>
                          <span className="tab-count tab-count-notify tabular" aria-hidden="true">
                            {formatBadgeCount(groupUnread)}
                          </span>
                          <span className="visually-hidden">
                            {' '}
                            ({groupUnread} unread{' '}
                            {groupUnread === 1 ? 'notification' : 'notifications'})
                          </span>
                        </>
                      )}
                      {isActive && (
                        <span className="app-menu-item-check" aria-hidden="true">
                          ✓
                        </span>
                      )}
                    </button>
                  );
                })}
              </div>
            </div>
          )}

          <button
            type="button"
            className="app-menu-item app-menu-item-action"
            disabled={offline}
            title={offline ? 'Requires an internet connection' : undefined}
            onClick={() => {
              onClose();
              onNewGroup();
            }}
          >
            <span className="app-menu-item-label">+ New Group</span>
          </button>

          {devUsers.length > 0 && (
            <>
              <hr className="app-menu-divider" aria-hidden="true" />
              <div className="app-menu-section">
                <div className="app-menu-section-label">Switch demo user</div>
                <div className="app-menu-list" role="group" aria-label="Switch demo user">
                  {devUsers.map((u) => {
                    const isCurrent = u.id === user.id;
                    return (
                      <button
                        key={u.id}
                        type="button"
                        className="app-menu-item"
                        aria-pressed={isCurrent}
                        disabled={offline}
                        title={offline ? 'Requires an internet connection' : undefined}
                        onClick={() => {
                          onClose();
                          onDevSwitch(u.id);
                        }}
                      >
                        <UserAvatar user={u} size="sm" />
                        <span className="app-menu-item-label">
                          {u.name}
                          {isCurrent ? ' (You)' : ''}
                        </span>
                        {isCurrent && (
                          <span className="app-menu-item-check" aria-hidden="true">
                            ✓
                          </span>
                        )}
                      </button>
                    );
                  })}
                </div>
              </div>
            </>
          )}

          <hr className="app-menu-divider" aria-hidden="true" />

          <div className="app-menu-section">
            <button
              type="button"
              className="app-menu-item app-menu-profile-btn"
              disabled={offline}
              title={offline ? 'Requires an internet connection' : undefined}
              onClick={() => {
                onClose();
                onOpenProfile();
              }}
            >
              <UserAvatar user={user} size="sm" />
              <span className="app-menu-profile-text">
                <span className="app-menu-item-label">{user.name}</span>
                <span className="app-menu-item-sub" aria-hidden="true">
                  Profile &amp; avatar
                </span>
              </span>
            </button>

            {mcpEnabled && onOpenConnectedApps && (
              <button
                type="button"
                className="app-menu-item"
                disabled={offline}
                title={offline ? 'Requires an internet connection' : undefined}
                onClick={() => {
                  onClose();
                  onOpenConnectedApps();
                }}
              >
                <span className="app-menu-item-icon" aria-hidden="true">
                  <svg
                    width={16}
                    height={16}
                    viewBox="0 0 24 24"
                    fill="none"
                    stroke="currentColor"
                    strokeWidth={2}
                    strokeLinecap="round"
                    strokeLinejoin="round"
                  >
                    <path d="M10 13a5 5 0 0 0 7.54.54l3-3a5 5 0 0 0-7.07-7.07l-1.72 1.71" />
                    <path d="M14 11a5 5 0 0 0-7.54-.54l-3 3a5 5 0 0 0 7.07 7.07l1.71-1.71" />
                  </svg>
                </span>
                <span className="app-menu-item-label">Connected AI Apps</span>
              </button>
            )}

            <button
              type="button"
              className="app-menu-item app-menu-item-danger"
              onClick={() => {
                onClose();
                onLogout();
              }}
            >
              <span className="app-menu-item-label">Sign Out</span>
            </button>
          </div>

          <hr className="app-menu-divider" aria-hidden="true" />
          <div className="app-menu-footer" data-testid="app-build-info">
            <span className="app-menu-footer-label">Version</span>
            <code className="app-menu-footer-value">{APP_BUILD_INFO.label}</code>
          </div>
        </nav>
      )}
    </div>
  );
}
