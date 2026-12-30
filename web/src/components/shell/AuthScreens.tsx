import type { ReactNode } from 'react';
import type { GroupDetailDTO, MaintenanceState, UserDTO } from '../../api/client';
import { buildRoutePath, savePendingRoute } from '../../lib/router';
import { InviteAcceptView } from '../groups/InviteAcceptView';
import { MaintenanceSplash } from '../ui/MaintenanceMode';
import { UserAvatar } from '../ui/UserAvatar';

export function AuthLoadingScreen() {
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

interface SignedOutScreenProps {
  authError: string;
  devAuthEnabled: boolean;
  devUsers: UserDTO[];
  inviteToken: string | null;
  maintenance: MaintenanceState | null;
  maintenanceChecking: boolean;
  maintenanceFeedback: string;
  shareIntakeBanner: string;
  onDevSwitch: (userId: string) => void;
  onCheckMaintenance: () => void;
  onDismissShareBanner: () => void;
}

export function SignedOutScreen({
  authError,
  devAuthEnabled,
  devUsers,
  inviteToken,
  maintenance,
  maintenanceChecking,
  maintenanceFeedback,
  shareIntakeBanner,
  onDevSwitch,
  onCheckMaintenance,
  onDismissShareBanner,
}: SignedOutScreenProps) {
  const signInControls = (
    <>
      {authError && (
        <div className="alert alert-danger" role="alert">
          {authError}
        </div>
      )}

      {devAuthEnabled && devUsers.length > 0 ? (
        <div className="stack-sm">
          <div className="section-label">
            <span>Local Dev Sign-In</span>
          </div>
          <div className="dev-user-list">
            {devUsers.map((u) => (
              <button
                key={u.id}
                type="button"
                className="btn dev-user-btn"
                onClick={() => onDevSwitch(u.id)}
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
        onCheckAgain={onCheckMaintenance}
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
              onClick={onDismissShareBanner}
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

interface MaintenanceBlockedScreenProps {
  maintenance: MaintenanceState;
  userName: string;
  checking: boolean;
  checkFeedback: string;
  authError: string;
  onCheckAgain: () => void;
  onLogout: () => void;
  signOutConfirmDialog: ReactNode;
}

export function MaintenanceBlockedScreen({
  maintenance,
  userName,
  checking,
  checkFeedback,
  authError,
  onCheckAgain,
  onLogout,
  signOutConfirmDialog,
}: MaintenanceBlockedScreenProps) {
  return (
    <>
      <MaintenanceSplash
        maintenance={maintenance}
        isSignedIn
        userName={userName}
        checking={checking}
        checkFeedback={checkFeedback}
        authError={authError}
        onCheckAgain={onCheckAgain}
        onLogout={onLogout}
      />
      {signOutConfirmDialog}
    </>
  );
}

interface InviteAcceptScreenProps {
  token: string;
  userName: string;
  adminMaintenanceBanner: ReactNode;
  adminMaintenanceDialog: ReactNode;
  signOutConfirmDialog: ReactNode;
  onJoined: (joinedGroup: GroupDetailDTO) => void;
  onGoHome: () => void;
  onLogout: () => void;
}

export function InviteAcceptScreen({
  token,
  userName,
  adminMaintenanceBanner,
  adminMaintenanceDialog,
  signOutConfirmDialog,
  onJoined,
  onGoHome,
  onLogout,
}: InviteAcceptScreenProps) {
  return (
    <>
      {adminMaintenanceBanner && (
        <div className="app-container" style={{ paddingBottom: 0 }}>
          {adminMaintenanceBanner}
        </div>
      )}
      <InviteAcceptView
        token={token}
        userName={userName}
        onJoined={onJoined}
        onGoHome={onGoHome}
        onLogout={onLogout}
      />
      {adminMaintenanceDialog}
      {signOutConfirmDialog}
    </>
  );
}

