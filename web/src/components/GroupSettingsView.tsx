import { useEffect, useId, useRef, useState, type FormEvent } from 'react';
import {
  api,
  ApiError,
  type GroupDetailDTO,
  type GroupMemberDTO,
  type RecurringRuleDTO,
} from '../api/client';
import type { components } from '../api/schema';
import { formatDateWithYear } from '../lib/dates';
import { splitExpenseDisplay } from '../lib/expenseLabel';
import {
  currencyLabel,
  formatMinor,
  formatNum,
  normalizeCurrency,
  SUPPORTED_CURRENCIES,
  type SupportedCurrency,
} from '../lib/money';
import {
  formatFrequencyBadge,
  formatFrequencyWeekdayLabel,
  isDayOfMonthAnchored,
} from '../lib/recurring';
import { defaultSplitRatioLabel } from './BalanceCard';
import { ConfirmDialog } from './ConfirmDialog';
import { CreateRecurringDialog } from './CreateRecurringDialog';
import { EmojiField } from './EmojiPicker';
import { ModalDialog } from './ModalDialog';
import {
  createInitialSplitDraft,
  SplitEditor,
  type SplitDraftState,
  type SplitMode,
} from './SplitEditor';
import { UserAvatar } from './UserAvatar';

type MergeStubSummaryDTO = components['schemas']['MergeStubSummaryDTO'];

const ICON_PRESETS = ['🏡', '🏠', '🏔️', '✈️', '🍽️', '🛒', '🎉', '🚗'];

interface GroupSettingsViewProps {
  group: GroupDetailDTO;
  currentUserId: string;
  hasFinancialHistory?: boolean;
  suggestedTags?: string[];
  onGroupUpdated: (group: GroupDetailDTO) => void;
  onOpenInvite: () => void;
  onOpenAddMember: () => void;
  recurringRules: RecurringRuleDTO[];
  recurringLoading: boolean;
  recurringError: string;
  onOpenRecurring: (ruleId: string, options?: { edit?: boolean }) => void;
  onStopRecurring: (rule: RecurringRuleDTO) => void;
  onRecurringCreated: () => void;
  busyRecurringIds: ReadonlySet<string>;
}

function canonicalSplitSignature(group: GroupDetailDTO): string {
  const memberIds = [...group.members].map((m) => m.id).sort();
  const participants = [...(group.default_split_config.participants ?? [])].sort();
  const percents = Object.entries(group.default_split_config.percents ?? {}).sort(([a], [b]) =>
    a.localeCompare(b),
  );
  const shares = Object.entries(group.default_split_config.shares ?? {}).sort(([a], [b]) =>
    a.localeCompare(b),
  );
  return JSON.stringify({
    id: group.id,
    mode: group.default_split_mode,
    memberIds,
    participants,
    percents,
    shares,
  });
}

function buildDefaultSplitDraft(group: GroupDetailDTO): SplitDraftState {
  return createInitialSplitDraft(group.members, group.default_split_mode as SplitMode, {
    participants: group.default_split_config.participants,
    percents: group.default_split_config.percents,
    shares: group.default_split_config.shares,
    currency: normalizeCurrency(group.currency),
  });
}

