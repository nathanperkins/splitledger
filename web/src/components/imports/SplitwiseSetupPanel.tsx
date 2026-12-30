import { useId, useMemo, useState } from 'react';
import type {
  GroupDetailDTO,
  SplitwiseInspectResponse,
  SplitwiseMemberMappingAction,
} from '../../api/client';
import { formatDateWithYear } from '../../lib/dates';

interface SplitwiseSetupPanelProps {
  group: GroupDetailDTO;
  currentUserId: string;
  file: File;
  inspected: SplitwiseInspectResponse;
  busy: boolean;
  error: string;
  onCancel: () => void;
  onSubmit: (params: {
    splitwiseGroupId: number;
    friendUserIds: number[];
    memberMappings: Record<string, SplitwiseMemberMappingAction>;
    dateFrom: string;
    dateTo: string;
    includeSettlements: boolean;
    includeOpeningBalance: boolean;
  }) => void;
}

const CREATE_STUB_VALUE = '__create_stub__';
const SKIP_VALUE = '__skip__';

function nextDayISO(isoDate: string): string {
  const m = /^(\d{4})-(\d{2})-(\d{2})$/.exec(isoDate.trim());
  if (!m) {
    return isoDate;
  }
  const d = new Date(Date.UTC(Number(m[1]), Number(m[2]) - 1, Number(m[3])));
  d.setUTCDate(d.getUTCDate() + 1);
  return d.toISOString().slice(0, 10);
}

interface MemberMappingState {
  choice: string; // existing user_id, CREATE_STUB_VALUE, or SKIP_VALUE
  stubName: string;
}

