import type { ReactNode } from 'react';
import type { SpendingItemDTO } from '../../api/client';
import { formatMinor } from '../../lib/money';
import { formatSpendingItemsCount, type SpendingItemsTotals } from '../../lib/spending';

interface SpendingTagsMatchingCardProps {
  selectedTagTitle: string;
  selectedCategory: string;
  sharedOnly: boolean;
  filteredItems: SpendingItemDTO[];
  filteredTotals: SpendingItemsTotals;
  groupCurrency: string;
  renderItem: (item: SpendingItemDTO) => ReactNode;
}

export function SpendingTagsMatchingCard({
  selectedTagTitle,
  selectedCategory,
  sharedOnly,
  filteredItems,
  filteredTotals,
  groupCurrency,
  renderItem,
}: SpendingTagsMatchingCardProps) {
  return (
    <article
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
        <div className="feed-list spending-match-list">{filteredItems.map(renderItem)}</div>
      )}
    </article>
  );
}