export function GroupSettingsView({
  group,
  currentUserId,
  hasFinancialHistory = false,
  suggestedTags = [],
  onGroupUpdated,
  onOpenInvite,
  onOpenAddMember,
  recurringRules,
  recurringLoading,
  recurringError,
  onOpenRecurring,
  onStopRecurring,
  onRecurringCreated,
  busyRecurringIds,
}: GroupSettingsViewProps) {
  const groupCurrency = normalizeCurrency(group.currency);
  const activeRecurring = recurringRules.filter((r) => r.active);
  const stoppedRecurring = recurringRules.filter((r) => !r.active);
  const isOwner = group.members.some((m) => m.id === currentUserId && m.role === 'owner');
  const realMembers = group.members.filter((m) => !m.is_stub);
  const [mergeStub, setMergeStub] = useState<GroupMemberDTO | null>(null);
  const [createRecurringOpen, setCreateRecurringOpen] = useState(false);

  return (
    <section className="stack-md" aria-label="Group settings">
      <GeneralSettingsCard
        key={group.id}
        group={group}
        hasFinancialHistory={hasFinancialHistory || recurringRules.length > 0}
        onGroupUpdated={onGroupUpdated}
      />

      <CategoriesSettingsCard
        key={`cats-${group.id}`}
        group={group}
        onGroupUpdated={onGroupUpdated}
      />

      <DefaultSplitSettingsCard
        key={`split-${group.id}`}
        group={group}
        onGroupUpdated={onGroupUpdated}
      />

      <section className="card stack-md" aria-labelledby="settings-members-heading">
        <div className="settings-card-header">
          <div>
            <h2 id="settings-members-heading" className="settings-heading">
              Members &amp; Invite
            </h2>
            <p className="card-meta" style={{ margin: '0.15rem 0 0' }}>
              {group.members.length} {group.members.length === 1 ? 'member' : 'members'} in {group.name}
            </p>
          </div>
          <div className="flex-wrap">
            <button
              type="button"
              className="btn btn-primary btn-sm"
              onClick={onOpenInvite}
            >
              Invite
            </button>
            <button
              type="button"
              className="btn btn-sm"
              onClick={onOpenAddMember}
            >
              + Add Member
            </button>
          </div>
        </div>

        <ul className="settings-member-list">
          {group.members.map((m) => (
            <li key={m.id} className="settings-member-row">
              <div className="settings-member-identity">
                <UserAvatar user={m} size="md" />
                <div className="settings-member-main">
                  <div className="settings-member-name">
                    <span>{m.name}</span>
                    {m.id === currentUserId && (
                      <span className="muted" style={{ fontWeight: 500 }}>
                        {' '}
                        (You)
                      </span>
                    )}
                    {m.is_stub && (
                      <span
                        className="badge badge-warn"
                        style={{ marginInlineStart: '0.4rem' }}
                        title="Placeholder member (cannot sign in)"
                      >
                        Placeholder
                      </span>
                    )}
                  </div>
                  <div className="card-meta">
                    {m.is_stub ? 'No login account (placeholder)' : m.email}
                    {m.venmo_handle ? ` · @${m.venmo_handle}` : ''}
                  </div>
                </div>
              </div>
              <div className="flex-wrap" style={{ gap: '0.4rem', alignItems: 'center' }}>
                {m.is_stub && isOwner && realMembers.length > 0 && (
                  <button
                    type="button"
                    className="btn btn-sm"
                    onClick={() => setMergeStub(m)}
                  >
                    Merge…
                  </button>
                )}
                <span
                  className={`badge ${m.role === 'owner' ? 'badge-accent' : ''}`}
                >
                  {m.role === 'owner' ? 'Owner' : 'Member'}
                </span>
              </div>
            </li>
          ))}
        </ul>
      </section>

      {mergeStub && (
        <MergeStubMemberDialog
          group={group}
          stubMember={mergeStub}
          realMembers={realMembers}
          onClose={() => setMergeStub(null)}
          onMerged={(updated) => {
            setMergeStub(null);
            onGroupUpdated(updated);
          }}
        />
      )}

      <section
        id="recurring-bills-section"
        className="card stack-sm"
        aria-labelledby="recurring-bills-heading"
        tabIndex={-1}
      >
        <div className="flex-between">
          <h2 id="recurring-bills-heading" className="settings-heading">
            Recurring Bills
          </h2>
          <div className="flex-wrap" style={{ gap: '0.5rem', alignItems: 'center' }}>
            <span className="hint tabular">
              {activeRecurring.length} active
            </span>
            <button
              type="button"
              className="btn btn-primary btn-sm"
              onClick={() => setCreateRecurringOpen(true)}
            >
              + New Recurring Bill
            </button>
          </div>
        </div>

        {recurringError && (
          <div className="alert alert-danger" role="alert">
            {recurringError}
          </div>
        )}

        {recurringLoading && recurringRules.length === 0 ? (
          <p className="muted" style={{ margin: 0, fontSize: '0.85rem' }}>
            Loading recurring bills…
          </p>
        ) : activeRecurring.length === 0 ? (
          <p className="muted" style={{ margin: 0, fontSize: '0.85rem' }}>
            No active recurring bills yet. Click &ldquo;+ New Recurring Bill&rdquo; above or check &ldquo;Repeat&rdquo; when adding an expense to schedule one.
          </p>
        ) : (
          <div className="recurring-list">
            {activeRecurring.map((rule) => {
              const busy = busyRecurringIds.has(rule.id);
              const showAnchorDay = isDayOfMonthAnchored(rule.frequency);
              const weekdayLabel = !showAnchorDay
                ? formatFrequencyWeekdayLabel(rule.frequency, rule.next_run_date)
                : '';
              const { primary, secondary } = splitExpenseDisplay(rule.payee, rule.description);
              const ruleLabel = secondary ? `${primary} — ${secondary}` : primary;
              return (
                <div key={rule.id} className="recurring-row recurring-row-clickable">
                  <button
                    type="button"
                    className="recurring-row-main recurring-row-trigger"
                    onClick={() => onOpenRecurring(rule.id)}
                  >
                    <div className="card-title-row">
                      <span>
                        <span aria-hidden="true">{rule.icon || '🔁'}</span>{' '}
                        {primary}
                        {secondary && <span className="card-meta" style={{ fontWeight: 500 }}> · {secondary}</span>}
                      </span>
                      <span className="badge">{formatFrequencyBadge(rule.frequency)}</span>
                      {rule.is_due && (
                        <span className="badge badge-accent">Due now</span>
                      )}
                      {rule.instance_count > 0 && (
                        <span className="badge tabular">{rule.instance_count} linked</span>
                      )}
                      {rule.category && (
                        <span className="badge badge-category">{rule.category}</span>
                      )}
                    </div>
                    <div className="card-meta">
                      {formatMinor(rule.amount_minor, groupCurrency)} · Paid by {rule.paid_by_name}
                      {showAnchorDay
                        ? ` · Day ${rule.day_of_month}`
                        : weekdayLabel
                          ? ` · ${weekdayLabel}`
                          : ''}{' '}
                      · Next: {formatDateWithYear(rule.next_run_date)}
                    </div>
                  </button>
                  <div className="recurring-row-actions">
                    <button
                      type="button"
                      className="btn btn-sm"
                      aria-label={`Edit ${ruleLabel}`}
                      onClick={(e) => {
                        e.stopPropagation();
                        onOpenRecurring(rule.id, { edit: true });
                      }}
                    >
                      Edit
                    </button>
                    <button
                      type="button"
                      className="btn btn-danger btn-sm"
                      disabled={busy}
                      onClick={(e) => {
                        e.stopPropagation();
                        onStopRecurring(rule);
                      }}
                    >
                      {busy ? 'Stopping…' : 'Stop repeating'}
                    </button>
                  </div>
                </div>
              );
            })}
          </div>
        )}

        {stoppedRecurring.length > 0 && (
          <div className="recurring-stopped-section stack-sm">
            <h3 className="recurring-stopped-heading">
              Stopped Recurring Bills ({stoppedRecurring.length})
            </h3>
            <div className="recurring-list">
              {stoppedRecurring.map((rule) => {
                const { primary, secondary } = splitExpenseDisplay(rule.payee, rule.description);
                return (
                  <button
                    key={rule.id}
                    type="button"
                    className="recurring-stopped-row recurring-row-trigger"
                    onClick={() => onOpenRecurring(rule.id)}
                  >
                    <div className="card-title-row">
                      <span>
                        <span aria-hidden="true">{rule.icon || '🔁'}</span>{' '}
                        {primary}
                        {secondary && <span className="card-meta" style={{ fontWeight: 500 }}> · {secondary}</span>}
                      </span>
                      <span className="badge badge-warn">Stopped</span>
                      <span className="badge">{formatFrequencyBadge(rule.frequency)}</span>
                      {rule.instance_count > 0 && (
                        <span className="badge tabular">{rule.instance_count} linked</span>
                      )}
                    </div>
                    <div className="card-meta">
                      {formatMinor(rule.amount_minor, groupCurrency)} · Paid by {rule.paid_by_name}
                    </div>
                  </button>
                );
              })}
            </div>
          </div>
        )}
      </section>

      <CreateRecurringDialog
        open={createRecurringOpen}
        onClose={() => setCreateRecurringOpen(false)}
        groupId={group.id}
        groupCurrency={groupCurrency}
        defaultSplitLabel={defaultSplitRatioLabel(group)}
        members={group.members}
        groupCategories={group.categories}
        suggestedTags={suggestedTags}
        currentUserId={currentUserId}
        onCreated={() => {
          setCreateRecurringOpen(false);
          onRecurringCreated();
        }}
      />
    </section>
  );
}

