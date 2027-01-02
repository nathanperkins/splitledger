import { useEffect, useRef } from 'react';
import type { SpendingSummaryDTO } from '../../api/client';
import { formatDateWithYear } from '../../lib/dates';
import {
  SPENDING_SCOPE_OPTIONS,
  type SpendingScope,
  removeSpendingCategory,
  removeSpendingTag,
  resolveDisplayExcludedCategories,
  resolveDisplayExcludedTags,
  resolveDisplaySpendingCategories,
  resolveDisplaySpendingTags,
  toggleSpendingCategory,
  toggleSpendingTag,
} from '../../lib/spending';
import { CategoryFilterPopover } from '../ui/CategoryFilterPopover';
import { TagFilterPopover } from '../ui/TagFilterPopover';
import { SpendingFilterHelp } from './SpendingFilterHelp';

const SCOPE_TITLES: Record<SpendingScope, string> = {
  group: 'Full total of group expenses ($100 split 50/50 counts as $100).',
  my_share: 'Only your owed split minus your refund credits ($100 split 50/50 counts as $50).',
};

interface SpendingHeaderFiltersProps {
  groupId: string | null;
  scope: SpendingScope;
  onChangeScope: (nextScope: SpendingScope) => void;
  sharedOnly: boolean;
  onChangeSharedOnly: (next: boolean) => void;
  involvedOnly: boolean;
  onChangeInvolvedOnly: (next: boolean) => void;
  displayedCategories: string[];
  activeCategories: string[];
  excludedCategories: string[];
  groupCategoryIcons?: Record<string, string>;
  onChangeCategories: (categories: string[]) => void;
  onUpdateCategoryFilters: (next: { included: string[]; excluded: string[] }) => void;
  showTagsFilterGroup: boolean;
  displayedTags: string[];
  activeTags: string[];
  excludedTags: string[];
  activeUntagged: boolean;
  excludedUntagged: boolean;
  showUntaggedChip: boolean;
  onChangeTags: (tags: string[]) => void;
  onSelectUntagged: (untagged: boolean) => void;
  onUpdateTagFilters: (next: {
    includedTags: string[];
    includedUntagged: boolean;
    excludedTags: string[];
    excludedUntagged: boolean;
  }) => void;
  onClearTagFilter: () => void;
  selectedDay: string;
  onClearDay: () => void;
  activeMerchantKey: string;
  selectedMerchantName: string;
  onClearMerchant: () => void;
  hasActiveFilter: boolean;
  onClearAllFilters: () => void;
  summary: SpendingSummaryDTO | null;
  summaryMatchesFilters: boolean;
}

interface ActiveChip {
  key: string;
  label: string;
  removeLabel: string;
  isExclude?: boolean;
  onRemove: () => void;
}

