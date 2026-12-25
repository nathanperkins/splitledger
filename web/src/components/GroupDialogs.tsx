import { useEffect, useRef, useState, type FormEvent } from 'react';
import { api, type GroupDetailDTO, type PushConfigDTO, type UserDTO } from '../api/client';
import {
  applicationServerKeyMatches,
  getExistingPushSubscription,
  getPushSupportInfo,
  serializePushSubscription,
  urlBase64ToUint8Array,
} from '../lib/push';
import {
  ALLOWED_AVATAR_MIME_TYPES,
  AVATAR_COLOR_PRESETS,
  AVATAR_EMOJI_PRESETS,
  MAX_AVATAR_UPLOAD_BYTES,
  sanitizeAvatarColor,
} from '../lib/avatars';
import { currencyLabel, SUPPORTED_CURRENCIES, type SupportedCurrency } from '../lib/money';
import { ConfirmDialog, DiscardChangesDialog } from './ConfirmDialog';
import { EmojiField } from './EmojiPicker';
import { ModalDialog } from './ModalDialog';
import { UserAvatar } from './UserAvatar';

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
  const [isDirty, setIsDirty] = useState(false);
  const [submitting, setSubmitting] = useState(false);
  const [confirmDiscardOpen, setConfirmDiscardOpen] = useState(false);

  useEffect(() => {
    if (!open) {
      setIsDirty(false);
      setSubmitting(false);
      setConfirmDiscardOpen(false);
    }
  }, [open]);

  const requestClose = () => {
    if (submitting) {
      return;
    }
    if (isDirty) {
      setConfirmDiscardOpen(true);
      return;
    }
    onClose();
  };

  return (
    <>
      <ModalDialog
        open={open}
        dirty={isDirty}
        disableClose={submitting}
        onCloseRequest={requestClose}
        onClose={() => {
          setIsDirty(false);
          setSubmitting(false);
          setConfirmDiscardOpen(false);
          onClose();
        }}
        title="New Group"
        subtitle="Create a shared ledger for a household, couple, or trip."
      >
        <CreateGroupForm
          devUsers={devUsers}
          currentUserId={currentUserId}
          onDirtyChange={setIsDirty}
          onSubmittingChange={setSubmitting}
          onCancel={requestClose}
          onCreated={(created) => {
            setIsDirty(false);
            setSubmitting(false);
            setConfirmDiscardOpen(false);
            onCreated(created);
          }}
        />
      </ModalDialog>
      <DiscardChangesDialog
        open={open && confirmDiscardOpen}
        onKeepEditing={() => setConfirmDiscardOpen(false)}
        onDiscard={() => {
          setConfirmDiscardOpen(false);
          setIsDirty(false);
          onClose();
        }}
      />
    </>
  );
}