function GeneralSettingsCard({
  group,
  hasFinancialHistory,
  onGroupUpdated,
}: {
  group: GroupDetailDTO;
  hasFinancialHistory: boolean;
  onGroupUpdated: (group: GroupDetailDTO) => void;
}) {
  const nameId = useId();
  const iconId = useId();
  const iconHintId = useId();
  const currencyId = useId();
  const currencyHintId = useId();
  const simplifyId = useId();
  const simplifyHintId = useId();
  const nameInputRef = useRef<HTMLInputElement>(null);
  const mountedRef = useRef(true);
  const savingRef = useRef(false);

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);

  const initialCurrency = normalizeCurrency(group.currency);
  const [baseline, setBaseline] = useState(() => ({
    name: group.name,
    icon: group.icon,
    currency: initialCurrency,
    simplifyDebts: group.simplify_debts,
  }));
  const [name, setName] = useState(group.name);
  const [icon, setIcon] = useState(group.icon);
  const [currency, setCurrency] = useState<SupportedCurrency>(initialCurrency);
  const [currencyLocked, setCurrencyLocked] = useState(hasFinancialHistory);
  const [simplifyDebts, setSimplifyDebts] = useState(group.simplify_debts);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState('');
  const [savedMsg, setSavedMsg] = useState('');
  const [nameInvalid, setNameInvalid] = useState(false);

  useEffect(() => {
    if (hasFinancialHistory) {
      setCurrencyLocked(true);
      setCurrency(baseline.currency);
    }
  }, [hasFinancialHistory, baseline.currency]);

  const isDirty =
    name !== baseline.name ||
    icon !== baseline.icon ||
    currency !== baseline.currency ||
    simplifyDebts !== baseline.simplifyDebts;

  // Sync external updates only when the user does not have unsaved local edits.
  useEffect(() => {
    const serverCurrency = normalizeCurrency(group.currency);
    const serverChanged =
      group.name !== baseline.name ||
      group.icon !== baseline.icon ||
      serverCurrency !== baseline.currency ||
      group.simplify_debts !== baseline.simplifyDebts;
    if (!serverChanged) {
      return;
    }
    const next = {
      name: group.name,
      icon: group.icon,
      currency: serverCurrency,
      simplifyDebts: group.simplify_debts,
    };
    if (!isDirty) {
      setBaseline(next);
      setName(next.name);
      setIcon(next.icon);
      setCurrency(next.currency);
      setSimplifyDebts(next.simplifyDebts);
    }
  }, [group.name, group.icon, group.currency, group.simplify_debts, baseline, isDirty]);

  const handleSubmit = async (e: FormEvent) => {
    e.preventDefault();
    if (savingRef.current) {
      return;
    }
    setError('');
    setSavedMsg('');
    const trimmedName = name.trim();
    if (!trimmedName) {
      setNameInvalid(true);
      setError('Group name is required.');
      nameInputRef.current?.focus();
      return;
    }
    setNameInvalid(false);
    savingRef.current = true;
    setSaving(true);
    try {
      const updated = await api.updateGroup(group.id, {
        name: trimmedName,
        icon: icon.trim(),
        currency: currency !== baseline.currency ? currency : undefined,
        simplify_debts: simplifyDebts,
      });
      if (!mountedRef.current) {
        return;
      }
      const next = {
        name: updated.name,
        icon: updated.icon,
        currency: normalizeCurrency(updated.currency),
        simplifyDebts: updated.simplify_debts,
      };
      setBaseline(next);
      setName(next.name);
      setIcon(next.icon);
      setCurrency(next.currency);
      setSimplifyDebts(next.simplifyDebts);
      setSavedMsg('Changes saved.');
      onGroupUpdated(updated);
    } catch (err) {
      if (!mountedRef.current) {
        return;
      }
      if (err instanceof ApiError && err.status === 409) {
        setCurrencyLocked(true);
        setCurrency(baseline.currency);
        setError(
          err.message ||
            'Primary currency cannot be changed after expenses, settlements, or imports exist.',
        );
      } else {
        setError(err instanceof Error ? err.message : 'Failed to save group settings.');
      }
    } finally {
      savingRef.current = false;
      if (mountedRef.current) {
        setSaving(false);
      }
    }
  };

  return (
    <section className="card stack-md" aria-labelledby="settings-general-heading">
      <div>
        <h2 id="settings-general-heading" className="settings-heading">
          General
        </h2>
        <p className="card-meta" style={{ margin: '0.15rem 0 0' }}>
          Update your group&apos;s name, icon, and debt simplification rule.
        </p>
      </div>

      <form
        className="form-stack"
        aria-labelledby="settings-general-heading"
        noValidate
        onSubmit={handleSubmit}
      >
        {error && (
          <div className="alert alert-danger" role="alert">
            {error}
          </div>
        )}

        <div className="form-row-2 settings-general-grid">
          <div className="field">
            <label htmlFor={nameId}>Group name</label>
            <input
              ref={nameInputRef}
              id={nameId}
              name="name"
              type="text"
              className="input"
              maxLength={120}
              required
              aria-invalid={nameInvalid}
              value={name}
              onChange={(e) => {
                setName(e.target.value);
                setNameInvalid(false);
                setError('');
                setSavedMsg('');
              }}
            />
          </div>

          <EmojiField
            id={iconId}
            name="icon"
            label="Icon (emoji)"
            value={icon}
            placeholder="Optional"
            maxLength={32}
            mode="expense"
            describedby={iconHintId}
            hint={
              <span id={iconHintId} className="hint">
                Leave blank to remove the icon.
              </span>
            }
            onChange={(next) => {
              setIcon(next);
              setSavedMsg('');
            }}
          />
        </div>

        <div className="emoji-preset-row" role="group" aria-label="Quick icon presets">
          {ICON_PRESETS.map((preset) => (
            <button
              key={preset}
              type="button"
              className="chip emoji-preset-btn"
              aria-label={`Use icon ${preset}`}
              aria-pressed={icon.trim() === preset}
              onClick={() => {
                setIcon(preset);
                setSavedMsg('');
              }}
            >
              <span aria-hidden="true">{preset}</span>
            </button>
          ))}
          {icon.trim() !== '' && (
            <button
              type="button"
              className="btn btn-ghost btn-sm"
              onClick={() => {
                setIcon('');
                setSavedMsg('');
              }}
            >
              Clear
            </button>
          )}
        </div>

        <div className="field">
          <label htmlFor={currencyId}>Primary currency</label>
          <select
            id={currencyId}
            name="currency"
            className="input"
            value={currency}
            disabled={currencyLocked}
            aria-describedby={currencyHintId}
            onChange={(e) => {
              setCurrency(e.target.value as SupportedCurrency);
              setError('');
              setSavedMsg('');
            }}
          >
            {SUPPORTED_CURRENCIES.map((code) => (
              <option key={code} value={code}>
                {currencyLabel(code)}
              </option>
            ))}
          </select>
          <span id={currencyHintId} className="hint">
            {currencyLocked
              ? 'Primary currency is locked because this group has expenses, settlements, recurring bills, or import history.'
              : 'All balances and totals use this currency. Can only be changed before any financial history is added.'}
          </span>
        </div>

        <label className="settings-toggle-row" htmlFor={simplifyId}>
          <input
            id={simplifyId}
            name="simplify_debts"
            type="checkbox"
            checked={simplifyDebts}
            aria-describedby={simplifyHintId}
            onChange={(e) => {
              setSimplifyDebts(e.target.checked);
              setSavedMsg('');
            }}
          />
          <span className="settings-toggle-copy">
            <strong>Simplify Debts</strong>
            <span id={simplifyHintId} className="hint">
              Minimizes the number of settlement transfers when 3+ members split expenses.
            </span>
          </span>
        </label>

        <div className="settings-status-row">
          <div className="settings-saved-status" role="status" aria-live="polite">
            {savedMsg}
          </div>
          <button type="submit" className="btn btn-primary" disabled={saving}>
            {saving ? 'Saving…' : 'Save Changes'}
          </button>
        </div>
      </form>
    </section>
  );
}

