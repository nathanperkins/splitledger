import { type ReactNode, useRef, useState } from 'react';
import type { SpendingItemDTO } from '../../api/client';
import { formatMinor } from '../../lib/money';
import {
  formatSpendingItemsCount,
  paginateSpendingItems,
  type SpendingItemsTotals,
} from '../../lib/spending';
import { SpendingPaginationNav } from './SpendingPaginationNav';

interface SpendingTagsMatchingCardProps {
  selectedTagTitle: string;
  selectedCategory: string;
  sharedOnly: boolean;
  isMyShare?: boolean;
  filteredItems: SpendingItemDTO[];
  filteredTotals: SpendingItemsTotals;
  groupCurrency: string;
  renderItem: (item: SpendingItemDTO) => ReactNode;
}

export function SpendingTagsMatchingCard({
  selectedTagTitle,
  selectedCategory,
  sharedOnly,
  isMyShare = false,
  filteredItems,
  filteredTotals,
  groupCurrency,
  renderItem,
}: SpendingTagsMatchingCardProps) {
  const cardRef = useRef<HTMLElement | null>(null);
  const resetKey = `${selectedTagTitle}|${selectedCategory}|${sharedOnly}|${isMyShare}|${filteredItems.length}`;
  const [lastResetKey, setLastResetKey] = useState(resetKey);
  const [page, setPage] = useState(1);

  if (lastResetKey !== resetKey) {
    setLastResetKey(resetKey);
    setPage(1);
  }

  const paged = paginateSpendingItems(filteredItems, page);

  const handlePageChange = (nextPage: number) => {
    setPage(nextPage);
    const el = cardRef.current;
    if (el && el.getBoundingClientRect().top < 0) {
      const reduced =
        typeof window.matchMedia === 'function' &&
        window.matchMedia('(prefers-reduced-motion: reduce)').matches;
      el.scrollIntoView({ behavior: reduced ? 'auto' : 'smooth', block: 'start' });
    }
  };

  return (
    <article
      ref={cardRef}
      className="card stack-md spending-matching-card"
      aria-labelledby="spending-tags-items-heading"
    >
      <div className="spending-matching-header">
        <div>
          <h3 id="spending-tags-items-heading" className="history-heading">
            Matching Expenses &amp; Refunds
          </h3>
          <p className="card-meta" style={{ margin: '0.15rem 0 0' }}>
            {selectedTagTitle}
            {selectedCategory ? ` · ${selectedCategory}` : ''}
            {' · All-Time'}
            {sharedOnly ? ' · Shared only' : ''}
          </p>
        </div>
        <div className="spending-matching-summary mono tabular">
          <span className="hint">{formatSpendingItemsCount(filteredItems)}</span>
          <strong className={filteredTotals.netMinor < 0 ? 'tone-pos' : undefined}>
            Net {formatMinor(filteredTotals.netMinor, groupCurrency)}
          </strong>
        </div>
      </div>

      {filteredItems.length === 0 ? (
        <p className="muted" style={{ margin: 0, fontSize: '0.85rem' }}>
          {selectedCategory
            ? `No expenses or refunds match ${selectedCategory} under ${selectedTagTitle}.`
            : `No expenses or refunds recorded under ${selectedTagTitle}.`}
        </p>
      ) : (
        <>
          <div className="feed-list spending-match-list">{paged.items.map(renderItem)}</div>
          <SpendingPaginationNav
            page={paged.page}
            totalPages={paged.totalPages}
            startIndex={paged.startIndex}
            endIndex={paged.endIndex}
            totalItems={paged.totalItems}
            ariaLabel="Matching tag expenses pagination"
            onPageChange={handlePageChange}
          />
        </>
      )}
    </article>
  );
}
