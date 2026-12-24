import {
  formatEventDateWithYear,
  formatYearMonth,
  getDateBadgeParts,
} from '../lib/dates';

export function DateBadge({ date }: { date: string }) {
  const { month, day, isoDate } = getDateBadgeParts(date);
  const fullLabel = formatEventDateWithYear(date);
  return (
    <time
      className="date-badge"
      dateTime={isoDate || undefined}
      aria-label={fullLabel || (month && day ? `${month} ${day}` : date)}
    >
      {month && (
        <span className="date-badge-month" aria-hidden="true">
          {month}
        </span>
      )}
      <span className="date-badge-day tabular" aria-hidden="true">
        {day}
      </span>
    </time>
  );
}

export function MonthDivider({ yearMonth }: { yearMonth: string }) {
  if (!yearMonth) {
    return null;
  }
  const label = formatYearMonth(yearMonth);
  return (
    <div className="month-divider" role="separator" aria-label={label}>
      {label}
    </div>
  );
}