function CreateGroupForm({
  devUsers,
  currentUserId,
  onDirtyChange,
  onSubmittingChange,
  onCancel,
  onCreated,
}: {
  devUsers: UserDTO[];
  currentUserId: string;
  onDirtyChange: (dirty: boolean) => void;
  onSubmittingChange: (submitting: boolean) => void;
  onCancel: () => void;
  onCreated: (group: GroupDetailDTO) => void;
}) {
  const [name, setName] = useState('');
  const [icon, setIcon] = useState('🏡');
  const [currency, setCurrency] = useState<SupportedCurrency>('USD');
  const [simplifyDebts, setSimplifyDebts] = useState(true);
  const [selectedIds, setSelectedIds] = useState<string[]>([]);
  const [extraEmails, setExtraEmails] = useState('');
  const [error, setError] = useState('');
  const [emailLookupError, setEmailLookupError] = useState(false);
  const [submitting, setSubmitting] = useState(false);
  const emailsInputRef = useRef<HTMLInputElement>(null);

  const isDirty =
    name !== '' ||
    icon !== '🏡' ||
    currency !== 'USD' ||
    !simplifyDebts ||
    selectedIds.length > 0 ||
    extraEmails !== '';

  useEffect(() => {
    onDirtyChange(isDirty);
  }, [isDirty, onDirtyChange]);

  useEffect(() => {
    onSubmittingChange(submitting);
  }, [submitting, onSubmittingChange]);

  const otherUsers = devUsers.filter((u) => u.id !== currentUserId);

  const handleSubmit = async (e: FormEvent) => {
    e.preventDefault();
    setError('');
    setEmailLookupError(false);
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
        currency,
        simplify_debts: simplifyDebts,
        member_ids: selectedIds.length > 0 ? selectedIds : undefined,
        member_emails: memberEmails.length > 0 ? memberEmails : undefined,
      });
      onCreated(created);
    } catch (err) {
      const message = err instanceof Error ? err.message : 'Failed to create group.';
      setError(message);
      if (isMemberEmailLookupError(message)) {
        setEmailLookupError(true);
        emailsInputRef.current?.focus();
      }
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
        <EmojiField
          id="new-group-icon"
          name="icon"
          label="Icon (emoji)"
          value={icon}
          placeholder="🏡"
          maxLength={16}
          mode="expense"
          onChange={setIcon}
        />
      </div>

      <div className="field">
        <label htmlFor="new-group-currency">Primary currency</label>
        <select
          id="new-group-currency"
          className="input"
          value={currency}
          onChange={(e) => setCurrency(e.target.value as SupportedCurrency)}
        >
          {SUPPORTED_CURRENCIES.map((code) => (
            <option key={code} value={code}>
              {currencyLabel(code)}
            </option>
          ))}
        </select>
        <span className="hint">
          All balances and totals use this currency. Cannot be changed after adding expenses, settlements, recurring bills, or imports.
        </span>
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
        <label htmlFor="new-group-emails">Additional member emails (optional, comma-separated)</label>
        <input
          ref={emailsInputRef}
          id="new-group-emails"
          type="text"
          className="input"
          placeholder="friend@example.com"
          aria-invalid={emailLookupError ? 'true' : 'false'}
          aria-describedby="new-group-emails-hint"
          value={extraEmails}
          onChange={(e) => {
            setExtraEmails(e.target.value);
            if (emailLookupError) {
              setEmailLookupError(false);
            }
          }}
        />
        <span id="new-group-emails-hint" className="hint">
          Only for people who already have a SplitLedger account. To add someone new, create the group first and invite them from Settings → Members → Invite.
        </span>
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
        <button type="button" className="btn" disabled={submitting} onClick={onCancel}>
          Cancel
        </button>
        <button type="submit" className="btn btn-primary" disabled={submitting}>
          {submitting ? 'Creating…' : 'Create Group'}
        </button>
      </div>
    </form>
  );
}

