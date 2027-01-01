import {
  useCallback,
  useEffect,
  useId,
  useLayoutEffect,
  useRef,
  useState,
  type CSSProperties,
  type FormEvent,
} from 'react';
import { shiftYearMonth, todayPlainDate } from '../../lib/dates';
import {
  ALL_LEDGER_DATE_RANGE,
  AROUND_DAY_PRESETS,
  DEFAULT_AROUND_DAYS,
  MAX_AROUND_DAYS,
  MIN_AROUND_DAYS,
  buildPresetLedgerDateRange,
  formatLedgerActiveRangeHeading,
  formatLedgerDateSpan,
  formatLedgerDateTriggerLabel,
  matchesPresetLedgerDateRange,
  parseValidAroundDays,
  parseValidISODate,
  resolveLedgerDateRange,
  stepLedgerDateRange,
  type LedgerDatePreset,
  type LedgerDateRange,
} from '../../lib/ledgerDateRange';

type RangeMode = 'month' | 'around' | 'custom';
type CustomErrorField = 'from' | 'to' | 'both' | null;

const MONTH_OPTIONS = [
  { value: '01', label: 'January' },
  { value: '02', label: 'February' },
  { value: '03', label: 'March' },
  { value: '04', label: 'April' },
  { value: '05', label: 'May' },
  { value: '06', label: 'June' },
  { value: '07', label: 'July' },
  { value: '08', label: 'August' },
  { value: '09', label: 'September' },
  { value: '10', label: 'October' },
  { value: '11', label: 'November' },
  { value: '12', label: 'December' },
] as const;

const QUICK_PRESETS: readonly { id: LedgerDatePreset; label: string }[] = [
  { id: 'all', label: 'All dates' },
  { id: 'this_month', label: 'This month' },
  { id: 'last_month', label: 'Last month' },
  { id: 'last_30_days', label: 'Last 30 days' },
  { id: 'last_3_months', label: 'Last 3 months' },
  { id: 'this_year', label: 'This year' },
];

const VIEWPORT_MARGIN = 8;
const PANEL_WIDTH = 368;
const ESTIMATED_PANEL_HEIGHT = 340;

interface LedgerDateRangeControlProps {
  range: LedgerDateRange;
  onChange: (next: LedgerDateRange) => void;
  offline: boolean;
}

