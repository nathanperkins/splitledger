import { type KeyboardEvent, useState } from 'react';
import { resolveCategoryIcon } from '../../lib/categories';
import {
  type CategoryColorMapResult,
  type CompositionSlice,
  categoryColorVar,
} from '../../lib/categoryColors';
import { formatMinor } from '../../lib/money';

import { isSpendingCategorySelected, normalizeSpendingCategories } from '../../lib/spending';

export type CompositionChartMode = 'bar' | 'donut';

interface SpendingCompositionChartProps {
  colorInfo: CategoryColorMapResult;
  totalNetMinor: number;
  groupCurrency: string;
  groupCategoryIcons?: Record<string, string>;
  activeCategory?: string;
  activeCategories?: string[];
  onSelectCategory: (category: string) => void;
  mode: CompositionChartMode;
  onModeChange: (next: CompositionChartMode) => void;
}

const DONUT_RADIUS = 72;
const DONUT_CIRCUMFERENCE = 2 * Math.PI * DONUT_RADIUS;

export function SpendingCompositionChart({
  colorInfo,
  totalNetMinor,
  groupCurrency,
  groupCategoryIcons,
  activeCategory,
  activeCategories,
  onSelectCategory,
  mode,
  onModeChange,
}: SpendingCompositionChartProps) {
  const [focusedKey, setFocusedKey] = useState('');

  if (colorInfo.hasNegative) {
    return (
      <p className="hint spending-comp-note" style={{ margin: 0 }}>
        Composition chart hidden when any category has a net credit (refunds exceed spend).
      </p>
    );
  }

  const selectedCategories =
    activeCategories && activeCategories.length > 0
      ? normalizeSpendingCategories(activeCategories)
      : normalizeSpendingCategories(activeCategory);
  const isSliceSelected = (slice: CompositionSlice) =>
    !slice.isOther && isSpendingCategorySelected(selectedCategories, slice.category);
  const hasSelectedSlice = colorInfo.slices.some((s) => isSliceSelected(s));

  // Keep the chart mounted while a category filter selects the remaining slice
  // so clicking/pressing Enter doesn't unmount the active toggle or drop focus.
  if (
    colorInfo.slices.length === 0 ||
    (colorInfo.slices.length < 2 && !hasSelectedSlice) ||
    colorInfo.totalPositiveMinor <= 0
  ) {
    return null;
  }

  const hasEmphasis = Boolean(focusedKey || hasSelectedSlice);

  const handleKeyToggle = (e: KeyboardEvent<Element>, slice: CompositionSlice) => {
    if (slice.isOther || !slice.category) {
      return;
    }
    if (e.key === 'Enter' || e.key === ' ') {
      e.preventDefault();
      onSelectCategory(slice.category);
    }
  };

  const getSliceLabel = (slice: CompositionSlice): string => {
    const base = `${slice.label}: ${formatMinor(slice.amountMinor, groupCurrency)} (${slice.pct}%)`;
    if (slice.isOther) {
      return `${base} — ${slice.bundledCategories.join(', ')}`;
    }
    return `${base}. Filter by ${slice.label}`;
  };

  let runningOffset = 0;
  const donutArcs = colorInfo.slices.map((slice) => {
    const segLen = (slice.amountMinor / colorInfo.totalPositiveMinor) * DONUT_CIRCUMFERENCE;
    const gap = colorInfo.slices.length > 1 ? Math.min(2, segLen * 0.15) : 0;
    const drawLen = Math.max(0.5, segLen - gap);
    const dashOffset = -(runningOffset + gap / 2);
    runningOffset += segLen;
    return { slice, drawLen, dashOffset };
  });

  return (
    <div className="spending-comp stack-sm">
      <div className="spending-comp-header">
        <span className="spending-comp-label muted">Composition</span>
        <div
          className="spending-segmented spending-comp-toggle"
          role="group"
          aria-label="Category composition chart style"
        >
          <button
            type="button"
            className="spending-segmented-btn spending-comp-toggle-btn"
            aria-pressed={mode === 'bar'}
            onClick={() => onModeChange('bar')}
          >
            Bar
          </button>
          <button
            type="button"
            className="spending-segmented-btn spending-comp-toggle-btn"
            aria-pressed={mode === 'donut'}
            onClick={() => onModeChange('donut')}
          >
            Donut
          </button>
        </div>
      </div>

      {mode === 'bar' ? (
        <div
          className="spending-comp-bar"
          role="group"
          aria-label="Category spending composition bar chart"
        >
          {colorInfo.slices.map((slice) => {
            const isSelected = isSliceSelected(slice);
            const ariaLabel = getSliceLabel(slice);
            const style = {
              flexGrow: Math.max(0.001, slice.amountMinor),
              backgroundColor: categoryColorVar(slice.colorToken),
            };
            if (slice.isOther) {
              return (
                <span
                  key={slice.key}
                  className="spending-comp-seg is-other"
                  style={style}
                  role="img"
                  aria-label={ariaLabel}
                  title={ariaLabel}
                />
              );
            }
            return (
              <button
                key={slice.key}
                type="button"
                className={`spending-comp-seg${isSelected ? ' is-selected' : ''}`}
                style={style}
                aria-label={ariaLabel}
                aria-pressed={isSelected}
                title={ariaLabel}
                onClick={() => onSelectCategory(slice.category)}
              />
            );
          })}
        </div>
      ) : (
        <div className="spending-donut-wrap">
          <div className="spending-donut-stage">
            <svg
              viewBox="0 0 200 200"
              className="spending-donut-svg"
              role="group"
              aria-label="Category spending composition donut chart"
            >
              <circle
                cx="100"
                cy="100"
                r={DONUT_RADIUS}
                fill="none"
                className="spending-donut-track"
                strokeWidth="26"
              />
              {donutArcs.map(({ slice, drawLen, dashOffset }) => {
                const isSelected = isSliceSelected(slice);
                const isFocused = !slice.isOther && focusedKey === slice.key;
                const isDimmed = hasEmphasis && !isSelected && !isFocused;
                const ariaLabel = getSliceLabel(slice);
                const strokeColor = categoryColorVar(slice.colorToken);

                if (slice.isOther) {
                  return (
                    <circle
                      key={slice.key}
                      cx="100"
                      cy="100"
                      r={DONUT_RADIUS}
                      fill="none"
                      stroke={strokeColor}
                      strokeWidth="26"
                      strokeDasharray={`${drawLen} ${DONUT_CIRCUMFERENCE}`}
                      strokeDashoffset={dashOffset}
                      transform="rotate(-90 100 100)"
                      className={`spending-donut-slice is-other${isDimmed ? ' is-dimmed' : ''}`}
                      role="img"
                      aria-label={ariaLabel}
                    >
                      <title>{ariaLabel}</title>
                    </circle>
                  );
                }
                return (
                  <g key={slice.key}>
                    {(isFocused || isSelected) && (
                      <>
                        <circle
                          cx="100"
                          cy="100"
                          r={DONUT_RADIUS + 16}
                          fill="none"
                          strokeWidth="3"
                          strokeDasharray={`${drawLen * ((DONUT_RADIUS + 16) / DONUT_RADIUS)} ${DONUT_CIRCUMFERENCE * ((DONUT_RADIUS + 16) / DONUT_RADIUS)}`}
                          strokeDashoffset={dashOffset * ((DONUT_RADIUS + 16) / DONUT_RADIUS)}
                          transform="rotate(-90 100 100)"
                          className={`spending-donut-halo${isFocused ? ' is-focused' : ''}`}
                          aria-hidden="true"
                        />
                        <circle
                          cx="100"
                          cy="100"
                          r={DONUT_RADIUS - 16}
                          fill="none"
                          strokeWidth="3"
                          strokeDasharray={`${drawLen * ((DONUT_RADIUS - 16) / DONUT_RADIUS)} ${DONUT_CIRCUMFERENCE * ((DONUT_RADIUS - 16) / DONUT_RADIUS)}`}
                          strokeDashoffset={dashOffset * ((DONUT_RADIUS - 16) / DONUT_RADIUS)}
                          transform="rotate(-90 100 100)"
                          className={`spending-donut-halo${isFocused ? ' is-focused' : ''}`}
                          aria-hidden="true"
                        />
                      </>
                    )}
                    <circle
                      cx="100"
                      cy="100"
                      r={DONUT_RADIUS}
                      fill="none"
                      stroke={strokeColor}
                      strokeWidth={isSelected || isFocused ? 28 : 26}
                      strokeDasharray={`${drawLen} ${DONUT_CIRCUMFERENCE}`}
                      strokeDashoffset={dashOffset}
                      transform="rotate(-90 100 100)"
                      className={`spending-donut-slice is-interactive${
                        isSelected ? ' is-selected' : ''
                      }${isFocused ? ' is-focused' : ''}${isDimmed ? ' is-dimmed' : ''}`}
                      role="button"
                      tabIndex={0}
                      aria-label={ariaLabel}
                      aria-pressed={isSelected}
                      onFocus={() => setFocusedKey(slice.key)}
                      onBlur={() => setFocusedKey((prev) => (prev === slice.key ? '' : prev))}
                      onClick={() => onSelectCategory(slice.category)}
                      onKeyDown={(e) => handleKeyToggle(e, slice)}
                    >
                      <title>{ariaLabel}</title>
                    </circle>
                  </g>
                );
              })}
            </svg>
            <div className="spending-donut-center" aria-hidden="true">
              <span className="spending-donut-center-label">Net Spend</span>
              <strong className="spending-donut-center-value mono tabular">
                {formatMinor(totalNetMinor, groupCurrency)}
              </strong>
            </div>
          </div>
        </div>
      )}

      <ul className="spending-comp-legend" role="list">
        {colorInfo.slices.map((slice) => {
          const isSelected = isSliceSelected(slice);
          const swatchStyle = { backgroundColor: categoryColorVar(slice.colorToken) };
          if (slice.isOther) {
            return (
              <li key={slice.key} className="spending-comp-legend-item">
                <span
                  className="spending-comp-legend-static"
                  title={slice.bundledCategories.join(', ')}
                >
                  <span className="spending-comp-swatch" style={swatchStyle} aria-hidden="true" />
                  <span className="spending-comp-legend-name">
                    {slice.label} ({slice.bundledCategories.length})
                  </span>
                  <span className="visually-hidden">: {slice.bundledCategories.join(', ')}</span>
                  <span className="hint tabular">{slice.pct}%</span>
                </span>
              </li>
            );
          }
          const icon = resolveCategoryIcon(slice.category, groupCategoryIcons);
          return (
            <li key={slice.key} className="spending-comp-legend-item">
              <button
                type="button"
                className={`spending-comp-legend-btn${isSelected ? ' is-selected' : ''}`}
                aria-pressed={isSelected}
                onClick={() => onSelectCategory(slice.category)}
              >
                <span className="spending-comp-swatch" style={swatchStyle} aria-hidden="true" />
                <span aria-hidden="true">{icon}</span>
                <span className="spending-comp-legend-name">{slice.label}</span>
                <span className="hint tabular">{slice.pct}%</span>
              </button>
            </li>
          );
        })}
      </ul>
    </div>
  );
}
