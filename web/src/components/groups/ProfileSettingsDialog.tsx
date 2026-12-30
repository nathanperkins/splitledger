import { useEffect, useRef, useState, type FormEvent } from 'react';
import { api, type UserDTO } from '../../api/client';
import {
  ALLOWED_AVATAR_MIME_TYPES,
  AVATAR_COLOR_PRESETS,
  AVATAR_EMOJI_PRESETS,
  MAX_AVATAR_UPLOAD_BYTES,
  sanitizeAvatarColor,
} from '../../lib/avatars';
import { ConfirmDialog, DiscardChangesDialog } from '../ui/ConfirmDialog';
import { ModalDialog } from '../ui/ModalDialog';
import { UserAvatar } from '../ui/UserAvatar';
import { PushNotificationsSection } from './PushNotificationsSection';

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
  const [avatarColor, setAvatarColor] = useState(sanitizeAvatarColor(user.avatar_color) ?? '');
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
                const selected =
                  !previewClearsPhoto && !hasPhoto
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

        <div
          className="flex-between"
          style={{ paddingTop: '0.5rem', borderTop: '1px solid var(--color-border)' }}
        >
          <button
            type="button"
            className="btn btn-danger btn-sm"
            onClick={onLogout}
            disabled={controlsDisabled}
          >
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