export function LedgerDateRangeControl({ range, onChange, offline }: LedgerDateRangeControlProps) {
  const triggerRef = useRef<HTMLButtonElement>(null);
  const panelRef = useRef<HTMLDivElement>(null);
  const popoverId = useId();
  const monthSelectId = useId();
  const yearSelectId = useId();
  const aroundDateId = useId();
  const aroundDaysId = useId();
  const aroundErrorId = useId();
  const customFromId = useId();
  const customToId = useId();
  const customErrorId = useId();

  const [open, setOpen] = useState(false);
  const [panelStyle, setPanelStyle] = useState<CSSProperties | undefined>(undefined);
  const [mode, setMode] = useState<RangeMode>('month');
  const [draftMonth, setDraftMonth] = useState(() => todayPlainDate().slice(0, 7));
  const [aroundDate, setAroundDate] = useState(() => todayPlainDate());
  const [aroundDaysText, setAroundDaysText] = useState(String(DEFAULT_AROUND_DAYS));
  const [aroundError, setAroundError] = useState('');
  const [customFrom, setCustomFrom] = useState('');
  const [customTo, setCustomTo] = useState('');
  const [customError, setCustomError] = useState('');
  const [customErrorField, setCustomErrorField] = useState<CustomErrorField>(null);

  const today = todayPlainDate();
  const isActive = range.kind !== 'all';
  const triggerLabel = isActive ? formatLedgerDateTriggerLabel(range, today) : 'Date: All';

  const closePopover = useCallback((restoreFocus: boolean) => {
    setOpen(false);
    if (restoreFocus) {
      triggerRef.current?.focus();
    }
  }, []);

  const openPopover = useCallback(() => {
    const now = todayPlainDate();
    let nextMode: RangeMode = 'month';
    let nextMonth = now.slice(0, 7);
    let nextAroundDate = now;
    let nextAroundDays = String(DEFAULT_AROUND_DAYS);
    let nextFrom = '';
    let nextTo = '';

    if (range.kind === 'around') {
      nextMode = 'around';
      nextAroundDate = range.date;
      nextAroundDays = String(range.days);
      nextMonth = range.date.slice(0, 7);
    } else if (range.kind === 'custom') {
      nextMode = 'custom';
      nextFrom = range.from;
      nextTo = range.to;
      nextMonth = (range.from || range.to || now).slice(0, 7);
    } else if (range.kind === 'month') {
      nextMonth = range.month;
    } else if (range.kind === 'year') {
      nextMonth = `${range.year}-${now.slice(5, 7)}`;
    }

    setMode(nextMode);
    setDraftMonth(nextMonth);
    setAroundDate(nextAroundDate);
    setAroundDaysText(nextAroundDays);
    setCustomFrom(nextFrom);
    setCustomTo(nextTo);
    setAroundError('');
    setCustomError('');
    setCustomErrorField(null);
    setOpen(true);
  }, [range]);

  const previewAroundDate = parseValidISODate(aroundDate);
  const previewAroundDays = parseValidAroundDays(aroundDaysText);
  const aroundPreviewBounds =
    previewAroundDate && previewAroundDays !== undefined
      ? resolveLedgerDateRange({ kind: 'around', date: previewAroundDate, days: previewAroundDays })
      : null;
  const aroundTotalDays = previewAroundDays !== undefined ? previewAroundDays * 2 + 1 : null;
  const showAroundPreview = Boolean(
    aroundPreviewBounds && aroundTotalDays !== null && !aroundError,
  );

  const updatePosition = useCallback(() => {
    const anchor = triggerRef.current;
    if (!anchor) {
      return;
    }
    const rect = anchor.getBoundingClientRect();
    const vw = window.innerWidth;
    const vh = window.innerHeight;
    const panelWidth = Math.min(PANEL_WIDTH, Math.max(240, vw - VIEWPORT_MARGIN * 2));
    const measuredHeight = panelRef.current?.offsetHeight || ESTIMATED_PANEL_HEIGHT;

    let left = rect.left;
    if (left + panelWidth > vw - VIEWPORT_MARGIN) {
      left = rect.right - panelWidth;
    }
    left = Math.max(VIEWPORT_MARGIN, Math.min(left, vw - panelWidth - VIEWPORT_MARGIN));

    const availableHeight = Math.max(0, vh - VIEWPORT_MARGIN * 2);
    const availableBelow = vh - (rect.bottom + 6) - VIEWPORT_MARGIN;
    const availableAbove = rect.top - 6 - VIEWPORT_MARGIN;
    const preferBelow = availableBelow >= measuredHeight || availableBelow >= availableAbove;

    let top: number;
    let maxHeight: number;
    if (preferBelow && availableBelow >= 200) {
      top = Math.max(VIEWPORT_MARGIN, rect.bottom + 6);
      maxHeight = Math.min(availableHeight, availableBelow);
    } else if (!preferBelow && availableAbove >= 200) {
      maxHeight = Math.min(availableHeight, availableAbove);
      const effectiveHeight = Math.min(measuredHeight, maxHeight);
      top = Math.max(VIEWPORT_MARGIN, rect.top - 6 - effectiveHeight);
    } else {
      maxHeight = Math.max(160, availableHeight);
      const effectiveHeight = Math.min(measuredHeight, maxHeight);
      top = Math.max(
        VIEWPORT_MARGIN,
        Math.min(rect.bottom + 6, vh - effectiveHeight - VIEWPORT_MARGIN),
      );
    }

    const nextStyle: CSSProperties = {
      position: 'fixed',
      top: `${Math.round(top)}px`,
      left: `${Math.round(left)}px`,
      inlineSize: `${Math.round(panelWidth)}px`,
      maxBlockSize: `${Math.round(maxHeight)}px`,
    };
    setPanelStyle((prev) =>
      prev &&
      prev.top === nextStyle.top &&
      prev.left === nextStyle.left &&
      prev.inlineSize === nextStyle.inlineSize &&
      prev.maxBlockSize === nextStyle.maxBlockSize
        ? prev
        : nextStyle,
    );
  }, []);

  useLayoutEffect(() => {
    if (!open) {
      return;
    }
    updatePosition();
    const handleReposition = () => updatePosition();
    window.addEventListener('resize', handleReposition);
    window.addEventListener('scroll', handleReposition, true);
    return () => {
      window.removeEventListener('resize', handleReposition);
      window.removeEventListener('scroll', handleReposition, true);
    };
  }, [open, mode, aroundError, customError, showAroundPreview, updatePosition]);

  useEffect(() => {
    if (!open) {
      return;
    }
    const handlePointerDown = (event: PointerEvent) => {
      const target = event.target;
      if (!(target instanceof Node)) {
        return;
      }
      if (triggerRef.current?.contains(target) || panelRef.current?.contains(target)) {
        return;
      }
      closePopover(false);
    };
    const handleKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape') {
        event.preventDefault();
        event.stopPropagation();
        closePopover(true);
      }
    };
    document.addEventListener('pointerdown', handlePointerDown);
    document.addEventListener('keydown', handleKeyDown, true);
    return () => {
      document.removeEventListener('pointerdown', handlePointerDown);
      document.removeEventListener('keydown', handleKeyDown, true);
    };
  }, [open, closePopover]);

  useEffect(() => {
    if (offline && open) {
      setOpen(false);
    }
  }, [offline, open]);

  const handlePresetClick = (presetId: LedgerDatePreset) => {
    onChange(buildPresetLedgerDateRange(presetId, todayPlainDate()));
    closePopover(true);
  };

  const handleMonthSubmit = (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    onChange({ kind: 'month', month: draftMonth });
    closePopover(true);
  };

  const handleAroundSubmit = (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    const validDate = parseValidISODate(aroundDate);
    if (!validDate) {
      setAroundError('Choose a valid center date.');
      document.getElementById(aroundDateId)?.focus();
      return;
    }
    const validDays = parseValidAroundDays(aroundDaysText);
    if (validDays === undefined) {
      setAroundError(`Enter a whole number between ${MIN_AROUND_DAYS} and ${MAX_AROUND_DAYS}.`);
      document.getElementById(aroundDaysId)?.focus();
      return;
    }
    setAroundError('');
    onChange({ kind: 'around', date: validDate, days: validDays });
    closePopover(true);
  };

  const handleCustomSubmit = (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    const validFrom = customFrom ? parseValidISODate(customFrom) : '';
    const validTo = customTo ? parseValidISODate(customTo) : '';
    if (customFrom && !validFrom) {
      setCustomError('Enter a valid start date.');
      setCustomErrorField('from');
      document.getElementById(customFromId)?.focus();
      return;
    }
    if (customTo && !validTo) {
      setCustomError('Enter a valid end date.');
      setCustomErrorField('to');
      document.getElementById(customToId)?.focus();
      return;
    }
    if (!validFrom && !validTo) {
      setCustomError('Choose at least a start or end date.');
      setCustomErrorField('both');
      document.getElementById(customFromId)?.focus();
      return;
    }
    if (validFrom && validTo && validFrom > validTo) {
      setCustomError('Start date must be on or before end date.');
      setCustomErrorField('both');
      document.getElementById(customFromId)?.focus();
      return;
    }
    setCustomError('');
    setCustomErrorField(null);
    onChange({ kind: 'custom', from: validFrom ?? '', to: validTo ?? '' });
    closePopover(true);
  };

  const currentYearNum = Number(today.slice(0, 4));
  const draftYearStr = draftMonth.slice(0, 4);
  const draftMonthPart = draftMonth.slice(5, 7);
  const yearSet = new Set<number>();
  for (let y = currentYearNum + 1; y >= currentYearNum - 10; y--) {
    yearSet.add(y);
  }
  const draftYearNum = Number(draftYearStr);
  if (Number.isInteger(draftYearNum) && draftYearNum >= 1 && draftYearNum <= 9999) {
    yearSet.add(draftYearNum);
  }
  const yearOptions = Array.from(yearSet).sort((a, b) => b - a);
  const fromInvalid = customErrorField === 'from' || customErrorField === 'both';
  const toInvalid = customErrorField === 'to' || customErrorField === 'both';

  return (
    <div className="ledger-date-control">
      <button
        ref={triggerRef}
        type="button"
        className={`input ledger-date-trigger${isActive ? ' is-active' : ''}`}
        aria-expanded={open}
        aria-haspopup="dialog"
        aria-controls={open ? popoverId : undefined}
        disabled={offline}
        title={offline ? 'Requires an internet connection' : undefined}
        onClick={() => (open ? closePopover(false) : openPopover())}
      >
        <svg
          width={14}
          height={14}
          viewBox="0 0 24 24"
          fill="none"
          stroke="currentColor"
          strokeWidth={2}
          strokeLinecap="round"
          strokeLinejoin="round"
          aria-hidden="true"
        >
          <rect x="3" y="4" width="18" height="18" rx="2" ry="2" />
          <line x1="16" y1="2" x2="16" y2="6" />
          <line x1="8" y1="2" x2="8" y2="6" />
          <line x1="3" y1="10" x2="21" y2="10" />
        </svg>
        <span className="ledger-date-trigger-text">{triggerLabel}</span>
        <span className="ledger-date-trigger-caret" aria-hidden="true">
          ▾
        </span>
      </button>

      {open && (
        <div
          ref={panelRef}
          id={popoverId}
          role="dialog"
          aria-label="Filter ledger by date range"
          className="ledger-date-popover"
          style={panelStyle}
        >
          <div className="ledger-date-section">
            <div className="ledger-date-section-label">Quick ranges</div>
            <div className="ledger-date-presets" role="group" aria-label="Quick date presets">
              {QUICK_PRESETS.map((preset) => {
                const pressed = matchesPresetLedgerDateRange(range, preset.id, today);
                return (
                  <button
                    key={preset.id}
                    type="button"
                    className="ledger-date-preset-btn"
                    aria-pressed={pressed}
                    onClick={() => handlePresetClick(preset.id)}
                  >
                    {preset.label}
                  </button>
                );
              })}
            </div>
          </div>

          <div className="ledger-date-divider" role="separator" />

          <div className="ledger-date-mode-tabs" role="group" aria-label="Date range mode">
            {(
              [
                { id: 'month', label: 'Month' },
                { id: 'around', label: 'Around' },
                { id: 'custom', label: 'Custom' },
              ] as const
            ).map((tab) => (
              <button
                key={tab.id}
                type="button"
                className="ledger-date-mode-btn"
                aria-pressed={mode === tab.id}
                onClick={() => {
                  setMode(tab.id);
                  setAroundError('');
                  setCustomError('');
                  setCustomErrorField(null);
                }}
              >
                {tab.label}
              </button>
            ))}
          </div>

          {mode === 'month' && (
            <form className="ledger-date-form" onSubmit={handleMonthSubmit}>
              <div className="ledger-date-month-row">
                <button
                  type="button"
                  className="btn btn-sm"
                  aria-label="Previous month"
                  onClick={() => setDraftMonth((prev) => shiftYearMonth(prev, -1))}
                >
                  ‹
                </button>
                <div className="ledger-date-field">
                  <label htmlFor={monthSelectId} className="visually-hidden">
                    Month
                  </label>
                  <select
                    id={monthSelectId}
                    name="month"
                    className="input ledger-date-input"
                    value={draftMonthPart}
                    onChange={(e) => setDraftMonth(`${draftYearStr}-${e.target.value}`)}
                  >
                    {MONTH_OPTIONS.map((m) => (
                      <option key={m.value} value={m.value}>
                        {m.label}
                      </option>
                    ))}
                  </select>
                </div>
                <div className="ledger-date-field ledger-date-year-field">
                  <label htmlFor={yearSelectId} className="visually-hidden">
                    Year
                  </label>
                  <select
                    id={yearSelectId}
                    name="year"
                    className="input ledger-date-input"
                    value={draftYearStr}
                    onChange={(e) => setDraftMonth(`${e.target.value}-${draftMonthPart}`)}
                  >
                    {yearOptions.map((y) => (
                      <option key={y} value={String(y).padStart(4, '0')}>
                        {String(y).padStart(4, '0')}
                      </option>
                    ))}
                  </select>
                </div>
                <button
                  type="button"
                  className="btn btn-sm"
                  aria-label="Next month"
                  onClick={() => setDraftMonth((prev) => shiftYearMonth(prev, 1))}
                >
                  ›
                </button>
              </div>
              <div className="ledger-date-form-actions">
                <button type="submit" className="btn btn-primary btn-sm">
                  Apply
                </button>
              </div>
            </form>
          )}

          {mode === 'around' && (
            <form className="ledger-date-form" onSubmit={handleAroundSubmit} noValidate>
              <div className="ledger-date-field">
                <label htmlFor={aroundDateId} className="ledger-date-label">
                  Center date
                </label>
                <input
                  id={aroundDateId}
                  name="around"
                  type="date"
                  className="input ledger-date-input"
                  value={aroundDate}
                  aria-invalid={aroundError && !previewAroundDate ? 'true' : undefined}
                  aria-describedby={aroundError ? aroundErrorId : undefined}
                  onChange={(e) => {
                    setAroundDate(e.target.value);
                    if (aroundError) {
                      setAroundError('');
                    }
                  }}
                />
              </div>

              <div className="ledger-date-field">
                <label htmlFor={aroundDaysId} className="ledger-date-label">
                  Range around date (± days)
                </label>
                <div className="ledger-date-around-row">
                  <div
                    className="ledger-date-radius-chips"
                    role="group"
                    aria-label="Preset day radius"
                  >
                    {AROUND_DAY_PRESETS.map((days) => (
                      <button
                        key={days}
                        type="button"
                        className="chip ledger-date-radius-chip"
                        aria-pressed={previewAroundDays === days}
                        onClick={() => {
                          setAroundDaysText(String(days));
                          if (aroundError) {
                            setAroundError('');
                          }
                        }}
                      >
                        ±{days}d
                      </button>
                    ))}
                  </div>
                  <input
                    id={aroundDaysId}
                    name="days"
                    type="text"
                    inputMode="numeric"
                    pattern="[0-9]*"
                    className="input ledger-date-days-input tabular"
                    value={aroundDaysText}
                    aria-invalid={
                      aroundError && previewAroundDays === undefined ? 'true' : undefined
                    }
                    aria-describedby={aroundError ? aroundErrorId : undefined}
                    onChange={(e) => {
                      setAroundDaysText(e.target.value);
                      if (aroundError) {
                        setAroundError('');
                      }
                    }}
                  />
                </div>
              </div>

              {showAroundPreview && aroundPreviewBounds && (
                <p className="ledger-date-preview tabular" aria-live="polite">
                  {formatLedgerDateSpan(aroundPreviewBounds.dateFrom, aroundPreviewBounds.dateTo)}{' '}
                  <span className="muted">({aroundTotalDays} days)</span>
                </p>
              )}

              {aroundError && (
                <p id={aroundErrorId} className="ledger-date-error" role="alert">
                  {aroundError}
                </p>
              )}

              <div className="ledger-date-form-actions">
                <button type="submit" className="btn btn-primary btn-sm">
                  Apply
                </button>
              </div>
            </form>
          )}

          {mode === 'custom' && (
            <form className="ledger-date-form" onSubmit={handleCustomSubmit} noValidate>
              <div className="ledger-date-custom-grid">
                <div className="ledger-date-field">
                  <label htmlFor={customFromId} className="ledger-date-label">
                    From
                  </label>
                  <input
                    id={customFromId}
                    name="from"
                    type="date"
                    className="input ledger-date-input"
                    value={customFrom}
                    aria-invalid={fromInvalid ? 'true' : undefined}
                    aria-describedby={fromInvalid ? customErrorId : undefined}
                    onChange={(e) => {
                      setCustomFrom(e.target.value);
                      if (customError) {
                        setCustomError('');
                        setCustomErrorField(null);
                      }
                    }}
                  />
                </div>
                <div className="ledger-date-field">
                  <label htmlFor={customToId} className="ledger-date-label">
                    To
                  </label>
                  <input
                    id={customToId}
                    name="to"
                    type="date"
                    className="input ledger-date-input"
                    value={customTo}
                    aria-invalid={toInvalid ? 'true' : undefined}
                    aria-describedby={toInvalid ? customErrorId : undefined}
                    onChange={(e) => {
                      setCustomTo(e.target.value);
                      if (customError) {
                        setCustomError('');
                        setCustomErrorField(null);
                      }
                    }}
                  />
                </div>
              </div>

              {customError && (
                <p id={customErrorId} className="ledger-date-error" role="alert">
                  {customError}
                </p>
              )}

              <div className="ledger-date-form-actions">
                <button type="submit" className="btn btn-primary btn-sm">
                  Apply
                </button>
              </div>
            </form>
          )}
        </div>
      )}
    </div>
  );
}