function DefaultSplitSettingsCard({
  group,
  onGroupUpdated,
}: {
  group: GroupDetailDTO;
  onGroupUpdated: (group: GroupDetailDTO) => void;
}) {
  const mountedRef = useRef(true);
  const savingRef = useRef(false);

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);

  const serverSig = canonicalSplitSignature(group);
  const [baselineSig, setBaselineSig] = useState(serverSig);
  const [dirty, setDirty] = useState(false);
  const [draft, setDraft] = useState<SplitDraftState>(() => buildDefaultSplitDraft(group));
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState('');
  const [savedMsg, setSavedMsg] = useState('');

  // Re-initialize draft when server config or member list changes and user has no unsaved edits.
  useEffect(() => {
    if (serverSig !== baselineSig && !dirty) {
      setBaselineSig(serverSig);
      setDraft(buildDefaultSplitDraft(group));
    }
  }, [serverSig, baselineSig, dirty, group]);

  const handleDraftChange = (next: SplitDraftState) => {
    setDraft(next);
    setDirty(true);
    setError('');
    setSavedMsg('');
  };

  const handleSubmit = async (e: FormEvent) => {
    e.preventDefault();
    if (savingRef.current) {
      return;
    }
    setError('');
    setSavedMsg('');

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
        setError(`Percentages must sum to 100% (currently ${formatNum(sum)}%).`);
        return;
      }
      config.percents = percents;
    } else {
      const shares: Record<string, number> = {};
      let sum = 0;
      for (const m of group.members) {
        const v = Number(draft.shares[m.id] ?? '0');
        if (!Number.isFinite(v) || v < 0) {
          setError('Share weights must be non-negative numbers.');
          return;
        }
        if (v > 0) {
          shares[m.id] = v;
          sum += v;
        }
      }
      if (sum <= 0) {
        setError('Enter at least one positive share weight.');
        return;
      }
      config.shares = shares;
    }

    savingRef.current = true;
    setSaving(true);
    try {
      const updated = await api.updateDefaultSplit(group.id, {
        default_split_mode: mode,
        default_split_config: config,
      });
      if (!mountedRef.current) {
        return;
      }
      setBaselineSig(canonicalSplitSignature(updated));
      setDraft(buildDefaultSplitDraft(updated));
      setDirty(false);
      setSavedMsg('Default split saved.');
      onGroupUpdated(updated);
    } catch (err) {
      if (!mountedRef.current) {
        return;
      }
      setError(err instanceof Error ? err.message : 'Failed to save default split.');
    } finally {
      savingRef.current = false;
      if (mountedRef.current) {
        setSaving(false);
      }
    }
  };

  return (
    <section className="card stack-md" aria-labelledby="settings-default-split-heading">
      <div>
        <h2 id="settings-default-split-heading" className="settings-heading">
          Default Split
        </h2>
        <p className="card-meta" style={{ margin: '0.15rem 0 0' }}>
          Pre-applied when adding new expenses, scanning receipts, or importing statements.
        </p>
      </div>

      <form
        className="form-stack"
        aria-labelledby="settings-default-split-heading"
        noValidate
        onSubmit={handleSubmit}
      >
        {error && (
          <div className="alert alert-danger" role="alert">
            {error}
          </div>
        )}

        <div className="alert alert-warn" style={{ margin: 0 }}>
          Non-retroactive rule: updating the default split affects only future expenses — existing open and settled expenses are never altered.
        </div>

        <SplitEditor
          members={group.members}
          draft={draft}
          onChange={handleDraftChange}
          amountMinor={10000}
          currency={normalizeCurrency(group.currency)}
          allowedModes={['equal', 'percent', 'shares']}
          idPrefix="settings-default-split"
        />

        <div className="settings-status-row">
          <div className="settings-saved-status" role="status" aria-live="polite">
            {savedMsg}
          </div>
          <button type="submit" className="btn btn-primary" disabled={saving}>
            {saving ? 'Saving…' : 'Save Default'}
          </button>
        </div>
      </form>
    </section>
  );
}

