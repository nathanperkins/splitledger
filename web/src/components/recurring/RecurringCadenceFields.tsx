import { useId, type RefObject } from 'react';
import {
  formatFrequencyBadge,
  getCanonicalPresetMatch,
  MAX_INTERVAL_BY_UNIT,
  normalizeRecurringFrequency,
  normalizeRecurringIntervalUnit,
  RECURRING_FREQUENCY_OPTIONS,
  RECURRING_INTERVAL_UNIT_OPTIONS,
  validateCustomIntervalCount,
  type RecurringFrequency,
  type RecurringIntervalUnit,
} from '../../lib/recurring';

interface RecurringCadenceFieldsProps {
  frequency: RecurringFrequency;
  intervalCount: string;
  intervalUnit: RecurringIntervalUnit;
  intervalError?: string;
  disabled?: boolean;
  compact?: boolean;
  describedBy?: string;
  frequencyId?: string;
  frequencyName?: string;
  intervalCountRef?: RefObject<HTMLInputElement | null>;
  onFrequencyChange: (nextFreq: RecurringFrequency) => void;
  onIntervalCountChange: (value: string) => void;
  onIntervalCountBlur?: () => void;
  onIntervalUnitChange: (unit: RecurringIntervalUnit) => void;
}

export function RecurringCadenceFields({
  frequency,
  intervalCount,
  intervalUnit,
  intervalError = '',
  disabled = false,
  compact = false,
  describedBy,
  frequencyId,
  frequencyName = 'frequency',
  intervalCountRef,
  onFrequencyChange,
  onIntervalCountChange,
  onIntervalCountBlur,
  onIntervalUnitChange,
}: RecurringCadenceFieldsProps) {
  const generatedFreqId = useId();
  const countId = useId();
  const unitId = useId();
  const errorId = useId();
  const presetHintId = useId();
  const resolvedFreqId = frequencyId ?? generatedFreqId;

  const isCustom = frequency === 'custom';
  const parsedValidation = isCustom
    ? validateCustomIntervalCount(intervalCount, intervalUnit)
    : null;
  const parsedCount = parsedValidation?.value ?? null;
  const canonicalPreset =
    isCustom && parsedCount !== null ? getCanonicalPresetMatch(parsedCount, intervalUnit) : null;
  const presetHint = canonicalPreset
    ? `Matches ${formatFrequencyBadge(canonicalPreset)} — will save as ${formatFrequencyBadge(canonicalPreset)}.`
    : '';

  const countDescribedBy = [
    describedBy,
    intervalError ? errorId : '',
    presetHint ? presetHintId : '',
  ]
    .filter(Boolean)
    .join(' ');

  const wrapperClass = compact ? 'recurring-cadence-inline' : 'recurring-cadence-stack';

  return (
    <div className={wrapperClass}>
      <div className={compact ? 'recurring-cadence-compact-select' : 'field'}>
        <label
          htmlFor={resolvedFreqId}
          style={compact ? { fontSize: '0.82rem', fontWeight: 600 } : undefined}
        >
          Frequency
        </label>
        <select
          id={resolvedFreqId}
          name={frequencyName}
          className={compact ? 'input input-compact' : 'input'}
          style={compact ? { width: 'auto' } : undefined}
          disabled={disabled}
          aria-describedby={describedBy}
          value={frequency}
          onChange={(e) => onFrequencyChange(normalizeRecurringFrequency(e.target.value))}
        >
          {RECURRING_FREQUENCY_OPTIONS.map((opt) => (
            <option key={opt.value} value={opt.value}>
              {opt.label}
            </option>
          ))}
        </select>
      </div>

      {isCustom && (
        <fieldset
          className={`recurring-custom-cadence${compact ? ' recurring-custom-cadence-compact' : ''}`}
          disabled={disabled}
        >
          <legend className="visually-hidden">Custom repeat interval</legend>
          <div className="recurring-custom-cadence-row">
            <span className="recurring-custom-prefix" aria-hidden="true">
              Every
            </span>
            <label htmlFor={countId} className="visually-hidden">
              Repeat interval count
            </label>
            <input
              ref={intervalCountRef}
              id={countId}
              name={`${frequencyName}_interval_count`}
              type="text"
              inputMode="numeric"
              maxLength={3}
              autoComplete="off"
              className={`input mono tabular recurring-custom-count${compact ? ' input-compact' : ''}`}
              aria-invalid={intervalError ? 'true' : 'false'}
              aria-describedby={countDescribedBy || undefined}
              placeholder={`1–${MAX_INTERVAL_BY_UNIT[intervalUnit]}`}
              value={intervalCount}
              onChange={(e) => onIntervalCountChange(e.target.value)}
              onBlur={onIntervalCountBlur}
            />
            <label htmlFor={unitId} className="visually-hidden">
              Repeat interval unit
            </label>
            <select
              id={unitId}
              name={`${frequencyName}_interval_unit`}
              className={`input recurring-custom-unit${compact ? ' input-compact' : ''}`}
              value={intervalUnit}
              onChange={(e) =>
                onIntervalUnitChange(normalizeRecurringIntervalUnit(e.target.value, 'months'))
              }
            >
              {RECURRING_INTERVAL_UNIT_OPTIONS.map((opt) => (
                <option key={opt.value} value={opt.value}>
                  {parsedCount === 1 ? opt.singular : opt.plural}
                </option>
              ))}
            </select>
          </div>
          {intervalError && (
            <span id={errorId} className="error-msg error-msg-shown" role="alert">
              {intervalError}
            </span>
          )}
          {!intervalError && presetHint && (
            <span
              id={presetHintId}
              className="hint recurring-custom-preset-hint"
              aria-live="polite"
            >
              {presetHint}
            </span>
          )}
        </fieldset>
      )}
    </div>
  );
}
