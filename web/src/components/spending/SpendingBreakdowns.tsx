import type { ReactNode } from 'react';
import type { CategorySpendingDTO, SpendingSummaryDTO, TagSpendingDTO } from '../../api/client';
import { resolveCategoryIcon } from '../../lib/categories';
import {
  type CategoryColorMapResult,
  categoryColorVar,
  computeCategorySharePct,
  normalizeCategoryColorKey,
} from '../../lib/categoryColors';
import { formatMinor } from '../../lib/money';
import { isSpendingCategorySelected, isSpendingTagSelected } from '../../lib/spending';
import { type CompositionChartMode, SpendingCompositionChart } from './SpendingCompositionChart';

export interface SpendingCategoryBreakdownCardProps {
  summary: SpendingSummaryDTO;
  summaryMatchesPeriod: boolean;
  summaryMatchesFilters: boolean;
  periodLabel: string;
  groupCurrency: string;
  groupCategoryIcons?: Record<string, string>;
  isMyShare: boolean;
  sortedCategories: CategorySpendingDTO[];
  catColorInfo: CategoryColorMapResult;
  maxCatNet: number;
  activeCategories: string[];
  compositionMode: CompositionChartMode;
  onCompositionModeChange: (mode: CompositionChartMode) => void;
  onBarSelectCategory: (category: string) => void;
  layoutControls?: ReactNode;
}

export function SpendingCategoryBreakdownCard({
  summary,
  summaryMatchesPeriod,
  summaryMatchesFilters,
  periodLabel,
  groupCurrency,
  groupCategoryIcons,
  isMyShare,
  sortedCategories,
  catColorInfo,
  maxCatNet,
  activeCategories,
  compositionMode,
  onCompositionModeChange,
  onBarSelectCategory,
  layoutControls,
}: SpendingCategoryBreakdownCardProps) {
  return (
    <article className="card stack-md">
      <div className="flex-between spending-breakdown-header">
        <h3 className="history-heading">Category Breakdown</h3>
        <div className="spending-card-head-actions">
          <span className="hint tabular">
            {sortedCategories.length} {sortedCategories.length === 1 ? 'category' : 'categories'}
          </span>
          {layoutControls}
        </div>
      </div>

      {summaryMatchesPeriod && sortedCategories.length > 0 && (
        <SpendingCompositionChart
          colorInfo={catColorInfo}
          totalNetMinor={summary.net_spend_minor}
          groupCurrency={groupCurrency}
          groupCategoryIcons={groupCategoryIcons}
          activeCategories={activeCategories}
          onSelectCategory={onBarSelectCategory}
          mode={compositionMode}
          onModeChange={onCompositionModeChange}
        />
      )}

      {sortedCategories.length === 0 ? (
        <p className="muted" style={{ margin: 0, fontSize: '0.85rem' }}>
          No categorized spending in {periodLabel}.
        </p>
      ) : (
        <div className="spending-tag-list">
          {sortedCategories.map((item) => {
            const pct = Math.max(
              0,
              Math.min(100, Math.round((Math.max(0, item.net_spend_minor) / maxCatNet) * 100)),
            );
            const sharePct = computeCategorySharePct(
              item.net_spend_minor,
              summary.net_spend_minor,
              catColorInfo.hasNegative,
            );
            const catToken =
              catColorInfo.colorByKey.get(normalizeCategoryColorKey(item.category)) ?? 'cat-other';
            const catColor = categoryColorVar(catToken);
            const catIcon = resolveCategoryIcon(item.category, groupCategoryIcons);
            const isSelected = isSpendingCategorySelected(activeCategories, item.category);
            return (
              <button
                key={item.category}
                type="button"
                className={`spending-tag-row spending-bar-btn${isSelected ? ' is-selected' : ''}`}
                aria-pressed={isSelected}
                onClick={() => onBarSelectCategory(item.category)}
              >
                <div className="spending-tag-head">
                  <span className="spending-tag-name spending-cat-name-enriched">
                    <span
                      className="spending-cat-swatch"
                      style={{ backgroundColor: catColor }}
                      aria-hidden="true"
                    />
                    <span aria-hidden="true">{catIcon}</span>
                    <span>{item.category}</span>
                  </span>
                  <span className="spending-tag-amounts mono tabular">
                    <strong>{formatMinor(item.net_spend_minor, groupCurrency)}</strong>{' '}
                    {sharePct !== null && (
                      <span className="hint spending-tag-callout tabular">{sharePct}%</span>
                    )}
                    {summaryMatchesFilters &&
                      item.delta_minor !== undefined &&
                      item.delta_minor !== 0 && (
                        <span
                          className={`spending-tag-callout spending-cat-delta tabular ${
                            item.delta_minor > 0 ? 'tone-neg' : 'tone-pos'
                          }`}
                          title={
                            summary.insights?.prior_period_label
                              ? `vs ${formatMinor(item.prior_net_minor ?? 0, groupCurrency)} in ${summary.insights.prior_period_label}`
                              : undefined
                          }
                        >
                          <span aria-hidden="true">{item.delta_minor > 0 ? '▲' : '▼'}</span>{' '}
                          <span className="visually-hidden">
                            {item.delta_minor > 0 ? 'increased by ' : 'decreased by '}
                          </span>
                          <span aria-hidden="true">{item.delta_minor > 0 ? '+' : '-'}</span>
                          {formatMinor(Math.abs(item.delta_minor), groupCurrency)}
                          {summary.insights?.prior_period_label ? (
                            <span className="visually-hidden">
                              {' '}
                              vs {summary.insights.prior_period_label}
                            </span>
                          ) : null}
                        </span>
                      )}
                    {item.confirmed_refunds_minor > 0 && (
                      <span className="tone-pos spending-tag-callout">
                        (after -{formatMinor(item.confirmed_refunds_minor, groupCurrency)}{' '}
                        {isMyShare ? 'credit' : 'refund'})
                      </span>
                    )}
                    {item.pending_refunds_minor > 0 && (
                      <span className="tone-warn spending-tag-callout">
                        ({formatMinor(item.pending_refunds_minor, groupCurrency)} pending)
                      </span>
                    )}
                  </span>
                </div>
                <div className="spending-bar-track" aria-hidden="true">
                  <div
                    className="spending-bar-fill spending-bar-fill-category"
                    style={{ inlineSize: `${pct}%`, backgroundColor: catColor }}
                  />
                </div>
              </button>
            );
          })}
        </div>
      )}

      <p className="hint" style={{ margin: 0 }}>
        Line items on mixed receipts are allocated proportionally with tax and tip, so Category
        Breakdown sums directly to Net Spend. Click any bar to filter.
      </p>
    </article>
  );
}

