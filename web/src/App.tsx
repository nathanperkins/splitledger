import { useCallback, useEffect, useMemo, useRef, useState, type KeyboardEvent } from 'react';
import {
  api,
  type ActivityLogDTO,
  type GroupDetailDTO,
  type GroupSummaryDTO,
  type LedgerResponse,
  type UserDTO,
} from './api/client';
import { ActivityView } from './components/ActivityView';
import { AddExpenseDialog } from './components/AddExpenseDialog';
import { BalanceCard } from './components/BalanceCard';
import {
  AddMemberDialog,
  CreateGroupDialog,
  DefaultSplitDialog,
  ProfileSettingsDialog,
} from './components/GroupDialogs';
import { ItemDetailView } from './components/ItemDetailView';
import { LedgerFeed } from './components/LedgerFeed';
import { SettleUpDialog } from './components/SettleUpDialog';

type AuthState =
  | { kind: 'loading' }
  | { kind: 'signed_out'; devUsers: UserDTO[]; devAuthEnabled: boolean }
  | { kind: 'signed_in'; user: UserDTO; devUsers: UserDTO[]; devAuthEnabled: boolean };

type ActiveTab = 'ledger' | 'activity';

export function App() {
  const [auth, setAuth] = useState<AuthState>({ kind: 'loading' });
  const [authError, setAuthError] = useState('');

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

  const [activities, setActivities] = useState<ActivityLogDTO[]>([]);
  const [activityLoading, setActivityLoading] = useState(false);
  const [activityError, setActivityError] = useState('');

  const [addExpenseOpen, setAddExpenseOpen] = useState(false);
  const [settleUpOpen, setSettleUpOpen] = useState(false);
  const [newGroupOpen, setNewGroupOpen] = useState(false);
  const [defaultSplitOpen, setDefaultSplitOpen] = useState(false);
  const [addMemberOpen, setAddMemberOpen] = useState(false);
  const [profileOpen, setProfileOpen] = useState(false);

  const switchSeqRef = useRef(0);
  const ledgerTabRef = useRef<HTMLButtonElement>(null);
  const activityTabRef = useRef<HTMLButtonElement>(null);

  const bumpRefresh = useCallback(() => {
    setRefreshTick((t) => t + 1);
  }, []);

  const resetGroupViewState = useCallback(() => {
    setGroupDetail(null);
    setLedger(null);
    setActivities([]);
    setSelectedExpenseId(null);
    setSearchQuery('');
    setActiveTag('all');
    setKnownTags([]);
    setShowSettled(false);
    setLedgerError('');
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
        setActiveGroupId((prev) => {
          if (prev && sorted.some((g) => g.id === prev)) {
            return prev;
          }
          return sorted[0]?.id ?? null;
        });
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
          setLedgerError('');
          setSettledLoading(false);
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

  const handleSelectGroup = (groupId: string) => {
    if (groupId === activeGroupId) {
      setSelectedExpenseId(null);
      return;
    }
    resetGroupViewState();
    setActiveGroupId(groupId);
    setTab('ledger');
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
    setSettleUpOpen(false);
    setNewGroupOpen(false);
    setDefaultSplitOpen(false);
    setAddMemberOpen(false);
    resetGroupViewState();
    setGroupsReadyForUser(null);
    setGroups([]);
    setActiveGroupId(null);
    setTab('ledger');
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

  const handleRestoreExpense = async (expenseId: string) => {
    if (!activeGroupId) {
      return;
    }
    await api.restoreExpense(activeGroupId, expenseId);
    bumpRefresh();
  };

  const handleTabKeyDown = (e: KeyboardEvent<HTMLDivElement>) => {
    if (e.key === 'ArrowRight' || e.key === 'ArrowLeft') {
      e.preventDefault();
      const next: ActiveTab = tab === 'ledger' ? 'activity' : 'ledger';
      setTab(next);
      (next === 'ledger' ? ledgerTabRef : activityTabRef).current?.focus();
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
            <a className="btn btn-primary" href="/api/auth/google/login">
              Sign in with Google
            </a>
          )}
        </article>
      </main>
    );
  }

  const user = auth.user;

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
      {ledgerError && (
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
                onSettleUp={() => setSettleUpOpen(true)}
                onOpenDefaultSplit={() => setDefaultSplitOpen(true)}
                onOpenActivity={() => setTab('activity')}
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
                onClick={() => setTab('ledger')}
              >
                Ledger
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
                onClick={() => setTab('activity')}
              >
                Activity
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
                  />
                ) : (
                  <div className="card">
                    <p className="muted" style={{ margin: 0 }}>
                      Loading ledger…
                    </p>
                  </div>
                )}
              </div>
            ) : (
              <div id="panel-activity" role="tabpanel" aria-labelledby="tab-activity">
                <ActivityView
                  activities={activities}
                  loading={activityLoading}
                  error={activityError}
                  onRestore={handleRestoreExpense}
                  onOpenExpense={(id) => setSelectedExpenseId(id)}
                />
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

      <CreateGroupDialog
        open={newGroupOpen}
        onClose={() => setNewGroupOpen(false)}
        devUsers={auth.devUsers}
        currentUserId={user.id}
        onCreated={(created) => {
          setNewGroupOpen(false);
          resetGroupViewState();
          setGroupDetail(created);
          setGroups((prev) =>
            prev.some((g) => g.id === created.id) ? prev : [...prev, created],
          );
          setActiveGroupId(created.id);
          setTab('ledger');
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
