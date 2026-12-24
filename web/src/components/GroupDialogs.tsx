import { useEffect, useRef, useState, type FormEvent } from 'react';
import { api, type GroupDetailDTO, type PushConfigDTO, type UserDTO } from '../api/client';
import {
  applicationServerKeyMatches,
  getExistingPushSubscription,
  getPushSupportInfo,
  serializePushSubscription,
  urlBase64ToUint8Array,
} from '../lib/push';
import { ModalDialog } from './ModalDialog';
import {
  createInitialSplitDraft,
  SplitEditor,
  type SplitDraftState,
  type SplitMode,
} from './SplitEditor';

export function CreateGroupDialog({
  open,
  onClose,
  devUsers,
  currentUserId,
  onCreated,
}: {
  open: boolean;
  onClose: () => void;
  devUsers: UserDTO[];
  currentUserId: string;
  onCreated: (group: GroupDetailDTO) => void;
}) {
  return (
    <ModalDialog
      open={open}
      onClose={onClose}
      title="New Group"
      subtitle="Create a shared ledger for a household, couple, or trip."
    >
      <CreateGroupForm
        devUsers={devUsers}
        currentUserId={currentUserId}
        onCancel={onClose}
        onCreated={onCreated}
      />
    </ModalDialog>
  );
}