const MAX_GROUP_CATEGORIES = 50;
const MAX_CATEGORY_RUNES = 40;

function hasControlChar(raw: string): boolean {
  for (let i = 0; i < raw.length; i += 1) {
    const code = raw.charCodeAt(i);
    if ((code >= 0x00 && code <= 0x1f) || (code >= 0x7f && code <= 0x9f)) {
      return true;
    }
  }
  return false;
}

function CategoriesSettingsCard({
  group,
  onGroupUpdated,
}: {
  group: GroupDetailDTO;
  onGroupUpdated: (group: GroupDetailDTO) => void;
}) {
  const inputId = useId();
  const hintId = useId();
  const inputRef = useRef<HTMLInputElement>(null);
  const mountedRef = useRef(true);
  const savingRef = useRef(false);

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);

  const [newCategory, setNewCategory] = useState('');
  const [inputInvalid, setInputInvalid] = useState(false);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState('');
  const [savedMsg, setSavedMsg] = useState('');
  const [pendingRemoveCategory, setPendingRemoveCategory] = useState<string | null>(null);
  const [removeCategoryError, setRemoveCategoryError] = useState('');

  const categories = group.categories.length > 0 ? group.categories : ['Other'];

  const persistCategories = async (
    nextList: string[],
    successMessage: string,
    reportError: (msg: string) => void = setError,
  ): Promise<boolean> => {
    if (savingRef.current) {
      return false;
    }
    savingRef.current = true;
    setSaving(true);
    setError('');
    setSavedMsg('');
    try {
      const updated = await api.updateGroup(group.id, {
        categories: nextList,
      });
      if (!mountedRef.current) {
        return true;
      }
      setSavedMsg(successMessage);
      onGroupUpdated(updated);
      return true;
    } catch (err) {
      if (!mountedRef.current) {
        return false;
      }
      reportError(
        err instanceof Error ? err.message : 'Failed to update categories.',
      );
      return false;
    } finally {
      savingRef.current = false;
      if (mountedRef.current) {
        setSaving(false);
      }
    }
  };

  const handleAdd = async (e: FormEvent) => {
    e.preventDefault();
    if (savingRef.current) {
      return;
    }
    setError('');
    setSavedMsg('');
    if (hasControlChar(newCategory)) {
      setInputInvalid(true);
      setError('Category name must not contain control characters.');
      inputRef.current?.focus();
      return;
    }
    const cleaned = newCategory.trim().replace(/\s+/g, ' ');
    if (!cleaned) {
      setInputInvalid(true);
      setError('Enter a category name to add.');
      inputRef.current?.focus();
      return;
    }
    if (Array.from(cleaned).length > MAX_CATEGORY_RUNES) {
      setInputInvalid(true);
      setError(`Category name must be at most ${MAX_CATEGORY_RUNES} characters.`);
      inputRef.current?.focus();
      return;
    }
    if (categories.some((c) => c.toLowerCase() === cleaned.toLowerCase())) {
      setInputInvalid(true);
      setError(`Category "${cleaned}" already exists in this group.`);
      inputRef.current?.focus();
      return;
    }
    if (categories.length >= MAX_GROUP_CATEGORIES) {
      setInputInvalid(true);
      setError(`A group can have at most ${MAX_GROUP_CATEGORIES} categories.`);
      inputRef.current?.focus();
      return;
    }

    setInputInvalid(false);
    // Insert custom categories right before "Other" when "Other" is last so "Other" stays at the end.
    const otherIdx = categories.findIndex((c) => c.toLowerCase() === 'other');
    const nextList =
      otherIdx === categories.length - 1
        ? [...categories.slice(0, otherIdx), cleaned, categories[otherIdx]]
        : [...categories, cleaned];
    const ok = await persistCategories(nextList, `Added category "${cleaned}".`);
    if (ok && mountedRef.current) {
      setNewCategory('');
    }
  };

  const handleRemove = async (target: string) => {
    if (target.toLowerCase() === 'other') {
      return;
    }
    setRemoveCategoryError('');
    const nextList = categories.filter((c) => c !== target);
    const ok = await persistCategories(
      nextList,
      `Removed category "${target}".`,
      setRemoveCategoryError,
    );
    if (ok && mountedRef.current) {
      setPendingRemoveCategory(null);
      setRemoveCategoryError('');
    }
  };

  return (
    <section className="card stack-md" aria-labelledby="settings-categories-heading">
      <div className="flex-between" style={{ alignItems: 'flex-start', flexWrap: 'nowrap' }}>
        <div style={{ minWidth: 0 }}>
          <h2 id="settings-categories-heading" className="settings-heading">
            Categories
          </h2>
          <p className="card-meta" style={{ margin: '0.15rem 0 0' }}>
            Every expense belongs to one exclusive category alongside optional freeform #tags. Removing a category preserves it on older expenses.
          </p>
        </div>
        <span className="hint tabular" style={{ flexShrink: 0 }}>
          {categories.length}/{MAX_GROUP_CATEGORIES}
        </span>
      </div>

      {error && (
        <div className="alert alert-danger" role="alert">
          {error}
        </div>
      )}

      <ul className="settings-category-list" role="list" aria-label="Group categories">
        {categories.map((cat) => {
          const isOther = cat.toLowerCase() === 'other';
          return (
            <li key={cat} className="settings-category-chip">
              <span className="settings-category-name">{cat}</span>
              {isOther ? (
                <span className="settings-category-default">default</span>
              ) : (
                <button
                  type="button"
                  className="settings-category-remove"
                  aria-label={`Remove ${cat} category`}
                  disabled={saving}
                  onClick={() => {
                    setRemoveCategoryError('');
                    setPendingRemoveCategory(cat);
                  }}
                >
                  <span aria-hidden="true">×</span>
                </button>
              )}
            </li>
          );
        })}
      </ul>

      <form
        className="form-stack"
        aria-labelledby="settings-categories-heading"
        noValidate
        onSubmit={handleAdd}
      >
        <div className="settings-category-add-row">
          <div className="field" style={{ flex: '1 1 14rem' }}>
            <label htmlFor={inputId}>Add Category</label>
            <input
              ref={inputRef}
              id={inputId}
              name="category"
              type="text"
              className="input"
              maxLength={MAX_CATEGORY_RUNES}
              placeholder="e.g. Pets, Childcare, Subscriptions"
              aria-invalid={inputInvalid}
              aria-describedby={hintId}
              disabled={saving}
              value={newCategory}
              onChange={(e) => {
                setNewCategory(e.target.value);
                setInputInvalid(false);
                setError('');
                setSavedMsg('');
              }}
            />
            <span id={hintId} className="hint">
              1–{MAX_CATEGORY_RUNES} characters. &ldquo;Other&rdquo; is always kept as the fallback.
            </span>
          </div>
          <button
            type="submit"
            className="btn btn-primary settings-category-add-btn"
            disabled={saving}
          >
            {saving ? 'Saving…' : '+ Add Category'}
          </button>
        </div>

        <div className="settings-saved-status" role="status" aria-live="polite">
          {savedMsg}
        </div>
      </form>

      <ConfirmDialog
        open={pendingRemoveCategory !== null}
        title="Remove category?"
        description={
          pendingRemoveCategory ? (
            <>
              Remove <strong>{pendingRemoveCategory}</strong> from this group&apos;s category list?
              Existing expenses keep their label as archived, and you can re-add the category later.
            </>
          ) : null
        }
        confirmLabel="Remove Category"
        confirmVariant="danger"
        busy={saving}
        busyLabel="Removing…"
        error={removeCategoryError}
        onConfirm={() => {
          if (pendingRemoveCategory) {
            void handleRemove(pendingRemoveCategory);
          }
        }}
        onCancel={() => {
          setPendingRemoveCategory(null);
          setRemoveCategoryError('');
        }}
      />
    </section>
  );
}