export interface SpendingTagBreakdownCardProps {
  periodLabel: string;
  groupCurrency: string;
  isMyShare: boolean;
  sortedTags: TagSpendingDTO[];
  maxTagNet: number;
  tagCountLabel: string;
  activeTags: string[];
  activeUntagged: boolean;
  onBarSelectTagItem: (item: TagSpendingDTO) => void;
  layoutControls?: ReactNode;
}

export function SpendingTagBreakdownCard({
  periodLabel,
  groupCurrency,
  isMyShare,
  sortedTags,
  maxTagNet,
  tagCountLabel,
  activeTags,
  activeUntagged,
  onBarSelectTagItem,
  layoutControls,
}: SpendingTagBreakdownCardProps) {
  return (
    <article className="card stack-md">
      <div className="flex-between spending-breakdown-header">
        <h3 className="history-heading">Tag Breakdown</h3>
        <div className="spending-card-head-actions">
          <span className="hint tabular">{tagCountLabel}</span>
          {layoutControls}
        </div>
      </div>

      {sortedTags.length === 0 ? (
        <p className="muted" style={{ margin: 0, fontSize: '0.85rem' }}>
          No tagged expenses in {periodLabel}. Add tags to expenses to see tag rollups.
        </p>
      ) : (
        <div className="spending-tag-list">
          {sortedTags.map((item) => {
            const pct = Math.max(
              0,
              Math.min(100, Math.round((Math.max(0, item.net_spend_minor) / maxTagNet) * 100)),
            );
            const isUntaggedItem = Boolean(item.untagged);
            const isSelected = isUntaggedItem
              ? activeUntagged
              : isSpendingTagSelected(activeTags, item.tag);
            const rowKey = isUntaggedItem ? '__untagged__' : `tag:${item.tag}`;
            return (
              <button
                key={rowKey}
                type="button"
                className={`spending-tag-row spending-bar-btn${isSelected ? ' is-selected' : ''}`}
                aria-pressed={isSelected}
                onClick={() => onBarSelectTagItem(item)}
              >
                <div className="spending-tag-head">
                  <span
                    className={`spending-tag-name${
                      isUntaggedItem ? ' spending-tag-name-untagged' : ''
                    }`}
                  >
                    {isUntaggedItem ? 'No tag' : `#${item.tag}`}
                  </span>
                  <span className="spending-tag-amounts mono tabular">
                    <strong>{formatMinor(item.net_spend_minor, groupCurrency)}</strong>
                    {item.confirmed_refunds_minor > 0 && (
                      <span className="tone-pos spending-tag-callout">
                        (after -{formatMinor(item.confirmed_refunds_minor, groupCurrency)}{' '}
                        {isMyShare ? 'credit' : 'refund'})
                      </span>
                    )}
                    {item.pending_refunds_minor > 0 && (
                      <span className="tone-warn spending-tag-callout">
                        ({formatMinor(item.pending_refunds_minor, groupCurrency)} pending)
                      </span>
                    )}
                  </span>
                </div>
                <div className="spending-bar-track" aria-hidden="true">
                  <div
                    className={`spending-bar-fill${
                      isUntaggedItem ? ' spending-bar-fill-untagged' : ''
                    }`}
                    style={{ inlineSize: `${pct}%` }}
                  />
                </div>
              </button>
            );
          })}
        </div>
      )}

      <p className="hint" style={{ margin: 0 }}>
        Multi-tagged expenses appear under each tag while headline Net Spend counts every expense
        once. Click any bar to filter.
      </p>
    </article>
  );
}