export function SpendingHeaderFilters({
  groupId,
  scope,
  onChangeScope,
  sharedOnly,
  onChangeSharedOnly,
  involvedOnly,
  onChangeInvolvedOnly,
  displayedCategories,
  activeCategories,
  excludedCategories,
  groupCategoryIcons,
  onChangeCategories,
  onUpdateCategoryFilters,
  showTagsFilterGroup,
  displayedTags,
  activeTags,
  excludedTags,
  activeUntagged,
  excludedUntagged,
  showUntaggedChip,
  onChangeTags,
  onSelectUntagged,
  onUpdateTagFilters,
  onClearTagFilter,
  selectedDay,
  onClearDay,
  activeMerchantKey,
  selectedMerchantName,
  onClearMerchant,
  hasActiveFilter,
  onClearAllFilters,
  summary,
  summaryMatchesFilters,
}: SpendingHeaderFiltersProps) {
  const activeChips: ActiveChip[] = [];
  if (sharedOnly) {
    activeChips.push({
      key: 'shared-only',
      label: 'Shared only',
      removeLabel: 'Remove Shared only filter',
      onRemove: () => onChangeSharedOnly(false),
    });
  }
  if (scope === 'group' && involvedOnly) {
    activeChips.push({
      key: 'involved-only',
      label: 'Involving me',
      removeLabel: 'Remove Involving me filter',
      onRemove: () => onChangeInvolvedOnly(false),
    });
  }
  const resolvedCategories = resolveDisplaySpendingCategories(
    activeCategories,
    summary,
    summaryMatchesFilters,
  );
  for (const catLabel of resolvedCategories) {
    activeChips.push({
      key: `category:${catLabel.toLowerCase()}`,
      label: `Category: ${catLabel}`,
      removeLabel: `Remove Category ${catLabel} filter`,
      onRemove: () => onChangeCategories(toggleSpendingCategory(activeCategories, catLabel)),
    });
  }
  const resolvedExcludedCategories = resolveDisplayExcludedCategories(
    excludedCategories,
    summary,
    summaryMatchesFilters,
  );
  for (const catLabel of resolvedExcludedCategories) {
    activeChips.push({
      key: `exclude-category:${catLabel.toLowerCase()}`,
      label: `Exclude: ${catLabel}`,
      removeLabel: `Remove Exclude ${catLabel} filter`,
      isExclude: true,
      onRemove: () =>
        onUpdateCategoryFilters({
          included: activeCategories,
          excluded: removeSpendingCategory(excludedCategories, catLabel),
        }),
    });
  }
  const resolvedTags = resolveDisplaySpendingTags(activeTags, summary, summaryMatchesFilters);
  for (const tagLabel of resolvedTags) {
    activeChips.push({
      key: `tag:${tagLabel}`,
      label: `Tag: #${tagLabel}`,
      removeLabel: `Remove Tag #${tagLabel} filter`,
      onRemove: () => onChangeTags(toggleSpendingTag(activeTags, tagLabel)),
    });
  }
  if (activeUntagged) {
    activeChips.push({
      key: 'untagged',
      label: 'No tag',
      removeLabel: 'Remove No tag filter',
      onRemove: () => onSelectUntagged(false),
    });
  }
  const resolvedExcludedTags = resolveDisplayExcludedTags(
    excludedTags,
    summary,
    summaryMatchesFilters,
  );
  for (const tagLabel of resolvedExcludedTags) {
    activeChips.push({
      key: `exclude-tag:${tagLabel}`,
      label: `Exclude: #${tagLabel}`,
      removeLabel: `Remove Exclude #${tagLabel} filter`,
      isExclude: true,
      onRemove: () =>
        onUpdateTagFilters({
          includedTags: activeTags,
          includedUntagged: activeUntagged,
          excludedTags: removeSpendingTag(excludedTags, tagLabel),
          excludedUntagged,
        }),
    });
  }
  if (excludedUntagged) {
    activeChips.push({
      key: 'exclude-untagged',
      label: 'Exclude: No tag',
      removeLabel: 'Remove Exclude No tag filter',
      isExclude: true,
      onRemove: () =>
        onUpdateTagFilters({
          includedTags: activeTags,
          includedUntagged: activeUntagged,
          excludedTags,
          excludedUntagged: false,
        }),
    });
  }
  if (selectedDay) {
    const dayLabel = formatDateWithYear(selectedDay);
    activeChips.push({
      key: 'day',
      label: `Day: ${dayLabel}`,
      removeLabel: `Remove Day ${dayLabel} filter`,
      onRemove: onClearDay,
    });
  }
  if (activeMerchantKey) {
    const merchantLabel = selectedMerchantName || activeMerchantKey;
    activeChips.push({
      key: 'merchant',
      label: `Merchant: ${merchantLabel}`,
      removeLabel: `Remove Merchant ${merchantLabel} filter`,
      onRemove: onClearMerchant,
    });
  }

  const filterStripRef = useRef<HTMLDivElement>(null);
  const pillRefs = useRef<(HTMLButtonElement | null)[]>([]);
  const pendingFocusIndexRef = useRef<number | null>(null);
  const pendingFocusStripRef = useRef(false);

  useEffect(() => {
    if (pendingFocusStripRef.current) {
      pendingFocusStripRef.current = false;
      pendingFocusIndexRef.current = null;
      filterStripRef.current?.querySelector<HTMLButtonElement>('button')?.focus();
      return;
    }
    if (pendingFocusIndexRef.current !== null) {
      const targetIdx = pendingFocusIndexRef.current;
      pendingFocusIndexRef.current = null;
      if (!hasActiveFilter || activeChips.length === 0) {
        filterStripRef.current?.querySelector<HTMLButtonElement>('button')?.focus();
        return;
      }
      const clampedIdx = Math.min(targetIdx, activeChips.length - 1);
      pillRefs.current[clampedIdx]?.focus();
    }
  });

  return (
    <>
      <div ref={filterStripRef} className="spending-filter-strip">
        <div className="spending-segmented" role="group" aria-label="Spending scope">
          {SPENDING_SCOPE_OPTIONS.map((opt) => (
            <button
              key={opt.value}
              type="button"
              className="spending-segmented-btn"
              title={SCOPE_TITLES[opt.value]}
              aria-pressed={scope === opt.value}
              onClick={() => onChangeScope(opt.value)}
            >
              {opt.label}
            </button>
          ))}
        </div>

        <div
          className="spending-toggle-group"
          role="group"
          aria-label="Filter spending by expense type"
        >
          <button
            type="button"
            className={`spending-toggle-pill${sharedOnly ? ' is-active' : ''}`}
            title="Hides all personal expenses (including your own) so totals reflect shared items only."
            aria-pressed={sharedOnly}
            onClick={() => onChangeSharedOnly(!sharedOnly)}
          >
            Shared only
          </button>
        </div>

        {scope === 'group' && (
          <div
            className="spending-toggle-group"
            role="group"
            aria-label="Filter group spending by involvement"
          >
            <button
              type="button"
              className={`spending-toggle-pill${involvedOnly ? ' is-active' : ''}`}
              title="Keeps only expenses where you paid or owe a share, while still showing full group totals."
              aria-pressed={involvedOnly}
              onClick={() => onChangeInvolvedOnly(!involvedOnly)}
            >
              Involving me
            </button>
          </div>
        )}

        <SpendingFilterHelp />

        {displayedCategories.length > 0 && (
          <CategoryFilterPopover
            groupId={groupId}
            displayedCategories={displayedCategories}
            activeCategories={activeCategories}
            excludedCategories={excludedCategories}
            groupCategoryIcons={groupCategoryIcons}
            onChangeCategories={onChangeCategories}
            onUpdateCategoryFilters={onUpdateCategoryFilters}
            controlClassName="spending-category-control"
            triggerClassName="spending-category-trigger"
            groupAriaLabel="Select spending categories"
          />
        )}

        {showTagsFilterGroup && (
          <TagFilterPopover
            groupId={groupId}
            displayedTags={displayedTags}
            activeTags={activeTags}
            activeUntagged={activeUntagged}
            excludedTags={excludedTags}
            excludedUntagged={excludedUntagged}
            showUntaggedOption={showUntaggedChip}
            onChangeTags={onChangeTags}
            onSelectUntagged={onSelectUntagged}
            onUpdateTagFilters={onUpdateTagFilters}
            onClearTagFilter={onClearTagFilter}
            controlClassName="spending-tag-control"
            triggerClassName="spending-tag-trigger"
            groupAriaLabel="Select spending tags"
          />
        )}
      </div>

      {hasActiveFilter && activeChips.length > 0 && (
        <div className="spending-active-filters" role="group" aria-label="Active spending filters">
          {activeChips.map((chip, idx) => (
            <button
              key={chip.key}
              ref={(el) => {
                pillRefs.current[idx] = el;
              }}
              type="button"
              className={`spending-active-pill${chip.isExclude ? ' spending-active-pill-exclude' : ''}`}
              aria-label={chip.removeLabel}
              onClick={() => {
                pendingFocusIndexRef.current = idx;
                chip.onRemove();
              }}
            >
              <span className="spending-active-pill-text">{chip.label}</span>
              <span className="spending-active-pill-x" aria-hidden="true">
                ×
              </span>
            </button>
          ))}
          <button
            type="button"
            className="btn btn-sm spending-clear-filters-btn"
            onClick={() => {
              pendingFocusStripRef.current = true;
              onClearAllFilters();
            }}
          >
            Clear filters
          </button>
        </div>
      )}
    </>
  );
}