export function SplitwiseSetupPanel({
  group,
  currentUserId,
  file,
  inspected,
  busy,
  error,
  onCancel,
  onSubmit,
}: SplitwiseSetupPanelProps) {
  const panelHeadingId = useId();
  const groupSelectId = useId();
  const dateFromId = useId();
  const dateToId = useId();
  const includeSettlementsId = useId();
  const includeOpeningId = useId();

  const [selectedGroupId, setSelectedGroupId] = useState<number>(() => {
    const firstNonEmpty = inspected.groups.find((g) => g.expense_count + g.settlement_count > 0);
    return (firstNonEmpty ?? inspected.groups[0])?.splitwise_group_id ?? 0;
  });
  const [selectedFriendIds, setSelectedFriendIds] = useState<number[]>([]);
  const [dateFrom, setDateFrom] = useState('');
  const [dateTo, setDateTo] = useState('');
  const [includeSettlements, setIncludeSettlements] = useState(true);
  const [includeOpeningBalance, setIncludeOpeningBalance] = useState(true);
  const [validationError, setValidationError] = useState('');

  const selectedGroup = useMemo(
    () =>
      inspected.groups.find((g) => g.splitwise_group_id === selectedGroupId) ?? inspected.groups[0],
    [inspected.groups, selectedGroupId],
  );

  const [mappings, setMappings] = useState<Record<string, MemberMappingState>>(() => {
    const initial: Record<string, MemberMappingState> = {};
    for (const g of inspected.groups) {
      for (const m of g.members) {
        const key = String(m.splitwise_user_id);
        if (initial[key]) {
          continue;
        }
        const suggested = inspected.suggested_member_map[key];
        initial[key] = {
          choice: suggested || CREATE_STUB_VALUE,
          stubName: m.name,
        };
      }
    }
    return initial;
  });

  // For non-group expenses with friend filters, only show self + selected friends in mapping table.
  const visibleMembers = useMemo(() => {
    if (!selectedGroup) {
      return [];
    }
    if (selectedGroup.splitwise_group_id === 0 && selectedFriendIds.length > 0) {
      const selfId = inspected.current_user?.splitwise_user_id;
      const fset = new Set(selectedFriendIds);
      return selectedGroup.members.filter(
        (m) => m.splitwise_user_id === selfId || fset.has(m.splitwise_user_id),
      );
    }
    return selectedGroup.members;
  }, [selectedGroup, selectedFriendIds, inspected.current_user]);

  const latestSettlementDate = useMemo(() => {
    if (!selectedGroup) {
      return '';
    }
    if (
      selectedGroup.splitwise_group_id === 0 &&
      selectedFriendIds.length > 0 &&
      selectedGroup.friends
    ) {
      const fset = new Set(selectedFriendIds);
      let latest = '';
      for (const f of selectedGroup.friends) {
        if (fset.has(f.splitwise_user_id) && f.latest_settlement_date) {
          if (!latest || f.latest_settlement_date > latest) {
            latest = f.latest_settlement_date;
          }
        }
      }
      return latest;
    }
    return selectedGroup.latest_settlement_date ?? '';
  }, [selectedGroup, selectedFriendIds]);

  const handleGroupChange = (nextGroupId: number) => {
    setSelectedGroupId(nextGroupId);
    setSelectedFriendIds([]);
    setDateFrom('');
    setDateTo('');
    setValidationError('');
  };

  const toggleFriend = (friendId: number) => {
    setSelectedFriendIds((prev) =>
      prev.includes(friendId) ? prev.filter((id) => id !== friendId) : [...prev, friendId],
    );
    setValidationError('');
  };

  const updateMapping = (swId: string, patch: Partial<MemberMappingState>) => {
    setMappings((prev) => ({
      ...prev,
      [swId]: {
        choice: prev[swId]?.choice ?? CREATE_STUB_VALUE,
        stubName: prev[swId]?.stubName ?? '',
        ...patch,
      },
    }));
    setValidationError('');
  };

  const handleCreateDraft = () => {
    if (!selectedGroup) {
      setValidationError('No Splitwise groups or expenses were found in this export.');
      return;
    }
    const payloadMappings: Record<string, SplitwiseMemberMappingAction> = {};
    for (const m of visibleMembers) {
      const key = String(m.splitwise_user_id);
      const st = mappings[key] ?? { choice: CREATE_STUB_VALUE, stubName: m.name };
      if (st.choice === SKIP_VALUE) {
        payloadMappings[key] = { action: 'skip' };
      } else if (st.choice === CREATE_STUB_VALUE) {
        const trimmed = st.stubName.trim();
        if (!trimmed) {
          setValidationError(`Enter a display name for placeholder member "${m.name}".`);
          return;
        }
        payloadMappings[key] = { action: 'create_stub', name: trimmed };
      } else {
        payloadMappings[key] = { action: 'map', user_id: st.choice };
      }
    }
    if (dateFrom && dateTo && dateFrom > dateTo) {
      setValidationError('From date must not be after To date.');
      return;
    }
    setValidationError('');
    onSubmit({
      splitwiseGroupId: selectedGroup.splitwise_group_id,
      friendUserIds: selectedGroup.splitwise_group_id === 0 ? selectedFriendIds : [],
      memberMappings: payloadMappings,
      dateFrom,
      dateTo,
      includeSettlements,
      includeOpeningBalance,
    });
  };

  const displayError = validationError || error;

  return (
    <section className="card stack-md splitwise-setup-card" aria-labelledby={panelHeadingId}>
      <div className="splitwise-setup-header">
        <div style={{ minWidth: 0 }}>
          <h3 id={panelHeadingId} className="import-heading">
            Splitwise JSON Import Setup
          </h3>
          <p className="hint" style={{ margin: '0.15rem 0 0' }}>
            {file.name} · Choose a Splitwise group, map members, and review options before creating
            a private draft.
          </p>
        </div>
        <span className="badge badge-accent" style={{ flexShrink: 0, whiteSpace: 'nowrap' }}>
          Splitwise JSON
        </span>
      </div>

      {inspected.target_group_has_history && (
        <div className="alert alert-warn" role="status">
          <strong>Existing group history detected:</strong> {group.name} already has{' '}
          {inspected.active_expense_count} active{' '}
          {inspected.active_expense_count === 1 ? 'expense' : 'expenses'}
          {inspected.settlement_count > 0
            ? `, ${inspected.settlement_count} ${inspected.settlement_count === 1 ? 'settlement' : 'settlements'}`
            : ''}
          {inspected.checkpoint_count > 0
            ? `, and ${inspected.checkpoint_count} settlement ${inspected.checkpoint_count === 1 ? 'checkpoint' : 'checkpoints'}`
            : ''}
          . Review duplicates and opening balance options carefully before committing.
        </div>
      )}

      {displayError && (
        <div className="alert alert-danger" role="alert">
          {displayError}
        </div>
      )}

      <div className="splitwise-group-row">
        <div className="field">
          <label htmlFor={groupSelectId}>Splitwise group to import</label>
          <select
            id={groupSelectId}
            className="input"
            disabled={busy}
            value={selectedGroup?.splitwise_group_id ?? ''}
            onChange={(e) => handleGroupChange(Number(e.target.value))}
          >
            {inspected.groups.map((g) => (
              <option key={g.splitwise_group_id} value={g.splitwise_group_id}>
                {g.name} ({g.expense_count} expenses, {g.settlement_count} settlements)
              </option>
            ))}
          </select>
        </div>

        {selectedGroup && (
          <div className="splitwise-group-stats hint tabular">
            {selectedGroup.min_date && selectedGroup.max_date && (
              <span>
                Dates: {formatDateWithYear(selectedGroup.min_date)} –{' '}
                {formatDateWithYear(selectedGroup.max_date)}
              </span>
            )}
            {selectedGroup.currency_counts &&
              Object.keys(selectedGroup.currency_counts).length > 0 && (
                <span>
                  {' '}
                  · Currencies:{' '}
                  {Object.entries(selectedGroup.currency_counts)
                    .sort(([a], [b]) => a.localeCompare(b))
                    .map(([code, count]) => `${count.toLocaleString('en-US')} ${code}`)
                    .join(', ')}
                </span>
              )}
            {inspected.target_group_currency && (
              <span> · Target group: {inspected.target_group_currency}</span>
            )}
            {selectedGroup.skipped_deleted_count > 0 && (
              <span> · {selectedGroup.skipped_deleted_count} deleted skipped</span>
            )}
            {selectedGroup.skipped_non_usd_count > 0 && (
              <span> · {selectedGroup.skipped_non_usd_count} unsupported currency skipped</span>
            )}
          </div>
        )}
      </div>

      {selectedGroup &&
        selectedGroup.splitwise_group_id === 0 &&
        (selectedGroup.friends?.length ?? 0) > 0 && (
          <fieldset className="fieldset-plain splitwise-friends-box">
            <legend className="hint" style={{ fontWeight: 650, marginBottom: '0.35rem' }}>
              Filter non-group expenses by friend (optional — leave all unchecked to import all)
            </legend>
            <div className="checkbox-row">
              {selectedGroup.friends!.map((f) => {
                const checked = selectedFriendIds.includes(f.splitwise_user_id);
                return (
                  <label key={f.splitwise_user_id} className="checkbox-pill">
                    <input
                      type="checkbox"
                      disabled={busy}
                      checked={checked}
                      onChange={() => toggleFriend(f.splitwise_user_id)}
                    />
                    <span>
                      {f.name} ({f.expense_count})
                    </span>
                  </label>
                );
              })}
            </div>
          </fieldset>
        )}

      {visibleMembers.length > 0 && (
        <div className="stack-sm">
          <h4 className="splitwise-subheading">Member mapping</h4>
          <p className="hint" style={{ margin: 0 }}>
            Placeholder members cannot sign in and are only added to {group.name} if you commit rows
            referencing them.
          </p>
          <div className="splitwise-mapping-list">
            {visibleMembers.map((m) => {
              const key = String(m.splitwise_user_id);
              const state = mappings[key] ?? { choice: CREATE_STUB_VALUE, stubName: m.name };
              const selectId = `sw-map-${m.splitwise_user_id}`;
              const stubInputId = `sw-stub-${m.splitwise_user_id}`;
              return (
                <div key={m.splitwise_user_id} className="splitwise-mapping-row">
                  <div className="splitwise-mapping-source">
                    <strong>{m.name}</strong>
                    {m.email && <span className="hint">{m.email}</span>}
                  </div>
                  <div className="splitwise-mapping-controls">
                    <label htmlFor={selectId} className="visually-hidden">
                      Map {m.name}
                    </label>
                    <select
                      id={selectId}
                      className="input input-compact"
                      disabled={busy}
                      value={state.choice}
                      onChange={(e) => updateMapping(key, { choice: e.target.value })}
                    >
                      {group.members.map((gm) => (
                        <option key={gm.id} value={gm.id}>
                          {gm.name}
                          {gm.id === currentUserId ? ' (You)' : ''}
                          {gm.is_stub ? ' (Placeholder)' : ''}
                        </option>
                      ))}
                      <option value={CREATE_STUB_VALUE}>
                        + Create placeholder member (no login)
                      </option>
                      <option value={SKIP_VALUE}>Skip / Exclude rows</option>
                    </select>
                    {state.choice === CREATE_STUB_VALUE && (
                      <>
                        <label htmlFor={stubInputId} className="visually-hidden">
                          Placeholder name for {m.name}
                        </label>
                        <input
                          id={stubInputId}
                          type="text"
                          className="input input-compact"
                          maxLength={120}
                          placeholder="Placeholder display name"
                          disabled={busy}
                          value={state.stubName}
                          onChange={(e) => updateMapping(key, { stubName: e.target.value })}
                        />
                      </>
                    )}
                  </div>
                </div>
              );
            })}
          </div>
        </div>
      )}

      <div className="stack-sm">
        <div className="flex-between">
          <h4 className="splitwise-subheading">Date range &amp; options</h4>
          {latestSettlementDate && (
            <button
              type="button"
              className="btn btn-sm"
              disabled={busy}
              onClick={() => {
                setDateFrom(nextDayISO(latestSettlementDate));
                setValidationError('');
              }}
            >
              Since last Splitwise settlement ({formatDateWithYear(latestSettlementDate)})
            </button>
          )}
        </div>
        <div className="splitwise-date-grid">
          <div className="field">
            <label htmlFor={dateFromId}>From date (optional)</label>
            <input
              id={dateFromId}
              type="date"
              className="input input-compact mono"
              disabled={busy}
              value={dateFrom}
              onChange={(e) => setDateFrom(e.target.value)}
            />
          </div>
          <div className="field">
            <label htmlFor={dateToId}>To date (optional)</label>
            <input
              id={dateToId}
              type="date"
              className="input input-compact mono"
              disabled={busy}
              value={dateTo}
              onChange={(e) => setDateTo(e.target.value)}
            />
          </div>
        </div>

        <label htmlFor={includeSettlementsId} className="import-optin-row">
          <input
            id={includeSettlementsId}
            type="checkbox"
            checked={includeSettlements}
            disabled={busy}
            onChange={(e) => setIncludeSettlements(e.target.checked)}
          />
          <span>Include historical settlement payments</span>
        </label>

        <label htmlFor={includeOpeningId} className="import-optin-row">
          <input
            id={includeOpeningId}
            type="checkbox"
            checked={includeOpeningBalance}
            disabled={busy}
            onChange={(e) => setIncludeOpeningBalance(e.target.checked)}
          />
          <span>Include opening balance carry-forward if starting mid-cycle</span>
        </label>
      </div>

      <div className="form-actions">
        <button type="button" className="btn" disabled={busy} onClick={onCancel}>
          Cancel
        </button>
        <button
          type="button"
          className="btn btn-primary"
          disabled={busy}
          onClick={handleCreateDraft}
        >
          {busy ? 'Creating Draft…' : 'Create Review Draft'}
        </button>
      </div>
    </section>
  );
}
