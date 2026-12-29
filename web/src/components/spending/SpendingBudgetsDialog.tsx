import { type FormEvent, useEffect, useId, useMemo, useRef, useState } from 'react';
import { api, type GroupBudgetsStatusDTO } from '../../api/client';
import {
  currencyExponent,
  currencyInputMode,
  currencyInputPlaceholder,
  currencySymbol,
  parseDecimalToMinor,
} from '../../lib/money';
import { ModalDialog } from '../ui/ModalDialog';

export interface SpendingBudgetsDialogProps {
  open: boolean;
  groupId: string;
  currency: string;
  status: GroupBudgetsStatusDTO | null;
  availableCategories: string[];
  onClose: () => void;
  onSaved: (updated: GroupBudgetsStatusDTO) => void;
  onCleared: () => void;
  offline?: boolean;
}

interface CategoryDraftRow {
  id: string;
  category: string;
  amount: string;
  alertsEnabled: boolean;
}

function formatMinorForInput(minor: number, currency: string): string {
  const exp = currencyExponent(currency);
  if (exp === 0) {
    return String(minor);
  }
  const factor = 10 ** exp;
  return (minor / factor).toFixed(exp);
}

let nextDraftRowSeq = 1;
function makeDraftRowId(): string {
  nextDraftRowSeq += 1;
  return `budget-row-${nextDraftRowSeq}`;
}