interface LedgerActiveDateRangeBarProps {
  range: LedgerDateRange;
  onChange: (next: LedgerDateRange) => void;
  onOpenInSpending?: (range: LedgerDateRange) => void;
  offline: boolean;
}

export function LedgerActiveDateRangeBar({
  range,
  onChange,
  onOpenInSpending,
  offline,
}: LedgerActiveDateRangeBarProps) {
  if (range.kind === 'all') {
    return null;
  }

  const heading = formatLedgerActiveRangeHeading(range);
  const canStep = range.kind === 'month' || range.kind === 'year';
  const stepNoun = range.kind === 'month' ? 'month' : 'year';

  return (
    <div className="ledger-date-active-bar" role="region" aria-label="Active date range">
      <div className="ledger-date-active-info">
        {canStep && (
          <button
            type="button"
            className="btn btn-sm"
            aria-label={`Previous ${stepNoun}`}
            disabled={offline}
            onClick={() => onChange(stepLedgerDateRange(range, -1))}
          >
            ‹
          </button>
        )}
        <div className="ledger-date-active-label">
          <strong>{heading.primary}</strong>
          {heading.secondary && <span className="mono muted">{heading.secondary}</span>}
        </div>
        {canStep && (
          <button
            type="button"
            className="btn btn-sm"
            aria-label={`Next ${stepNoun}`}
            disabled={offline}
            onClick={() => onChange(stepLedgerDateRange(range, 1))}
          >
            ›
          </button>
        )}
      </div>

      <div className="ledger-date-active-actions">
        {canStep && onOpenInSpending && (
          <button
            type="button"
            className="btn btn-ghost btn-sm"
            disabled={offline}
            title={offline ? 'Requires an internet connection' : undefined}
            onClick={() => onOpenInSpending(range)}
          >
            View in Spending →
          </button>
        )}
        <button
          type="button"
          className="btn btn-sm"
          aria-label="Clear date range"
          disabled={offline}
          title={offline ? 'Requires an internet connection' : undefined}
          onClick={() => onChange(ALL_LEDGER_DATE_RANGE)}
        >
          Clear
        </button>
      </div>
    </div>
  );
}
