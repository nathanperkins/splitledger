import { useEffect, useRef, useState, type FormEvent } from 'react';
import { api, type GroupDetailDTO } from '../../api/client';
import { currencyLabel, SUPPORTED_CURRENCIES, type SupportedCurrency } from '../../lib/money';
import { DiscardChangesDialog } from '../ui/ConfirmDialog';
import { EmojiField } from '../ui/EmojiPicker';
import { ModalDialog } from '../ui/ModalDialog';

export function CreateGroupDialog({
  open,
  onClose,
  onCreated,
}: {
  open: boolean;
  onClose: () => void;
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
        subtitle="Create a shared ledger. Add or invite members afterward in Settings → Members & Invite."
      >
        <CreateGroupForm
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
  onDirtyChange,
  onSubmittingChange,
  onCancel,
  onCreated,
}: {
  onDirtyChange: (dirty: boolean) => void;
  onSubmittingChange: (submitting: boolean) => void;
  onCancel: () => void;
  onCreated: (group: GroupDetailDTO) => void;
}) {
  const [name, setName] = useState('');
  const [icon, setIcon] = useState('🏡');
  const [currency, setCurrency] = useState<SupportedCurrency>('USD');
  const [simplifyDebts, setSimplifyDebts] = useState(true);
  const [error, setError] = useState('');
  const [submitting, setSubmitting] = useState(false);

  const isDirty = name !== '' || icon !== '🏡' || currency !== 'USD' || !simplifyDebts;

  useEffect(() => {
    onDirtyChange(isDirty);
  }, [isDirty, onDirtyChange]);

  useEffect(() => {
    onSubmittingChange(submitting);
  }, [submitting, onSubmittingChange]);

  const handleSubmit = async (e: FormEvent) => {
    e.preventDefault();
    setError('');
    if (!name.trim()) {
      setError('Group name is required.');
      return;
    }
    setSubmitting(true);
    try {
      const created = await api.createGroup({
        name: name.trim(),
        icon: icon.trim() || undefined,
        currency,
        simplify_debts: simplifyDebts,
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
          All balances and totals use this currency. Cannot be changed after adding expenses,
          settlements, recurring bills, or imports.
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
  return (
    !/selected members/i.test(message) &&
    /No SplitLedger account found|member_emails|not found/i.test(message)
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
          Format: you@example.com. Only for people who already have a SplitLedger account. To add
          someone new, invite them from Settings → Members → Invite.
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