export function SpendingBudgetsDialog({
  open,
  groupId,
  currency,
  status,
  availableCategories,
  onClose,
  onSaved,
  onCleared,
  offline = false,
}: SpendingBudgetsDialogProps) {
  const overallInputId = useId();
  const [overallAmount, setOverallAmount] = useState('');
  const [overallAlerts, setOverallAlerts] = useState(true);
  const [rows, setRows] = useState<CategoryDraftRow[]>([]);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const mountedRef = useRef(true);
  const initializedRef = useRef(false);

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);

  const categoryChoices = useMemo(() => {
    const seen = new Set<string>();
    const out: string[] = [];
    for (const c of [
      ...(status?.available_categories ?? []),
      ...availableCategories,
      ...(status?.categories.map((r) => r.category) ?? []),
    ]) {
      const trimmed = c.trim();
      const key = trimmed.toLowerCase();
      if (!trimmed || seen.has(key)) {
        continue;
      }
      seen.add(key);
      out.push(trimmed);
    }
    return out;
  }, [availableCategories, status]);

  const canonicalCategoryMap = useMemo(() => {
    const map = new Map<string, string>();
    for (const choice of categoryChoices) {
      map.set(choice.toLowerCase(), choice);
    }
    return map;
  }, [categoryChoices]);

  const statusReady = status !== null && status.group_id === groupId;

  useEffect(() => {
    if (!open) {
      initializedRef.current = false;
      return;
    }
    if (initializedRef.current || !statusReady) {
      return;
    }
    initializedRef.current = true;
    setError('');
    setOverallAmount(
      status.overall ? formatMinorForInput(status.overall.target_minor, currency) : '',
    );
    setOverallAlerts(status.overall ? status.overall.alerts_enabled : true);
    setRows(
      status.categories.map((r) => ({
        id: makeDraftRowId(),
        category: canonicalCategoryMap.get(r.category.trim().toLowerCase()) ?? r.category,
        amount: formatMinorForInput(r.target_minor, currency),
        alertsEnabled: r.alerts_enabled,
      })),
    );
  }, [open, statusReady, currency, status, canonicalCategoryMap]);

  const symbol = currencySymbol(currency);
  const placeholder = currencyInputPlaceholder(currency);
  const inputMode = currencyInputMode(currency);

  const handleAddRow = () => {
    const usedKeys = new Set(rows.map((r) => r.category.trim().toLowerCase()));
    const nextCat =
      categoryChoices.find((c) => !usedKeys.has(c.toLowerCase())) ?? '';
    setRows((prev) => [
      ...prev,
      {
        id: makeDraftRowId(),
        category: nextCat,
        amount: '',
        alertsEnabled: true,
      },
    ]);
  };

  const handleSave = async (e: FormEvent) => {
    e.preventDefault();
    if (offline) {
      setError("You're offline — reconnect to save monthly budgets.");
      return;
    }
    if (busy) {
      return;
    }
    setError('');

    let overallTargetMinor: number | null | undefined;
    const trimmedOverall = overallAmount.trim();
    if (trimmedOverall !== '') {
      const parsed = parseDecimalToMinor(trimmedOverall, currency);
      if (parsed === null || parsed <= 0) {
        setError('Overall monthly budget must be a positive amount.');
        return;
      }
      overallTargetMinor = parsed;
    } else {
      overallTargetMinor = null;
    }

    const categoriesPayload: Array<{
      category: string;
      target_minor: number;
      alerts_enabled: boolean;
    }> = [];
    const seenKeys = new Set<string>();
    for (const row of rows) {
      const cat = row.category.trim();
      const amt = row.amount.trim();
      if (!cat && !amt) {
        continue;
      }
      if (!cat) {
        setError('Choose a category for each budget row.');
        return;
      }
      const key = cat.toLowerCase();
      if (seenKeys.has(key)) {
        setError(`Duplicate budget category: ${cat}.`);
        return;
      }
      seenKeys.add(key);
      const parsed = parseDecimalToMinor(amt, currency);
      if (parsed === null || parsed <= 0) {
        setError(`Enter a positive monthly target for ${cat}.`);
        return;
      }
      categoriesPayload.push({
        category: cat,
        target_minor: parsed,
        alerts_enabled: row.alertsEnabled,
      });
    }

    setBusy(true);
    try {
      const updated = await api.putGroupBudgets(groupId, {
        overall_target_minor: overallTargetMinor ?? undefined,
        overall_alerts_enabled: overallAlerts,
        categories: categoriesPayload,
      });
      if (!mountedRef.current) {
        return;
      }
      onSaved(updated);
      onClose();
    } catch (err) {
      if (!mountedRef.current) {
        return;
      }
      setError(
        err instanceof Error ? err.message : 'Failed to save monthly budgets.',
      );
    } finally {
      if (mountedRef.current) {
        setBusy(false);
      }
    }
  };

  const handleClearAll = async () => {
    if (busy || offline) {
      if (offline) {
        setError("You're offline — reconnect to clear monthly budgets.");
      }
      return;
    }
    setBusy(true);
    setError('');
    try {
      await api.deleteGroupBudgets(groupId);
      if (!mountedRef.current) {
        return;
      }
      onCleared();
      onClose();
    } catch (err) {
      if (!mountedRef.current) {
        return;
      }
      setError(
        err instanceof Error ? err.message : 'Failed to clear monthly budgets.',
      );
    } finally {
      if (mountedRef.current) {
        setBusy(false);
      }
    }
  };

  return (
    <ModalDialog
      open={open}
      onClose={() => {
        if (!busy) {
          onClose();
        }
      }}
      disableClose={busy}
      title="Monthly Budgets"
      subtitle="Tracks shared group net spend (excluding personal-only expenses). Optional push alerts notify everyone once at 80% and 100% for the current month only."
    >
      <form className="form-stack" onSubmit={handleSave} noValidate>
        {!statusReady && (
          <p className="muted budget-empty-hint">Loading current budgets…</p>
        )}
        <div className="budget-dialog-section">
          <div className="budget-dialog-row-head">
            <label htmlFor={overallInputId} className="field-label-text">
              Overall monthly budget ({currency})
            </label>
            <label className="budget-alert-toggle">
              <input
                type="checkbox"
                checked={overallAlerts}
                onChange={(e) => setOverallAlerts(e.target.checked)}
                disabled={busy || !statusReady}
              />
              <span>Push alerts</span>
            </label>
          </div>
          <div className="budget-amount-input-wrap">
            <span className="budget-currency-prefix" aria-hidden="true">
              {symbol}
            </span>
            <input
              id={overallInputId}
              type="text"
              inputMode={inputMode}
              className="input mono tabular"
              placeholder={`Optional (${placeholder})`}
              value={overallAmount}
              onChange={(e) => setOverallAmount(e.target.value)}
              disabled={busy || !statusReady}
            />
          </div>
        </div>

        <div className="budget-dialog-section">
          <div className="budget-dialog-row-head">
            <span className="field-label-text">Category budgets</span>
            <button
              type="button"
              className="btn btn-sm"
              onClick={handleAddRow}
              disabled={busy || !statusReady || rows.length >= 50}
            >
              + Add category
            </button>
          </div>

          {rows.length === 0 ? (
            <p className="muted budget-empty-hint">
              No per-category targets set. Leave empty for overall budget only.
            </p>
          ) : (
            <div className="budget-dialog-rows">
              {rows.map((row, idx) => (
                <div key={row.id} className="budget-dialog-row">
                  <select
                    className="input"
                    aria-label={`Category ${idx + 1}`}
                    value={row.category}
                    onChange={(e) => {
                      const val = e.target.value;
                      setRows((prev) =>
                        prev.map((r) => (r.id === row.id ? { ...r, category: val } : r)),
                      );
                    }}
                    disabled={busy}
                  >
                    <option value="">Select category…</option>
                    {categoryChoices.map((cat) => (
                      <option key={cat} value={cat}>
                        {cat}
                      </option>
                    ))}
                  </select>

                  <div className="budget-amount-input-wrap">
                    <span className="budget-currency-prefix" aria-hidden="true">
                      {symbol}
                    </span>
                    <input
                      type="text"
                      inputMode={inputMode}
                      className="input mono tabular"
                      aria-label={`Monthly target for ${row.category || `category ${idx + 1}`}`}
                      placeholder={placeholder}
                      value={row.amount}
                      onChange={(e) => {
                        const val = e.target.value;
                        setRows((prev) =>
                          prev.map((r) => (r.id === row.id ? { ...r, amount: val } : r)),
                        );
                      }}
                      disabled={busy}
                    />
                  </div>

                  <label className="budget-alert-toggle">
                    <input
                      type="checkbox"
                      checked={row.alertsEnabled}
                      onChange={(e) => {
                        const checked = e.target.checked;
                        setRows((prev) =>
                          prev.map((r) =>
                            r.id === row.id ? { ...r, alertsEnabled: checked } : r,
                          ),
                        );
                      }}
                      disabled={busy}
                    />
                    <span>Alerts</span>
                  </label>

                  <button
                    type="button"
                    className="btn btn-sm"
                    aria-label={`Remove ${row.category || `category ${idx + 1}`} budget`}
                    onClick={() =>
                      setRows((prev) => prev.filter((r) => r.id !== row.id))
                    }
                    disabled={busy}
                  >
                    Remove
                  </button>
                </div>
              ))}
            </div>
          )}
        </div>

        {error && (
          <div className="alert alert-danger" role="alert">
            {error}
          </div>
        )}

        <div className="form-actions budget-dialog-actions">
          {status?.has_budgets ? (
            <button
              type="button"
              className="btn btn-danger"
              onClick={handleClearAll}
              disabled={offline || busy}
              title={offline ? 'Requires an internet connection' : undefined}
            >
              Clear All
            </button>
          ) : (
            <span />
          )}
          <div className="budget-dialog-actions-right">
            <button
              type="button"
              className="btn"
              onClick={onClose}
              disabled={busy}
            >
              Cancel
            </button>
            <button
              type="submit"
              className="btn btn-primary"
              disabled={offline || busy || !statusReady}
              title={offline ? 'Requires an internet connection' : undefined}
            >
              {busy ? 'Saving…' : 'Save Budgets'}
            </button>
          </div>
        </div>
      </form>
    </ModalDialog>
  );
}