interface MergeStubMemberDialogProps {
  group: GroupDetailDTO;
  stubMember: GroupMemberDTO;
  realMembers: GroupMemberDTO[];
  onClose: () => void;
  onMerged: (updated: GroupDetailDTO) => void;
}

function MergeStubMemberDialog({
  group,
  stubMember,
  realMembers,
  onClose,
  onMerged,
}: MergeStubMemberDialogProps) {
  const selectId = useId();
  const [targetUserId, setTargetUserId] = useState(realMembers[0]?.id ?? '');
  const [preview, setPreview] = useState<MergeStubSummaryDTO | null>(null);
  const [previewError, setPreviewError] = useState('');
  const [loadingPreview, setLoadingPreview] = useState(true);
  const [submitting, setSubmitting] = useState(false);
  const [submitError, setSubmitError] = useState('');

  useEffect(() => {
    let active = true;
    setLoadingPreview(true);
    setPreviewError('');
    api
      .previewMergeStubMember(group.id, stubMember.id)
      .then((res) => {
        if (active) {
          setPreview(res);
        }
      })
      .catch((err) => {
        if (active) {
          setPreviewError(err instanceof Error ? err.message : 'Failed to load merge preview');
        }
      })
      .finally(() => {
        if (active) {
          setLoadingPreview(false);
        }
      });
    return () => {
      active = false;
    };
  }, [group.id, stubMember.id]);

  const targetMember = realMembers.find((m) => m.id === targetUserId) ?? null;

  const handleSubmit = async (e: FormEvent) => {
    e.preventDefault();
    if (!targetUserId || submitting) {
      return;
    }
    setSubmitting(true);
    setSubmitError('');
    try {
      const res = await api.mergeStubMember(group.id, {
        stub_user_id: stubMember.id,
        target_user_id: targetUserId,
      });
      onMerged(res.group);
    } catch (err) {
      setSubmitError(err instanceof Error ? err.message : 'Failed to merge placeholder member');
      setSubmitting(false);
    }
  };

  const summaryItems = preview
    ? [
        { label: 'Expenses (payer/creator)', count: preview.expenses_updated },
        { label: 'Expense splits', count: preview.splits_updated },
        { label: 'Settlements', count: preview.settlements_updated },
        { label: 'Refunds', count: preview.refunds_updated },
        { label: 'Recurring rules', count: preview.recurring_updated },
        { label: 'Comments', count: preview.comments_updated },
        { label: 'Reactions', count: preview.reactions_updated },
        { label: 'Draft rows', count: preview.draft_rows_updated },
        { label: 'Checkpoints', count: preview.checkpoints_updated },
        { label: 'Adjustments', count: preview.adjustments_updated },
        { label: 'Attachments', count: preview.attachments_updated },
      ].filter((item) => item.count > 0)
    : [];

  return (
    <ModalDialog
      open
      onClose={onClose}
      dirty={submitting}
      onCloseRequest={() => {
        if (!submitting) {
          onClose();
        }
      }}
      title={`Merge "${stubMember.name}"`}
      subtitle={`Reassign this placeholder member's records in ${group.name} to a real account`}
    >
      <form className="stack-md" onSubmit={handleSubmit}>
        <div className="field">
          <label htmlFor={selectId}>Merge into member</label>
          <select
            id={selectId}
            className="input"
            value={targetUserId}
            onChange={(e) => setTargetUserId(e.target.value)}
            disabled={submitting}
            required
          >
            {realMembers.map((m) => (
              <option key={m.id} value={m.id}>
                {m.name} ({m.email})
              </option>
            ))}
          </select>
        </div>

        <div className="card" style={{ padding: '0.75rem' }}>
          {loadingPreview ? (
            <p className="hint" style={{ margin: 0 }}>
              Checking records to reassign…
            </p>
          ) : previewError ? (
            <div className="alert alert-danger" role="alert" style={{ margin: 0 }}>
              {previewError}
            </div>
          ) : summaryItems.length === 0 ? (
            <p className="hint" style={{ margin: 0 }}>
              No ledger records reference this placeholder member in {group.name}.
            </p>
          ) : (
            <div className="stack-sm">
              <strong style={{ fontSize: '0.88rem' }}>Records to reassign in {group.name}:</strong>
              <ul style={{ margin: 0, paddingInlineStart: '1.2rem' }} className="card-meta">
                {summaryItems.map((item) => (
                  <li key={item.label}>
                    {item.count} {item.label.toLowerCase()}
                  </li>
                ))}
              </ul>
            </div>
          )}
        </div>

        <div className="alert alert-warn">
          This action cannot be undone. All references to <strong>{stubMember.name}</strong> in{' '}
          <strong>{group.name}</strong> will be reassigned to{' '}
          <strong>{targetMember?.name ?? 'the selected member'}</strong>, their shares on any shared
          expenses will be combined, and the placeholder account will be deleted if no other groups
          reference it.
        </div>

        {submitError && (
          <div className="alert alert-danger" role="alert">
            {submitError}
          </div>
        )}

        <div className="flex-wrap" style={{ justifyContent: 'flex-end', gap: '0.5rem' }}>
          <button type="button" className="btn" onClick={onClose} disabled={submitting}>
            Cancel
          </button>
          <button type="submit" className="btn btn-primary" disabled={submitting || !targetUserId}>
            {submitting ? 'Merging…' : 'Confirm Merge'}
          </button>
        </div>
      </form>
    </ModalDialog>
  );
}