function isMemberEmailLookupError(message: string): boolean {
  return !/selected members/i.test(message) && /No SplitLedger account found|member_emails|not found/i.test(message);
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
      subtitle={`Add an existing SplitLedger user to ${group.name}.`}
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
  const [emailLookupError, setEmailLookupError] = useState(false);
  const [saving, setSaving] = useState(false);
  const emailInputRef = useRef<HTMLInputElement>(null);

  const handleSubmit = async (e: FormEvent) => {
    e.preventDefault();
    setError('');
    setEmailLookupError(false);
    setSaving(true);
    try {
      const updated = await api.addGroupMember(group.id, { email: email.trim() });
      onUpdated(updated);
    } catch (err) {
      const message = err instanceof Error ? err.message : 'Failed to add member.';
      setError(message);
      if (isMemberEmailLookupError(message)) {
        setEmailLookupError(true);
        emailInputRef.current?.focus();
      }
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
          Format: you@example.com. Only for people who already have a SplitLedger account. To add someone new, invite them from Settings → Members → Invite.
        </span>
        <input
          ref={emailInputRef}
          id="add-member-email"
          type="email"
          className="input"
          required
          data-initial-focus="true"
          aria-invalid={emailLookupError ? 'true' : 'false'}
          aria-describedby="add-member-email-hint"
          data-error="add-member-email-err"
          value={email}
          onChange={(e) => {
            setEmail(e.target.value);
            if (emailLookupError) {
              setEmailLookupError(false);
            }
          }}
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
  onSynced,
  onLogout,
  maintenanceEnabled,
  onOpenMaintenance,
}: {
  open: boolean;
  onClose: () => void;
  user: UserDTO;
  onUpdated: (user: UserDTO) => void;
  onSynced?: (user: UserDTO) => void;
  onLogout: () => void;
  maintenanceEnabled?: boolean;
  onOpenMaintenance?: () => void;
}) {
  const [isDirty, setIsDirty] = useState(false);
  const [busy, setBusy] = useState(false);
  const [confirmDiscardOpen, setConfirmDiscardOpen] = useState(false);

  useEffect(() => {
    if (!open) {
      setIsDirty(false);
      setBusy(false);
      setConfirmDiscardOpen(false);
    }
  }, [open]);

  const requestClose = () => {
    if (busy) {
      return;
    }
    if (isDirty) {
      setConfirmDiscardOpen(true);
      return;
    }
    onClose();
  };

  return (
    <>
      <ModalDialog
        open={open}
        dirty={isDirty}
        disableClose={busy}
        onCloseRequest={requestClose}
        onClose={() => {
          setIsDirty(false);
          setBusy(false);
          setConfirmDiscardOpen(false);
          onClose();
        }}
        title="Profile & Avatar"
        subtitle={user.email}
      >
        <ProfileSettingsForm
          user={user}
          onDirtyChange={setIsDirty}
          onBusyChange={setBusy}
          onCancel={requestClose}
          onUpdated={(updated) => {
            setIsDirty(false);
            setBusy(false);
            setConfirmDiscardOpen(false);
            onUpdated(updated);
          }}
          onSynced={onSynced}
          onLogout={onLogout}
          maintenanceEnabled={maintenanceEnabled}
          onOpenMaintenance={onOpenMaintenance}
        />
      </ModalDialog>
      <DiscardChangesDialog
        open={open && confirmDiscardOpen}
        onKeepEditing={() => setConfirmDiscardOpen(false)}
        onDiscard={() => {
          setConfirmDiscardOpen(false);
          setIsDirty(false);
          onClose();
        }}
      />
    </>
  );
}

function PushNotificationsSection({ userId }: { userId: string }) {
  const [pushConfig, setPushConfig] = useState<PushConfigDTO | null>(null);
  const [configError, setConfigError] = useState('');
  const [subscribed, setSubscribed] = useState(false);
  const [busy, setBusy] = useState(false);
  const [testing, setTesting] = useState(false);
  const [toggleError, setToggleError] = useState('');
  const [testFeedback, setTestFeedback] = useState<{ text: string; isError: boolean } | null>(null);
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
    busyRef.current = false;
    setBusy(false);
    setTesting(false);
    setSubscribed(false);
    setConfigError('');
    setToggleError('');
    setTestFeedback(null);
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
    setTestFeedback(null);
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
      if (userIdRef.current === startUserId) {
        busyRef.current = false;
        if (mountedRef.current) {
          setBusy(false);
        }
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
    setTestFeedback(null);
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
      if (userIdRef.current === startUserId) {
        busyRef.current = false;
        if (mountedRef.current) {
          setBusy(false);
        }
      }
    }
  };

  const handleSendTest = async () => {
    if (busyRef.current || !pushConfig?.enabled) {
      return;
    }
    const startUserId = userId;
    busyRef.current = true;
    setTesting(true);
    setToggleError('');
    setTestFeedback(null);
    try {
      const res = await api.testPush();
      if (!mountedRef.current || userIdRef.current !== startUserId) {
        return;
      }
      if (res.targets === 0) {
        setTestFeedback({
          text: 'No active push subscriptions found for your account.',
          isError: true,
        });
      } else if (res.sent > 0 && res.failed === 0) {
        const expiredNote = res.gone > 0 ? ` (removed ${res.gone} expired)` : '';
        setTestFeedback({
          text: `Test notification sent to ${res.sent} device(s).${expiredNote}`,
          isError: false,
        });
      } else {
        const expiredNote = res.gone > 0 ? ` (removed ${res.gone} expired)` : '';
        const errNote = res.last_error ? ` ${res.last_error}` : '';
        setTestFeedback({
          text: `Delivered to ${res.sent} of ${res.targets} device(s).${expiredNote}${errNote}`,
          isError: true,
        });
      }
    } catch (err) {
      if (mountedRef.current && userIdRef.current === startUserId) {
        setTestFeedback({
          text: err instanceof Error ? err.message : 'Failed to send test notification.',
          isError: true,
        });
      }
    } finally {
      if (userIdRef.current === startUserId) {
        busyRef.current = false;
        if (mountedRef.current) {
          setTesting(false);
        }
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
          <div className="flex-wrap">
            {pushConfig?.enabled && (
              <button
                type="button"
                className="btn btn-secondary btn-sm"
                disabled={busy || testing}
                onClick={() => void handleSendTest()}
              >
                {testing ? 'Sending…' : 'Send test notification'}
              </button>
            )}
            <button
              type="button"
              className="btn btn-sm"
              disabled={busy || testing}
              onClick={() => void handleDisable()}
            >
              {busy ? 'Disabling…' : 'Disable Notifications'}
            </button>
          </div>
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
      {testFeedback && (
        <div
          className={testFeedback.isError ? 'alert alert-danger' : 'alert alert-ok'}
          role={testFeedback.isError ? 'alert' : 'status'}
        >
          {testFeedback.text}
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
  onDirtyChange,
  onBusyChange,
  onCancel,
  onUpdated,
  onSynced,
  onLogout,
  maintenanceEnabled,
  onOpenMaintenance,
}: {
  user: UserDTO;
  onDirtyChange: (dirty: boolean) => void;
  onBusyChange: (busy: boolean) => void;
  onCancel: () => void;
  onUpdated: (user: UserDTO) => void;
  onSynced?: (user: UserDTO) => void;
  onLogout: () => void;
  maintenanceEnabled?: boolean;
  onOpenMaintenance?: () => void;
}) {
  const [name, setName] = useState(user.name);
  const [venmoHandle, setVenmoHandle] = useState(user.venmo_handle);
  const [avatarEmoji, setAvatarEmoji] = useState(user.avatar_emoji ?? '');
  const [avatarColor, setAvatarColor] = useState(
    sanitizeAvatarColor(user.avatar_color) ?? '',
  );
  const [emojiTouched, setEmojiTouched] = useState(false);
  const [error, setError] = useState('');
  const [statusMsg, setStatusMsg] = useState('');
  const [saving, setSaving] = useState(false);
  const [photoBusy, setPhotoBusy] = useState(false);
  const [confirmRemovePhotoOpen, setConfirmRemovePhotoOpen] = useState(false);
  const [removePhotoError, setRemovePhotoError] = useState('');
  const busyRef = useRef(false);
  const fileInputRef = useRef<HTMLInputElement>(null);

  const hasPhoto = Boolean(user.avatar_photo_url);
  const previewClearsPhoto = emojiTouched && avatarEmoji.trim() !== '';

  const isDirty =
    name !== user.name ||
    venmoHandle !== user.venmo_handle ||
    avatarEmoji !== (user.avatar_emoji ?? '') ||
    avatarColor !== (sanitizeAvatarColor(user.avatar_color) ?? '') ||
    (hasPhoto && previewClearsPhoto);

  useEffect(() => {
    onDirtyChange(isDirty);
  }, [isDirty, onDirtyChange]);

  useEffect(() => {
    onBusyChange(saving || photoBusy);
  }, [saving, photoBusy, onBusyChange]);

  const handlePhotoChange = async (file: File | undefined) => {
    if (fileInputRef.current) {
      fileInputRef.current.value = '';
    }
    if (!file || busyRef.current) {
      return;
    }
    setError('');
    setStatusMsg('');
    if (file.type && !ALLOWED_AVATAR_MIME_TYPES.has(file.type)) {
      setError('Please choose a JPEG, PNG, or WebP image.');
      return;
    }
    if (file.size === 0) {
      setError('Selected image file is empty.');
      return;
    }
    if (file.size > MAX_AVATAR_UPLOAD_BYTES) {
      setError('Profile photo must be 2 MiB or smaller.');
      return;
    }
    busyRef.current = true;
    setPhotoBusy(true);
    try {
      const updated = await api.uploadAvatar(file);
      setEmojiTouched(false);
      setStatusMsg('Profile photo updated.');
      onSynced?.(updated);
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Failed to upload profile photo.');
    } finally {
      busyRef.current = false;
      setPhotoBusy(false);
    }
  };

  const handleRemovePhoto = async () => {
    if (busyRef.current || !hasPhoto) {
      return;
    }
    setError('');
    setRemovePhotoError('');
    setStatusMsg('');
    busyRef.current = true;
    setPhotoBusy(true);
    try {
      const updated = await api.updateMe({ clear_avatar_photo: true });
      setConfirmRemovePhotoOpen(false);
      setStatusMsg('Profile photo removed.');
      onSynced?.(updated);
    } catch (err) {
      setRemovePhotoError(err instanceof Error ? err.message : 'Failed to remove profile photo.');
    } finally {
      busyRef.current = false;
      setPhotoBusy(false);
    }
  };

  const handleSubmit = async (e: FormEvent) => {
    e.preventDefault();
    if (busyRef.current) {
      return;
    }
    setError('');
    setStatusMsg('');
    busyRef.current = true;
    setSaving(true);
    try {
      const body: Parameters<typeof api.updateMe>[0] = {
        name: name.trim(),
        venmo_handle: venmoHandle.trim(),
        avatar_color: avatarColor,
      };
      if (emojiTouched || avatarEmoji.trim() !== (user.avatar_emoji ?? '').trim()) {
        body.avatar_emoji = avatarEmoji.trim();
      }
      const updated = await api.updateMe(body);
      onUpdated(updated);
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Failed to update profile.');
    } finally {
      busyRef.current = false;
      setSaving(false);
    }
  };

  const controlsDisabled = saving || photoBusy;

  return (
    <>
    <form className="form-stack" onSubmit={handleSubmit}>
      {error && (
        <div className="alert alert-danger" role="alert">
          {error}
        </div>
      )}
      {statusMsg && (
        <div className="alert" role="status" aria-live="polite">
          {statusMsg}
        </div>
      )}

      <section className="avatar-settings-card" aria-labelledby="profile-avatar-heading">
        <div className="avatar-settings-preview-row">
          <UserAvatar
            size="lg"
            decorative={false}
            user={{
              id: user.id,
              name: name || user.name,
              avatar_emoji: avatarEmoji,
              avatar_color: avatarColor,
              avatar_photo_url: previewClearsPhoto ? '' : user.avatar_photo_url,
              avatar_url: user.avatar_url,
            }}
          />
          <div className="avatar-settings-actions">
            <h2 id="profile-avatar-heading" className="notifications-title">
              Avatar
            </h2>
            <div className="flex-wrap">
              <input
                ref={fileInputRef}
                id="profile-avatar-file"
                type="file"
                accept="image/jpeg,image/png,image/webp"
                className="sr-only-file-input"
                disabled={controlsDisabled}
                onChange={(e) => void handlePhotoChange(e.target.files?.[0])}
              />
              <label htmlFor="profile-avatar-file" className="btn btn-sm">
                {photoBusy ? 'Uploading…' : 'Upload Photo'}
              </label>
              {hasPhoto && (
                <button
                  type="button"
                  className="btn btn-danger btn-sm"
                  disabled={controlsDisabled}
                  onClick={() => {
                    setRemovePhotoError('');
                    setConfirmRemovePhotoOpen(true);
                  }}
                >
                  Remove Photo
                </button>
              )}
            </div>
            <p className="hint" style={{ margin: 0 }}>
              JPEG, PNG, or WebP up to 2 MiB.
            </p>
          </div>
        </div>

        <div className="field">
          <span className="avatar-picker-label">Emoji preset</span>
          <div className="avatar-emoji-grid" role="group" aria-label="Emoji avatar presets">
            {AVATAR_EMOJI_PRESETS.map((preset) => {
              const selected = !previewClearsPhoto && !hasPhoto
                ? avatarEmoji.trim() === preset
                : avatarEmoji.trim() === preset && emojiTouched;
              return (
                <button
                  key={preset}
                  type="button"
                  className="avatar-emoji-btn"
                  aria-label={`Use ${preset} emoji`}
                  aria-pressed={selected}
                  disabled={controlsDisabled}
                  onClick={() => {
                    setAvatarEmoji(preset);
                    setEmojiTouched(true);
                    setError('');
                    setStatusMsg('');
                  }}
                >
                  <span aria-hidden="true">{preset}</span>
                </button>
              );
            })}
          </div>
          <div className="avatar-custom-emoji-row">
            <label htmlFor="profile-avatar-emoji" className="hint">
              Custom emoji
            </label>
            <input
              id="profile-avatar-emoji"
              type="text"
              className="input input-compact avatar-custom-emoji-input"
              maxLength={32}
              placeholder="e.g. 🚀"
              disabled={controlsDisabled}
              value={avatarEmoji}
              onChange={(e) => {
                setAvatarEmoji(e.target.value);
                setEmojiTouched(true);
                setError('');
                setStatusMsg('');
              }}
            />
            {avatarEmoji.trim() !== '' && (
              <button
                type="button"
                className="btn btn-ghost btn-sm"
                disabled={controlsDisabled}
                onClick={() => {
                  setAvatarEmoji('');
                  setEmojiTouched(true);
                }}
              >
                Clear
              </button>
            )}
          </div>
          {hasPhoto && previewClearsPhoto && (
            <p className="hint" style={{ margin: 0 }}>
              Saving an emoji will replace your uploaded photo.
            </p>
          )}
        </div>

        <div className="field">
          <span className="avatar-picker-label">Color</span>
          <div className="avatar-color-grid" role="group" aria-label="Avatar background color">
            {AVATAR_COLOR_PRESETS.map((preset) => (
              <button
                key={preset.hex}
                type="button"
                className={`avatar-color-swatch user-avatar-bg-${preset.hex.slice(1)}`}
                aria-label={`${preset.label} color`}
                aria-pressed={avatarColor === preset.hex}
                disabled={controlsDisabled}
                onClick={() => {
                  setAvatarColor(preset.hex);
                  setError('');
                  setStatusMsg('');
                }}
              />
            ))}
          </div>
        </div>
      </section>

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
          disabled={controlsDisabled}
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
          disabled={controlsDisabled}
          value={venmoHandle}
          onChange={(e) => setVenmoHandle(e.target.value)}
        />
      </div>

      <PushNotificationsSection userId={user.id} />

      {user.is_admin && onOpenMaintenance && (
        <section className="notifications-section" aria-labelledby="profile-admin-heading">
          <div className="notifications-row">
            <div>
              <h2 id="profile-admin-heading" className="notifications-title">
                Maintenance Mode
              </h2>
              <p className="notifications-status" role="status">
                {maintenanceEnabled ? 'Active (non-admins blocked)' : 'Off'}
              </p>
            </div>
            <button
              type="button"
              className={maintenanceEnabled ? 'btn btn-danger btn-sm' : 'btn btn-sm'}
              disabled={controlsDisabled}
              onClick={onOpenMaintenance}
            >
              {maintenanceEnabled ? 'Manage Maintenance' : 'Turn On Maintenance'}
            </button>
          </div>
          <p className="hint" style={{ margin: 0 }}>
            Global admin control: temporarily block non-admin users during upgrades.
          </p>
        </section>
      )}

      <div className="flex-between" style={{ paddingTop: '0.5rem', borderTop: '1px solid var(--color-border)' }}>
        <button type="button" className="btn btn-danger btn-sm" onClick={onLogout} disabled={controlsDisabled}>
          Sign Out
        </button>
        <div className="flex-wrap">
          <button type="button" className="btn" onClick={onCancel} disabled={controlsDisabled}>
            Cancel
          </button>
          <button type="submit" className="btn btn-primary" disabled={controlsDisabled}>
            {saving ? 'Saving…' : 'Save Profile'}
          </button>
        </div>
      </div>
    </form>
    <ConfirmDialog
      open={confirmRemovePhotoOpen && hasPhoto}
      title="Remove profile photo?"
      description="Your custom photo will be deleted and replaced with your initials or emoji avatar. You will need to re-upload it to restore it."
      confirmLabel="Remove Photo"
      confirmVariant="danger"
      busy={photoBusy}
      busyLabel="Removing…"
      error={removePhotoError}
      onConfirm={handleRemovePhoto}
      onCancel={() => {
        setConfirmRemovePhotoOpen(false);
        setRemovePhotoError('');
      }}
    />
    </>
  );
}
