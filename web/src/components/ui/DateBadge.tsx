import { memo } from 'react';
import {
  formatEventDateTime,
  formatEventDateWithYear,
  formatEventTimeRange,
  formatYearMonth,
  getDateBadgeParts,
  isTimestampString,
  todayPlainDate,
} from '../../lib/dates';

export const DateBadge = memo(function DateBadge({
  date,
  rangeStart,
}: {
  date: string;
  rangeStart?: string;
}) {
  const trimmedDate = date.trim();
  const { month, day, year, isoDate } = getDateBadgeParts(trimmedDate);
  const currentYearStr = todayPlainDate().slice(0, 4);
  const showYear = Boolean(year && year !== currentYearStr);
  const isTimestamp = isTimestampString(trimmedDate);
  const trimmedRangeStart = rangeStart?.trim() ?? '';
  const fullLabel = isTimestamp
    ? trimmedRangeStart && isTimestampString(trimmedRangeStart)
      ? formatEventTimeRange(trimmedRangeStart, trimmedDate)
      : formatEventDateTime(trimmedDate)
    : formatEventDateWithYear(trimmedDate);
  const ariaLabel = fullLabel || (month && day ? `${month} ${day}` : trimmedDate);
  return (
    <time
      className="date-badge"
      dateTime={isTimestamp ? trimmedDate : isoDate || undefined}
      title={fullLabel || undefined}
      aria-label={ariaLabel || undefined}
    >
      {month && (
        <span className="date-badge-month" aria-hidden="true">
          {month}
        </span>
      )}
      <span className="date-badge-day tabular" aria-hidden="true">
        {day}
      </span>
      {showYear && (
        <span className="date-badge-year tabular" aria-hidden="true">
          {year}
        </span>
      )}
    </time>
  );
});

export const MonthDivider = memo(function MonthDivider({ yearMonth }: { yearMonth: string }) {
  if (!yearMonth) {
    return null;
  }
  const label = formatYearMonth(yearMonth);
  return (
    <div className="month-divider" role="separator" aria-label={label}>
      {label}
    </div>
  );
});