function CreateGroupForm({
  devUsers,
  currentUserId,
  onCancel,
  onCreated,
}: {
  devUsers: UserDTO[];
  currentUserId: string;
  onCancel: () => void;
  onCreated: (group: GroupDetailDTO) => void;
}) {
  const [name, setName] = useState('');
  const [icon, setIcon] = useState('🏡');
  const [simplifyDebts, setSimplifyDebts] = useState(true);
  const [selectedIds, setSelectedIds] = useState<string[]>([]);
  const [extraEmails, setExtraEmails] = useState('');
  const [error, setError] = useState('');
  const [submitting, setSubmitting] = useState(false);

  const otherUsers = devUsers.filter((u) => u.id !== currentUserId);

  const handleSubmit = async (e: FormEvent) => {
    e.preventDefault();
    setError('');
    if (!name.trim()) {
      setError('Group name is required.');
      return;
    }
    const memberEmails = extraEmails
      .split(',')
      .map((s) => s.trim())
      .filter(Boolean);
    setSubmitting(true);
    try {
      const created = await api.createGroup({
        name: name.trim(),
        icon: icon.trim() || undefined,
        simplify_debts: simplifyDebts,
        member_ids: selectedIds.length > 0 ? selectedIds : undefined,
        member_emails: memberEmails.length > 0 ? memberEmails : undefined,
      });
      onCreated(created);
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Failed to create group.');
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <form className="form-stack" onSubmit={handleSubmit}>
      {error && (
        <div className="alert alert-danger" role="alert">
          {error}
        </div>
      )}
      <div className="form-row-2">
        <div className="field">
          <label htmlFor="new-group-name">Group name</label>
          <input
            id="new-group-name"
            type="text"
            className="input"
            placeholder="e.g. Weekend Trip"
            required
            data-initial-focus="true"
            aria-invalid="false"
            data-error="new-group-name-err"
            value={name}
            onChange={(e) => setName(e.target.value)}
          />
          <div id="new-group-name-err" className="error-msg">
            Please enter a group name.
          </div>
        </div>
        <div className="field">
          <label htmlFor="new-group-icon">Icon (emoji)</label>
          <input
            id="new-group-icon"
            type="text"
            className="input"
            maxLength={16}
            aria-invalid="false"
            value={icon}
            onChange={(e) => setIcon(e.target.value)}
          />
        </div>
      </div>

      {otherUsers.length > 0 && (
        <fieldset className="fieldset-plain field">
          <legend className="hint" style={{ fontWeight: 650 }}>
            Add existing users
          </legend>
          <div className="checkbox-row">
            {otherUsers.map((u) => {
              const checked = selectedIds.includes(u.id);
              return (
                <label key={u.id} className="checkbox-pill">
                  <input
                    type="checkbox"
                    aria-invalid="false"
                    checked={checked}
                    onChange={() =>
                      setSelectedIds((prev) =>
                        checked ? prev.filter((id) => id !== u.id) : [...prev, u.id],
                      )
                    }
                  />
                  <span>{u.name}</span>
                </label>
              );
            })}
          </div>
        </fieldset>
      )}

      <div className="field">
        <label htmlFor="new-group-emails">Additional member emails (comma-separated)</label>
        <input
          id="new-group-emails"
          type="text"
          className="input"
          placeholder="friend@example.com"
          aria-invalid="false"
          value={extraEmails}
          onChange={(e) => setExtraEmails(e.target.value)}
        />
      </div>

      <label className="checkbox-pill">
        <input
          type="checkbox"
          checked={simplifyDebts}
          onChange={(e) => setSimplifyDebts(e.target.checked)}
        />
        <span>Enable Simplify Debts (recommended for 3+ people)</span>
      </label>

      <div className="form-actions">
        <button type="button" className="btn" onClick={onCancel}>
          Cancel
        </button>
        <button type="submit" className="btn btn-primary" disabled={submitting}>
          {submitting ? 'Creating…' : 'Create Group'}
        </button>
      </div>
    </form>
  );
}

export function DefaultSplitDialog({
  open,
  onClose,
  group,
  onUpdated,
  onOpenAddMember,
}: {
  open: boolean;
  onClose: () => void;
  group: GroupDetailDTO;
  onUpdated: (group: GroupDetailDTO) => void;
  onOpenAddMember: () => void;
}) {
  return (
    <ModalDialog
      open={open}
      onClose={onClose}
      title="Group Default Split"
      subtitle="Changes apply only to future expenses — existing open and settled expenses are never altered."
    >
      <DefaultSplitForm
        group={group}
        onCancel={onClose}
        onUpdated={onUpdated}
        onOpenAddMember={onOpenAddMember}
      />
    </ModalDialog>
  );
}

function DefaultSplitForm({
  group,
  onCancel,
  onUpdated,
  onOpenAddMember,
}: {
  group: GroupDetailDTO;
  onCancel: () => void;
  onUpdated: (group: GroupDetailDTO) => void;
  onOpenAddMember: () => void;
}) {
  const [draft, setDraft] = useState<SplitDraftState>(() =>
    createInitialSplitDraft(group.members, group.default_split_mode as SplitMode, {
      participants: group.default_split_config.participants,
      percents: group.default_split_config.percents,
      shares: group.default_split_config.shares,
    }),
  );
  const [error, setError] = useState('');
  const [saving, setSaving] = useState(false);

  const handleSubmit = async (e: FormEvent) => {
    e.preventDefault();
    setError('');
    const mode = draft.mode as 'equal' | 'percent' | 'shares';
    const config: {
      participants?: string[];
      percents?: Record<string, number>;
      shares?: Record<string, number>;
    } = {};

    if (mode === 'equal') {
      if (draft.participants.length === 0) {
        setError('Select at least one participant.');
        return;
      }
      config.participants = draft.participants;
    } else if (mode === 'percent') {
      const percents: Record<string, number> = {};
      let sum = 0;
      for (const m of group.members) {
        const v = Number(draft.percents[m.id] ?? '0');
        if (!Number.isFinite(v) || v < 0) {
          setError('Percentages must be non-negative.');
          return;
        }
        percents[m.id] = v;
        sum += v;
      }
      if (Math.abs(sum - 100) > 0.05) {
        setError(`Percentages must sum to 100% (currently ${sum}%).`);
        return;
      }
      config.percents = percents;
    } else {
      const shares: Record<string, number> = {};
      let sum = 0;
      for (const m of group.members) {
        const v = Number(draft.shares[m.id] ?? '0');
        if (!Number.isFinite(v) || v <= 0) {
          setError('Share weights must be greater than 0.');
          return;
        }
        shares[m.id] = v;
        sum += v;
      }
      if (sum <= 0) {
        setError('Shares must be positive.');
        return;
      }
      config.shares = shares;
    }

    setSaving(true);
    try {
      const updated = await api.updateDefaultSplit(group.id, {
        default_split_mode: mode,
        default_split_config: config,
      });
      onUpdated(updated);
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Failed to save default split.');
    } finally {
      setSaving(false);
    }
  };

  return (
    <form className="form-stack" onSubmit={handleSubmit}>
      {error && (
        <div className="alert alert-danger" role="alert">
          {error}
        </div>
      )}
      <div className="alert alert-warn" style={{ margin: 0 }}>
        Non-retroactive rule: updating the default split affects only new expenses created after saving.
      </div>
      <SplitEditor
        members={group.members}
        draft={draft}
        onChange={setDraft}
        amountCents={10000}
        allowedModes={['equal', 'percent', 'shares']}
        idPrefix="default-split"
      />
      <div className="flex-between">
        <button type="button" className="btn btn-sm" onClick={onOpenAddMember}>
          + Add Member
        </button>
        <div className="flex-wrap">
          <button type="button" className="btn" onClick={onCancel}>
            Cancel
          </button>
          <button type="submit" className="btn btn-primary" disabled={saving}>
            {saving ? 'Saving…' : 'Save Default'}
          </button>
        </div>
      </div>
    </form>
  );
}

export function AddMemberDialog({
  open,
  onClose,
  group,
  onUpdated,
}: {
  open: boolean;
  onClose: () => void;
  group: GroupDetailDTO;
  onUpdated: (group: GroupDetailDTO) => void;
}) {
  return (
    <ModalDialog
      open={open}
      onClose={onClose}
      title="Add Member"
      subtitle={`Invite an existing SplitLedger user to ${group.name}.`}
    >
      <AddMemberForm group={group} onCancel={onClose} onUpdated={onUpdated} />
    </ModalDialog>
  );
}

function AddMemberForm({
  group,
  onCancel,
  onUpdated,
}: {
  group: GroupDetailDTO;
  onCancel: () => void;
  onUpdated: (group: GroupDetailDTO) => void;
}) {
  const [email, setEmail] = useState('');
  const [error, setError] = useState('');
  const [saving, setSaving] = useState(false);

  const handleSubmit = async (e: FormEvent) => {
    e.preventDefault();
    setError('');
    setSaving(true);
    try {
      const updated = await api.addGroupMember(group.id, { email: email.trim() });
      onUpdated(updated);
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Failed to add member.');
    } finally {
      setSaving(false);
    }
  };

  return (
    <form className="form-stack" onSubmit={handleSubmit}>
      {error && (
        <div className="alert alert-danger" role="alert">
          {error}
        </div>
      )}
      <div className="field">
        <label htmlFor="add-member-email">Member email</label>
        <span id="add-member-email-hint" className="hint">
          Format: you@example.com
        </span>
        <input
          id="add-member-email"
          type="email"
          className="input"
          required
          data-initial-focus="true"
          aria-invalid="false"
          aria-describedby="add-member-email-hint"
          data-error="add-member-email-err"
          value={email}
          onChange={(e) => setEmail(e.target.value)}
        />
        <div id="add-member-email-err" className="error-msg">
          Enter an email address in the format you@example.com.
        </div>
      </div>
      <div className="form-actions">
        <button type="button" className="btn" onClick={onCancel}>
          Cancel
        </button>
        <button type="submit" className="btn btn-primary" disabled={saving}>
          {saving ? 'Adding…' : 'Add Member'}
        </button>
      </div>
    </form>
  );
}

export function ProfileSettingsDialog({
  open,
  onClose,
  user,
  onUpdated,
  onLogout,
}: {
  open: boolean;
  onClose: () => void;
  user: UserDTO;
  onUpdated: (user: UserDTO) => void;
  onLogout: () => void;
}) {
  return (
    <ModalDialog
      open={open}
      onClose={onClose}
      title="Profile & Venmo"
      subtitle={user.email}
    >
      <ProfileSettingsForm
        user={user}
        onCancel={onClose}
        onUpdated={onUpdated}
        onLogout={onLogout}
      />
    </ModalDialog>
  );
}

function PushNotificationsSection({ userId }: { userId: string }) {
  const [pushConfig, setPushConfig] = useState<PushConfigDTO | null>(null);
  const [configError, setConfigError] = useState('');
  const [subscribed, setSubscribed] = useState(false);
  const [busy, setBusy] = useState(false);
  const [toggleError, setToggleError] = useState('');
  const [permission, setPermission] = useState<NotificationPermission | 'unsupported'>(
    () => getPushSupportInfo().permission,
  );
  const support = getPushSupportInfo();
  const mountedRef = useRef(true);
  const busyRef = useRef(false);
  const userIdRef = useRef(userId);
  userIdRef.current = userId;

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);

  useEffect(() => {
    const controller = new AbortController();
    setConfigError('');
    setToggleError('');
    api
      .getPushConfig(controller.signal)
      .then((cfg) => {
        if (mountedRef.current && !controller.signal.aborted && userIdRef.current === userId) {
          setPushConfig(cfg);
        }
      })
      .catch((err) => {
        if (mountedRef.current && !controller.signal.aborted && userIdRef.current === userId) {
          setConfigError(
            err instanceof Error ? err.message : 'Unable to check notification status.',
          );
        }
      });

    if (support.supported) {
      getExistingPushSubscription()
        .then((sub) => {
          if (mountedRef.current && !controller.signal.aborted && userIdRef.current === userId) {
            setSubscribed(sub !== null);
            setPermission(getPushSupportInfo().permission);
          }
        })
        .catch(() => {
          // Ignore passive subscription probe errors.
        });
    }

    return () => controller.abort();
  }, [userId, support.supported]);

  const handleEnable = async () => {
    if (busyRef.current || !pushConfig?.enabled || !pushConfig.vapid_public_key) {
      return;
    }
    const startUserId = userId;
    busyRef.current = true;
    setBusy(true);
    setToggleError('');
    try {
      const nextPermission = await Notification.requestPermission();
      if (!mountedRef.current || userIdRef.current !== startUserId) {
        return;
      }
      setPermission(nextPermission);
      if (nextPermission !== 'granted') {
        if (nextPermission === 'denied') {
          setToggleError('Notifications are blocked in your browser settings.');
        }
        return;
      }
      const reg =
        (await navigator.serviceWorker.getRegistration('/')) ??
        (await navigator.serviceWorker.register('/sw.js'));
      await navigator.serviceWorker.ready;
      let sub = await reg.pushManager.getSubscription();
      let createdFreshSub = false;
      if (sub && !applicationServerKeyMatches(sub.options?.applicationServerKey, pushConfig.vapid_public_key)) {
        await sub.unsubscribe().catch(() => {});
        sub = null;
      }
      if (!sub) {
        sub = await reg.pushManager.subscribe({
          userVisibleOnly: true,
          applicationServerKey: urlBase64ToUint8Array(pushConfig.vapid_public_key),
        });
        createdFreshSub = true;
      }
      try {
        await api.subscribePush(serializePushSubscription(sub));
      } catch (err) {
        if (createdFreshSub) {
          await sub.unsubscribe().catch(() => {});
        }
        throw err;
      }
      if (mountedRef.current && userIdRef.current === startUserId) {
        setSubscribed(true);
      }
    } catch (err) {
      if (mountedRef.current && userIdRef.current === startUserId) {
        setToggleError(
          err instanceof Error ? err.message : 'Failed to enable notifications.',
        );
      }
    } finally {
      busyRef.current = false;
      if (mountedRef.current && userIdRef.current === startUserId) {
        setBusy(false);
      }
    }
  };

  const handleDisable = async () => {
    if (busyRef.current) {
      return;
    }
    const startUserId = userId;
    busyRef.current = true;
    setBusy(true);
    setToggleError('');
    try {
      const sub = await getExistingPushSubscription();
      if (sub) {
        await api.unsubscribePush(sub.endpoint);
        await sub.unsubscribe();
      }
      if (mountedRef.current && userIdRef.current === startUserId) {
        setSubscribed(false);
      }
    } catch (err) {
      if (mountedRef.current && userIdRef.current === startUserId) {
        setToggleError(
          err instanceof Error ? err.message : 'Failed to disable notifications.',
        );
      }
    } finally {
      busyRef.current = false;
      if (mountedRef.current && userIdRef.current === startUserId) {
        setBusy(false);
      }
    }
  };

  let statusText = 'Checking status…';
  let canEnable = false;
  if (configError) {
    statusText = 'Unable to check status';
  } else if (pushConfig && !pushConfig.enabled) {
    statusText = 'Server push not configured';
  } else if (support.isIOS && !support.isStandalone) {
    statusText = 'Add to Home Screen to enable';
  } else if (!support.supported) {
    statusText = 'Not supported in this browser';
  } else if (permission === 'denied') {
    statusText = 'Blocked in browser settings';
  } else if (subscribed) {
    statusText = 'Enabled on this device';
  } else if (pushConfig) {
    statusText = 'Off';
    canEnable = true;
  }

  return (
    <section className="notifications-section" aria-labelledby="profile-notifications-heading">
      <div className="notifications-row">
        <div>
          <h2 id="profile-notifications-heading" className="notifications-title">
            Notifications
          </h2>
          <p className="notifications-status" role="status">
            {statusText}
          </p>
        </div>
        {subscribed ? (
          <button
            type="button"
            className="btn btn-sm"
            disabled={busy}
            onClick={() => void handleDisable()}
          >
            {busy ? 'Disabling…' : 'Disable Notifications'}
          </button>
        ) : (
          <button
            type="button"
            className="btn btn-sm"
            disabled={busy || !canEnable}
            onClick={() => void handleEnable()}
          >
            {busy ? 'Enabling…' : 'Enable Notifications'}
          </button>
        )}
      </div>
      {configError && (
        <div className="alert alert-danger" role="alert">
          {configError}
        </div>
      )}
      {toggleError && (
        <div className="alert alert-danger" role="alert">
          {toggleError}
        </div>
      )}
      <p className="hint" style={{ margin: 0 }}>
        On iPhone/iPad, tap Share → Add to Home Screen first to enable push notifications.
      </p>
    </section>
  );
}

