import { type KeyboardEvent, type ReactNode, useEffect, useMemo, useRef, useState } from 'react';
import { type SpendingDailyPointDTO } from '../../api/client';
import { type CalendarHeatmapCell, buildCalendarHeatmap } from '../../lib/categoryColors';
import { formatDateWithYear, formatYearMonth, todayPlainDate } from '../../lib/dates';
import { formatMinor } from '../../lib/money';

interface SpendingCalendarHeatmapProps {
  month: string;
  dailyNet?: SpendingDailyPointDTO[];
  groupCurrency: string;
  isMyShare: boolean;
  selectedDate: string;
  onSelectDate: (date: string) => void;
  todayIso?: string;
  layoutControls?: ReactNode;
}

const WEEKDAYS = ['Sun', 'Mon', 'Tue', 'Wed', 'Thu', 'Fri', 'Sat'] as const;

export function SpendingCalendarHeatmap({
  month,
  dailyNet,
  groupCurrency,
  isMyShare,
  selectedDate,
  onSelectDate,
  todayIso,
  layoutControls,
}: SpendingCalendarHeatmapProps) {
  const resolvedToday = todayIso || todayPlainDate();
  const model = useMemo(
    () => buildCalendarHeatmap(month, dailyNet ?? [], resolvedToday),
    [month, dailyNet, resolvedToday],
  );
  const gridRef = useRef<HTMLDivElement | null>(null);

  const dayCells = useMemo(
    () => model.cells.filter((c): c is CalendarHeatmapCell => c !== null),
    [model.cells],
  );

  const defaultFocusDate = useMemo(() => {
    if (selectedDate && dayCells.some((c) => c.date === selectedDate)) {
      return selectedDate;
    }
    const todayCell = dayCells.find((c) => c.isToday);
    if (todayCell) {
      return todayCell.date;
    }
    return dayCells[0]?.date ?? '';
  }, [selectedDate, dayCells]);

  const [focusedDate, setFocusedDate] = useState(defaultFocusDate);

  useEffect(() => {
    if (selectedDate && dayCells.some((c) => c.date === selectedDate)) {
      setFocusedDate(selectedDate);
    }
  }, [selectedDate, dayCells]);

  // Derive active tab stop synchronously during render so switching months has zero dead tabIndex frame.
  const effectiveFocusedDate = dayCells.some((c) => c.date === focusedDate)
    ? focusedDate
    : defaultFocusDate;

  if (model.daysInMonth === 0) {
    return null;
  }

  const weeks: Array<Array<CalendarHeatmapCell | null>> = [];
  for (let i = 0; i < model.cells.length; i += 7) {
    weeks.push(model.cells.slice(i, i + 7));
  }

  const moveFocusToIndex = (nextIdx: number) => {
    const targetCell = dayCells[nextIdx];
    if (!targetCell) {
      return;
    }
    const targetDate = targetCell.date;
    setFocusedDate(targetDate);
    const btn = gridRef.current?.querySelector<HTMLButtonElement>(
      `button[data-heatmap-date="${targetDate}"]`,
    );
    if (btn) {
      btn.focus();
      btn.scrollIntoView({ block: 'nearest', inline: 'nearest' });
    }
  };

  const handleCellKeyDown = (e: KeyboardEvent<HTMLButtonElement>, day: number) => {
    if (e.altKey || e.ctrlKey || e.metaKey || e.shiftKey) {
      return;
    }
    const idx = day - 1;
    let targetIdx = -1;
    switch (e.key) {
      case 'ArrowLeft':
        targetIdx = idx - 1;
        break;
      case 'ArrowRight':
        targetIdx = idx + 1;
        break;
      case 'ArrowUp':
        targetIdx = idx - 7;
        break;
      case 'ArrowDown':
        targetIdx = idx + 7;
        break;
      case 'Home': {
        const col = (model.leadingEmptyCount + idx) % 7;
        targetIdx = Math.max(0, idx - col);
        break;
      }
      case 'End': {
        const col = (model.leadingEmptyCount + idx) % 7;
        targetIdx = Math.min(dayCells.length - 1, idx + (6 - col));
        break;
      }
      default:
        return;
    }
    e.preventDefault();
    moveFocusToIndex(targetIdx);
  };

  const buildCellAriaLabel = (cell: CalendarHeatmapCell): string => {
    const dateLabel = formatDateWithYear(cell.date);
    const itemWord = cell.itemCount === 1 ? 'item' : 'items';
    if (!cell.hasActivity) {
      return cell.isFuture
        ? `${dateLabel}: future date, no spend recorded`
        : `${dateLabel}: no spend recorded`;
    }
    if (cell.isZeroNetActivity) {
      return `${dateLabel}: ${formatMinor(0, groupCurrency)} net spend (${cell.itemCount} ${itemWord}, expenses offset by confirmed refunds)`;
    }
    if (cell.netSpendMinor < 0) {
      return `${dateLabel}: ${formatMinor(cell.netSpendMinor, groupCurrency)} net credit${isMyShare ? ' (your share)' : ''} (${cell.itemCount} ${itemWord})`;
    }
    return `${dateLabel}: ${formatMinor(cell.netSpendMinor, groupCurrency)} net spend${isMyShare ? ' (your share)' : ''} (${cell.itemCount} ${itemWord})`;
  };

  const hasZeroNetActivityDay = dayCells.some((c) => c.isZeroNetActivity);
  const monthLabel = formatYearMonth(month);
  const noSpendBadgeText =
    model.noSpendLabel && model.noSpendIsPartialMonth
      ? `${model.noSpendLabel} so far`
      : model.noSpendLabel;

  return (
    <article
      className="card stack-sm spending-heatmap-card"
      aria-labelledby="spending-heatmap-heading"
    >
      <div className="spending-heatmap-header">
        <div className="spending-heatmap-title-wrap">
          <h3 id="spending-heatmap-heading" className="history-heading">
            Daily Activity
          </h3>
          {noSpendBadgeText && (
            <span
              className="badge spending-heatmap-nospend tabular"
              title={
                model.noSpendIsPartialMonth
                  ? `Days with no recorded expenses or confirmed refunds out of ${model.noSpendBasisDays} elapsed days`
                  : `Days with no recorded expenses or confirmed refunds out of ${model.noSpendBasisDays} days`
              }
            >
              {noSpendBadgeText}
            </span>
          )}
        </div>
        <div className="spending-card-head-actions">
          {selectedDate && (
            <button type="button" className="btn btn-sm" onClick={() => onSelectDate('')}>
              Clear day
            </button>
          )}
          {layoutControls}
        </div>
      </div>

      <div
        ref={gridRef}
        className="spending-heatmap-grid"
        role="grid"
        aria-label={`Daily net spend calendar for ${monthLabel}`}
      >
        <div className="spending-heatmap-row" role="row">
          {WEEKDAYS.map((wd) => (
            <div key={wd} className="spending-heatmap-weekday" role="columnheader">
              <span aria-hidden="true">{wd}</span>
              <span className="visually-hidden">
                {wd === 'Sun'
                  ? 'Sunday'
                  : wd === 'Mon'
                    ? 'Monday'
                    : wd === 'Tue'
                      ? 'Tuesday'
                      : wd === 'Wed'
                        ? 'Wednesday'
                        : wd === 'Thu'
                          ? 'Thursday'
                          : wd === 'Fri'
                            ? 'Friday'
                            : 'Saturday'}
              </span>
            </div>
          ))}
        </div>

        {weeks.map((week, weekIdx) => (
          <div key={`w-${weekIdx}`} className="spending-heatmap-row" role="row">
            {week.map((cell, colIdx) => {
              if (!cell) {
                return (
                  <div
                    key={`empty-${weekIdx}-${colIdx}`}
                    className="spending-heatmap-empty"
                    role="gridcell"
                  />
                );
              }
              const isSelected = selectedDate === cell.date;
              const ariaLabel = buildCellAriaLabel(cell);
              const tierClass = cell.tier === 'credit' ? 'is-credit' : `is-tier-${cell.tier}`;

              return (
                <div key={cell.date} className="spending-heatmap-gridcell" role="gridcell">
                  <button
                    type="button"
                    data-heatmap-date={cell.date}
                    className={`spending-heatmap-cell ${tierClass}${
                      cell.isZeroNetActivity ? ' is-zero-activity' : ''
                    }${cell.isFuture ? ' is-future' : ''}${
                      cell.isToday ? ' is-today' : ''
                    }${isSelected ? ' is-selected' : ''}`}
                    tabIndex={effectiveFocusedDate === cell.date ? 0 : -1}
                    aria-pressed={isSelected}
                    aria-label={ariaLabel}
                    title={ariaLabel}
                    onFocus={() => setFocusedDate(cell.date)}
                    onKeyDown={(e) => handleCellKeyDown(e, cell.day)}
                    onClick={() => onSelectDate(isSelected ? '' : cell.date)}
                  >
                    <span className="spending-heatmap-day tabular" aria-hidden="true">
                      {cell.day}
                    </span>
                    {cell.tier === 'credit' && (
                      <span className="spending-heatmap-marker" aria-hidden="true">
                        −
                      </span>
                    )}
                    {cell.isZeroNetActivity && (
                      <span className="spending-heatmap-dot" aria-hidden="true" />
                    )}
                  </button>
                </div>
              );
            })}
          </div>
        ))}
      </div>

      <div className="spending-heatmap-footer">
        <div className="spending-heatmap-legend" aria-hidden="true">
          <span className="hint">Less</span>
          <span className="spending-heatmap-swatch is-tier-0" />
          <span className="spending-heatmap-swatch is-tier-1" />
          <span className="spending-heatmap-swatch is-tier-2" />
          <span className="spending-heatmap-swatch is-tier-3" />
          <span className="spending-heatmap-swatch is-tier-4" />
          <span className="hint">More</span>
          {model.hasCreditDay && (
            <span className="spending-heatmap-legend-extra">
              <span className="spending-heatmap-swatch is-credit">−</span>
              <span className="hint">Credit</span>
            </span>
          )}
          {hasZeroNetActivityDay && (
            <span className="spending-heatmap-legend-extra">
              <span className="spending-heatmap-swatch is-tier-0 is-zero-activity">
                <span className="spending-heatmap-dot" />
              </span>
              <span className="hint">$0 net</span>
            </span>
          )}
        </div>
        <p className="hint" style={{ margin: 0 }}>
          Click any day to filter Matching Expenses &amp; Refunds. Days count as active when an
          expense or confirmed refund occurred.
        </p>
      </div>
    </article>
  );
}