function ProfileSettingsForm({
  user,
  onCancel,
  onUpdated,
  onLogout,
}: {
  user: UserDTO;
  onCancel: () => void;
  onUpdated: (user: UserDTO) => void;
  onLogout: () => void;
}) {
  const [name, setName] = useState(user.name);
  const [venmoHandle, setVenmoHandle] = useState(user.venmo_handle);
  const [error, setError] = useState('');
  const [saving, setSaving] = useState(false);

  const handleSubmit = async (e: FormEvent) => {
    e.preventDefault();
    setError('');
    setSaving(true);
    try {
      const updated = await api.updateMe({
        name: name.trim(),
        venmo_handle: venmoHandle.trim(),
      });
      onUpdated(updated);
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Failed to update profile.');
    } finally {
      setSaving(false);
    }
  };

  return (
    <form className="form-stack" onSubmit={handleSubmit}>
      {error && (
        <div className="alert alert-danger" role="alert">
          {error}
        </div>
      )}
      <div className="field">
        <label htmlFor="profile-name">Display name</label>
        <input
          id="profile-name"
          type="text"
          className="input"
          required
          data-initial-focus="true"
          aria-invalid="false"
          data-error="profile-name-err"
          value={name}
          onChange={(e) => setName(e.target.value)}
        />
        <div id="profile-name-err" className="error-msg">
          Display name cannot be empty.
        </div>
      </div>

      <div className="field">
        <label htmlFor="profile-venmo">Venmo handle</label>
        <span id="profile-venmo-hint" className="hint">
          Optional — used to prefill Settle Up links (with or without @).
        </span>
        <input
          id="profile-venmo"
          type="text"
          className="input mono"
          placeholder="alex-demo"
          aria-invalid="false"
          aria-describedby="profile-venmo-hint"
          value={venmoHandle}
          onChange={(e) => setVenmoHandle(e.target.value)}
        />
      </div>

      <PushNotificationsSection userId={user.id} />

      <div className="flex-between" style={{ paddingTop: '0.5rem', borderTop: '1px solid var(--color-border)' }}>
        <button type="button" className="btn btn-danger btn-sm" onClick={onLogout}>
          Sign Out
        </button>
        <div className="flex-wrap">
          <button type="button" className="btn" onClick={onCancel}>
            Cancel
          </button>
          <button type="submit" className="btn btn-primary" disabled={saving}>
            {saving ? 'Saving…' : 'Save Profile'}
          </button>
        </div>
      </div>
    </form>
  );
}
