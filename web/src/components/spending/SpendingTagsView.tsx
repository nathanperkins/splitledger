import { type ReactNode, useEffect, useMemo, useRef, useState } from 'react';
import {
  api,
  type SpendingItemDTO,
  type SpendingTagsResponseDTO,
} from '../../api/client';
import { resolveCategoryIcon } from '../../lib/categories';
import {
  buildCategoryColorMap,
  categoryColorVar,
  computeCategorySharePct,
  normalizeCategoryColorKey,
} from '../../lib/categoryColors';
import { formatMinor } from '../../lib/money';
import {
  type SpendingScope,
  computeSharedPersonalSplit,
  computeSpendingItemsTotals,
  filterSpendingItemsByCategory,
  formatSpendingDateSpan,
  formatSpendingItemsCount,
  formatSpendingTagCounts,
  normalizeSpendingCategory,
  normalizeSpendingTag,
} from '../../lib/spending';
import { SpendingWrappedCard } from './SpendingWrappedCard';

interface SpendingTagsViewProps {
  groupId: string | null;
  groupCurrency?: string;
  categoryIcons?: Record<string, string>;
  currentUserId?: string;
  scope: SpendingScope;
  activeTag: string;
  activeUntagged: boolean;
  onSelectTag: (tag: string) => void;
  onSelectUntagged: (untagged: boolean) => void;
  onAutoSelectTag: (tag: string, untagged: boolean) => void;
  onOpenExpense?: (expenseId: string) => void;
  refreshTick: number;
  renderItem: (item: SpendingItemDTO) => ReactNode;
}

export function SpendingTagsView({
  groupId,
  groupCurrency = 'USD',
  categoryIcons,
  currentUserId,
  scope,
  activeTag,
  activeUntagged,
  onSelectTag,
  onSelectUntagged,
  onAutoSelectTag,
  onOpenExpense,
  refreshTick,
  renderItem,
}: SpendingTagsViewProps) {
  const [data, setData] = useState<SpendingTagsResponseDTO | null>(null);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState('');
  const [searchQuery, setSearchQuery] = useState('');
  const [selectedCategory, setSelectedCategory] = useState('');

  const isMyShare = scope === 'my_share';

  useEffect(() => {
    setData(null);
    setError('');
    setSearchQuery('');
    setSelectedCategory('');
  }, [groupId]);

  useEffect(() => {
    setSelectedCategory('');
  }, [groupId, scope, activeTag, activeUntagged]);

  const lastTagsQueryKeyRef = useRef('');
  const hasDataRef = useRef(false);
  hasDataRef.current = data !== null;
  useEffect(() => {
    if (!groupId) return;
    const requestKey = JSON.stringify([groupId, scope, activeTag, activeUntagged]);
    const isSilentRefresh = hasDataRef.current && lastTagsQueryKeyRef.current === requestKey;
    lastTagsQueryKeyRef.current = requestKey;
    const controller = new AbortController();
    if (!isSilentRefresh) {
      setLoading(true);
      setError('');
    }
    const normalizedTag = activeUntagged ? '' : normalizeSpendingTag(activeTag);
    api
      .getSpendingTags(
        groupId,
        {
          tag: normalizedTag || undefined,
          untagged: activeUntagged,
          scope,
          includeItems: Boolean(normalizedTag || activeUntagged),
        },
        controller.signal,
      )
      .then((res) => {
        if (controller.signal.aborted) {
          return;
        }
        setData(res);
        setLoading(false);
        if (!normalizedTag && !activeUntagged && res.tags.length > 0) {
          const top = res.tags[0];
          onAutoSelectTag(top.untagged ? '' : top.tag, Boolean(top.untagged));
        }
      })
      .catch((err) => {
        if (!controller.signal.aborted && !isSilentRefresh) {
          setError(
            err instanceof Error ? err.message : 'Failed to load tag summaries.',
          );
          setLoading(false);
        }
      });
    return () => controller.abort();
  }, [groupId, scope, activeTag, activeUntagged, refreshTick, onAutoSelectTag]);

  const normalizedActiveTag = activeUntagged ? '' : normalizeSpendingTag(activeTag);
  const hasSelection = Boolean(activeUntagged || normalizedActiveTag);
  const matchesScope =
    data !== null && data.group_id === groupId && data.scope === scope;
  const tagsList = useMemo(() => (matchesScope ? data.tags : []), [matchesScope, data]);

  const detailMatches =
    matchesScope &&
    hasSelection &&
    Boolean(data.shared_vs_personal) &&
    (activeUntagged
      ? Boolean(data.untagged)
      : !data.untagged &&
        normalizeSpendingTag(data.selected_tag) === normalizedActiveTag);

  const filteredTags = useMemo(() => {
    const raw = searchQuery.trim().replace(/^#+/, '').toLowerCase();
    if (!raw) {
      return tagsList;
    }
    return tagsList.filter((item) => {
      if (item.untagged) {
        return 'no tag'.includes(raw) || 'untagged'.includes(raw);
      }
      return item.tag.toLowerCase().includes(raw);
    });
  }, [tagsList, searchQuery]);

  const realTagCount = tagsList.filter((t) => !t.untagged).length;
  const hasUntaggedRow = tagsList.some((t) => t.untagged);
  const directoryCountLabel = hasUntaggedRow
    ? realTagCount === 0
      ? 'untagged only'
      : `${realTagCount} ${realTagCount === 1 ? 'tag' : 'tags'} + untagged`
    : `${realTagCount} ${realTagCount === 1 ? 'tag' : 'tags'}`;

  const sortedCategories = useMemo(() => {
    if (!detailMatches || !data) {
      return [];
    }
    return [...data.by_category].sort((a, b) => {
      if (b.net_spend_minor !== a.net_spend_minor) {
        return b.net_spend_minor - a.net_spend_minor;
      }
      return a.category.localeCompare(b.category);
    });
  }, [detailMatches, data]);

  const catColorInfo = useMemo(
    () => buildCategoryColorMap(sortedCategories),
    [sortedCategories],
  );

  const maxCatNet = Math.max(
    1,
    ...sortedCategories.map((c) => Math.max(0, c.net_spend_minor)),
  );

  const allItems = useMemo(() => (detailMatches && data?.items ? data.items : []), [detailMatches, data]);
  const filteredItems = useMemo(
    () => filterSpendingItemsByCategory(allItems, selectedCategory),
    [allItems, selectedCategory],
  );
  const filteredTotals = useMemo(
    () => computeSpendingItemsTotals(filteredItems),
    [filteredItems],
  );

  const selectedTagTitle = activeUntagged ? 'No tag' : `#${normalizedActiveTag}`;
  const exactSpan =
    detailMatches && data
      ? formatSpendingDateSpan(data.from_date, data.to_date, 'exact')
      : '';
  const isStaleDetail = hasSelection && !detailMatches && loading;
  const splitDisplay =
    detailMatches && data?.shared_vs_personal
      ? computeSharedPersonalSplit(data.shared_vs_personal)
      : null;

  const splitAriaLabel = useMemo(() => {
    if (!detailMatches || !data?.shared_vs_personal || !splitDisplay) {
      return '';
    }
    const sp = data.shared_vs_personal;
    const sharedPart =
      splitDisplay.sharedPct !== null
        ? `Shared ${formatMinor(sp.shared_net_minor, groupCurrency)} (${splitDisplay.sharedPct}%)`
        : `Shared ${formatMinor(sp.shared_net_minor, groupCurrency)}`;
    const personalPart =
      splitDisplay.personalPct !== null
        ? `Personal ${formatMinor(sp.personal_net_minor, groupCurrency)} (${splitDisplay.personalPct}%)`
        : `Personal ${formatMinor(sp.personal_net_minor, groupCurrency)}`;
    return `${sharedPart}, ${personalPart}`;
  }, [detailMatches, data, splitDisplay, groupCurrency]);

  const maxMemberNet = useMemo(() => {
    if (!detailMatches || !data) {
      return 1;
    }
    return Math.max(
      1,
      ...data.by_member.map((m) => Math.max(0, m.net_spend_minor)),
    );
  }, [detailMatches, data]);

  const hasNegativeMember = useMemo(
    () =>
      Boolean(
        detailMatches &&
          data &&
          data.by_member.some((m) => m.net_spend_minor < 0),
      ),
    [detailMatches, data],
  );

  if (!groupId) {
    return null;
  }

  const trimmedSearch = searchQuery.trim();

  return (
    <div className="spending-tags-layout">
      {error && (
        <div className="alert alert-danger spending-tags-alert" role="alert">
          {error}
        </div>
      )}

      {!matchesScope && !error ? (
        <div className="card spending-tags-full">
          <p className="muted" style={{ margin: 0 }}>
            Loading tag summaries…
          </p>
        </div>
      ) : error && !matchesScope ? null : matchesScope && tagsList.length === 0 && !hasSelection ? (
        <div className="empty-cycle spending-tags-full">
          {isMyShare
            ? 'No expenses or refund credits in your share yet. Add an expense or tag expenses to see all-time tag summaries.'
            : 'No expenses or refunds recorded yet. Add an expense or tag expenses to see all-time tag summaries.'}
        </div>
      ) : (
        <div className="spending-tags-grid">
          <aside
            className="card stack-sm spending-tags-sidebar"
            aria-label="Tag directory"
          >
            <div className="flex-between">
              <h3 className="history-heading">All Tags</h3>
              <span className="hint tabular">{directoryCountLabel}</span>
            </div>

            <div className="spending-tags-search-row">
              <label htmlFor="spending-tags-search" className="visually-hidden">
                Search tags
              </label>
              <input
                id="spending-tags-search"
                type="search"
                className="input spending-tags-search"
                placeholder="Filter tags…"
                value={searchQuery}
                onChange={(e) => setSearchQuery(e.target.value)}
                autoComplete="off"
              />
            </div>

            {filteredTags.length === 0 ? (
              <p className="muted" style={{ margin: 0, fontSize: '0.85rem' }}>
                {trimmedSearch === ''
                  ? 'No tags yet.'
                  : `No tags match “${trimmedSearch}”.`}
              </p>
            ) : (
              <ul className="spending-tags-list">
                {filteredTags.map((item) => {
                  const isUntagged = Boolean(item.untagged);
                  const isSelected = isUntagged
                    ? activeUntagged
                    : !activeUntagged && normalizedActiveTag === item.tag;
                  const span = formatSpendingDateSpan(
                    item.first_date,
                    item.last_date,
                    'month',
                  );
                  const countText = formatSpendingTagCounts(
                    item.expense_count,
                    item.refund_count,
                  );
                  const rowKey = isUntagged ? '__untagged__' : `tag:${item.tag}`;

                  return (
                    <li key={rowKey}>
                      <button
                        type="button"
                        className={`spending-tags-item${isSelected ? ' is-selected' : ''}`}
                        aria-pressed={isSelected}
                        onClick={() => {
                          if (isUntagged) {
                            onSelectUntagged(true);
                          } else {
                            onSelectTag(item.tag);
                          }
                        }}
                      >
                        <div className="spending-tags-item-top">
                          <span
                            className={`spending-tags-item-name${
                              isUntagged ? ' spending-tag-name-untagged' : ''
                            }`}
                          >
                            {isUntagged ? 'No tag' : `#${item.tag}`}
                          </span>
                          <strong
                            className={`mono tabular spending-tags-item-net${
                              item.net_spend_minor < 0 ? ' tone-pos' : ''
                            }`}
                          >
                            {formatMinor(item.net_spend_minor, groupCurrency)}
                          </strong>
                        </div>
                        <div className="spending-tags-item-meta">
                          {span && <span>{span}</span>}
                          {span && <span aria-hidden="true">·</span>}
                          <span>{countText}</span>
                        </div>
                        {item.pending_refunds_minor > 0 && (
                          <div className="spending-tags-item-pending tone-warn tabular">
                            {formatMinor(item.pending_refunds_minor, groupCurrency)} pending
                          </div>
                        )}
                      </button>
                    </li>
                  );
                })}
              </ul>
            )}
          </aside>

          <div
            className={`stack-md spending-tags-detail spending-stale-region${
              isStaleDetail ? ' is-loading' : ''
            }`}
            aria-busy={isStaleDetail ? true : undefined}
          >
            {!hasSelection ? (
              <div className="card">
                <p className="muted" style={{ margin: 0 }}>
                  Select a tag to view its all-time spending summary.
                </p>
              </div>
            ) : !detailMatches && loading ? (
              <div className="card">
                <p className="muted" style={{ margin: 0 }}>
                  Loading summary for {selectedTagTitle}…
                </p>
              </div>
            ) : detailMatches && data && data.shared_vs_personal ? (
              <>
                <div className="card spending-tags-detail-head">
                  <div className="spending-tags-detail-title-row">
                    <div>
                      <h3 className="spending-tags-detail-title">
                        {selectedTagTitle}
                      </h3>
                      <p className="card-meta" style={{ margin: '0.15rem 0 0' }}>
                        {exactSpan
                          ? `${exactSpan} · ${isMyShare ? 'Your share' : 'Group total'}`
                          : `No active expenses or refunds recorded${isMyShare ? ' in your share' : ''}`}
                      </p>
                    </div>
                    <span className="badge badge-accent">All-Time</span>
                  </div>
                </div>

                <div className="spending-stat-grid">
                  <article className="card spending-stat-card">
                    <div className="spending-stat-label">Gross Spend</div>
                    <div className="spending-stat-value mono tabular">
                      {formatMinor(data.gross_spend_minor, groupCurrency)}
                    </div>
                    <div className="spending-stat-sub">
                      {isMyShare ? 'Your owed share' : 'Non-deleted expenses'}
                    </div>
                  </article>

                  <article className="card spending-stat-card">
                    <div className="spending-stat-label">Confirmed Refunds</div>
                    <div className="spending-stat-value mono tabular tone-pos">
                      {data.confirmed_refunds_minor > 0
                        ? `-${formatMinor(data.confirmed_refunds_minor, groupCurrency)}`
                        : formatMinor(0, groupCurrency)}
                    </div>
                    <div className="spending-stat-sub">
                      {isMyShare ? 'Your credited refunds' : 'Subtracted from Net Spend'}
                    </div>
                  </article>

                  <article className="card spending-stat-card spending-stat-card-net">
                    <div className="spending-stat-label">Net Spend</div>
                    <div
                      className={`spending-stat-value mono tabular${
                        data.net_spend_minor < 0 ? ' tone-pos' : ''
                      }`}
                    >
                      {formatMinor(data.net_spend_minor, groupCurrency)}
                    </div>
                    <div className="spending-stat-sub">
                      {data.net_spend_minor < 0
                        ? 'Net credit (refunds > spend)'
                        : isMyShare
                          ? 'Your share minus credits'
                          : 'Gross minus Confirmed'}
                    </div>
                  </article>

                  <article className="card spending-stat-card">
                    <div className="spending-stat-label">Pending Returns</div>
                    <div className="spending-stat-value mono tabular tone-warn">
                      {formatMinor(data.pending_refunds_minor, groupCurrency)}
                    </div>
                    <div className="spending-stat-sub">
                      {isMyShare ? 'Pending credits (excluded)' : 'Excluded from Net Spend'}
                    </div>
                  </article>
                </div>

                {data.wrapped && (
                  <SpendingWrappedCard
                    wrapped={data.wrapped}
                    contextLabel={selectedTagTitle}
                    groupCurrency={groupCurrency}
                    groupCategoryIcons={categoryIcons}
                    currentUserId={currentUserId}
                    isMyShare={isMyShare}
                    showByMember={false}
                    onOpenExpense={onOpenExpense}
                  />
                )}

                <article
                  className="card stack-sm"
                  aria-labelledby="spending-tags-split-heading"
                >
                  <div className="flex-between">
                    <h3 id="spending-tags-split-heading" className="history-heading">
                      Shared vs. Personal
                    </h3>
                    <span className="hint">
                      {isMyShare ? 'Your share' : 'All members'}
                    </span>
                  </div>

                  {splitDisplay && !splitDisplay.isEmpty ? (
                    <div
                      className="spending-split-bar"
                      role="img"
                      aria-label={splitAriaLabel}
                    >
                      {splitDisplay.barSharedWidthPct > 0 && (
                        <div
                          className="spending-split-seg spending-split-seg-shared"
                          style={{ inlineSize: `${splitDisplay.barSharedWidthPct}%` }}
                        />
                      )}
                      {splitDisplay.barPersonalWidthPct > 0 && (
                        <div
                          className="spending-split-seg spending-split-seg-personal"
                          style={{ inlineSize: `${splitDisplay.barPersonalWidthPct}%` }}
                        />
                      )}
                    </div>
                  ) : (
                    <div
                      className="spending-split-bar is-empty"
                      role="img"
                      aria-label={splitAriaLabel || 'No shared or personal spend'}
                    />
                  )}

                  <dl className="spending-split-legend">
                    <div className="spending-split-legend-item">
                      <dt className="spending-split-label">
                        <span
                          className="spending-split-swatch spending-split-seg-shared"
                          aria-hidden="true"
                        />
                        <span>Shared</span>
                      </dt>
                      <dd className="spending-split-values">
                        <strong
                          className={`mono tabular${
                            data.shared_vs_personal.shared_net_minor < 0 ? ' tone-pos' : ''
                          }`}
                        >
                          {formatMinor(
                            data.shared_vs_personal.shared_net_minor,
                            groupCurrency,
                          )}
                        </strong>
                        {splitDisplay?.sharedPct !== null && splitDisplay ? (
                          <span className="hint tabular">{splitDisplay.sharedPct}%</span>
                        ) : data.shared_vs_personal.shared_net_minor < 0 ? (
                          <span className="hint tone-pos">Net credit</span>
                        ) : null}
                        {(data.shared_vs_personal.shared_confirmed_refunds_minor > 0 ||
                          data.shared_vs_personal.shared_pending_refunds_minor > 0) && (
                          <span className="spending-split-meta tabular">
                            Gross{' '}
                            {formatMinor(
                              data.shared_vs_personal.shared_gross_minor,
                              groupCurrency,
                            )}
                            {data.shared_vs_personal.shared_confirmed_refunds_minor > 0 &&
                              ` · -${formatMinor(data.shared_vs_personal.shared_confirmed_refunds_minor, groupCurrency)} refunded`}
                            {data.shared_vs_personal.shared_pending_refunds_minor > 0 &&
                              ` · ${formatMinor(data.shared_vs_personal.shared_pending_refunds_minor, groupCurrency)} pending`}
                          </span>
                        )}
                      </dd>
                    </div>

                    <div className="spending-split-legend-item">
                      <dt className="spending-split-label">
                        <span
                          className="spending-split-swatch spending-split-seg-personal"
                          aria-hidden="true"
                        />
                        <span>Personal</span>
                      </dt>
                      <dd className="spending-split-values">
                        <strong
                          className={`mono tabular${
                            data.shared_vs_personal.personal_net_minor < 0 ? ' tone-pos' : ''
                          }`}
                        >
                          {formatMinor(
                            data.shared_vs_personal.personal_net_minor,
                            groupCurrency,
                          )}
                        </strong>
                        {splitDisplay?.personalPct !== null && splitDisplay ? (
                          <span className="hint tabular">{splitDisplay.personalPct}%</span>
                        ) : data.shared_vs_personal.personal_net_minor < 0 ? (
                          <span className="hint tone-pos">Net credit</span>
                        ) : null}
                        {(data.shared_vs_personal.personal_confirmed_refunds_minor > 0 ||
                          data.shared_vs_personal.personal_pending_refunds_minor > 0) && (
                          <span className="spending-split-meta tabular">
                            Gross{' '}
                            {formatMinor(
                              data.shared_vs_personal.personal_gross_minor,
                              groupCurrency,
                            )}
                            {data.shared_vs_personal.personal_confirmed_refunds_minor > 0 &&
                              ` · -${formatMinor(data.shared_vs_personal.personal_confirmed_refunds_minor, groupCurrency)} refunded`}
                            {data.shared_vs_personal.personal_pending_refunds_minor > 0 &&
                              ` · ${formatMinor(data.shared_vs_personal.personal_pending_refunds_minor, groupCurrency)} pending`}
                          </span>
                        )}
                      </dd>
                    </div>
                  </dl>
                </article>

                <article
                  className="card stack-md"
                  aria-labelledby="spending-tags-members-heading"
                >
                  <div className="flex-between">
                    <h3 id="spending-tags-members-heading" className="history-heading">
                      {isMyShare ? 'Your Share Breakdown' : 'Per-Member Share'}
                    </h3>
                    <span className="hint tabular">
                      {data.by_member.length}{' '}
                      {data.by_member.length === 1 ? 'member' : 'members'}
                    </span>
                  </div>

                  {data.by_member.length === 0 ? (
                    <p className="muted" style={{ margin: 0, fontSize: '0.85rem' }}>
                      No member activity recorded for {selectedTagTitle}.
                    </p>
                  ) : (
                    <div className="spending-tag-list">
                      {data.by_member.map((member) => {
                        const isNegative = member.net_spend_minor < 0;
                        const pctOfTotal =
                          !isNegative &&
                          !hasNegativeMember &&
                          data.net_spend_minor > 0
                            ? Math.round(
                                (member.net_spend_minor / data.net_spend_minor) * 100,
                              )
                            : null;
                        const barPct = isNegative
                          ? 0
                          : Math.max(
                              0,
                              Math.min(
                                100,
                                Math.round(
                                  (member.net_spend_minor / maxMemberNet) * 100,
                                ),
                              ),
                            );
                        const isYou =
                          Boolean(currentUserId) && member.user_id === currentUserId;

                        return (
                          <div key={member.user_id} className="spending-member-row">
                            <div className="spending-tag-head">
                              <span className="spending-tag-name">
                                {member.name}
                                {isYou ? (
                                  <span className="spending-member-you"> (You)</span>
                                ) : null}
                              </span>
                              <span className="spending-tag-amounts mono tabular">
                                <strong className={isNegative ? 'tone-pos' : undefined}>
                                  {formatMinor(member.net_spend_minor, groupCurrency)}
                                </strong>
                                {isNegative ? (
                                  <span className="tone-pos spending-tag-callout">
                                    Net credit
                                  </span>
                                ) : pctOfTotal !== null ? (
                                  <span className="hint spending-tag-callout">
                                    {pctOfTotal}%
                                  </span>
                                ) : null}
                              </span>
                            </div>
                            <div className="spending-bar-track" aria-hidden="true">
                              {barPct > 0 && (
                                <div
                                  className="spending-bar-fill"
                                  style={{ inlineSize: `${barPct}%` }}
                                />
                              )}
                            </div>
                            <div className="spending-member-meta tabular">
                              <span>
                                Shared:{' '}
                                {formatMinor(member.shared_net_minor, groupCurrency)}
                              </span>
                              {' · '}
                              <span>
                                Personal:{' '}
                                {formatMinor(member.personal_net_minor, groupCurrency)}
                              </span>
                              {member.confirmed_refunds_minor > 0 && (
                                <>
                                  {' · '}
                                  <span className="tone-pos">
                                    after -
                                    {formatMinor(
                                      member.confirmed_refunds_minor,
                                      groupCurrency,
                                    )}{' '}
                                    {isMyShare ? 'credit' : 'refund'}
                                  </span>
                                </>
                              )}
                              {member.pending_refunds_minor > 0 && (
                                <>
                                  {' · '}
                                  <span className="tone-warn">
                                    {formatMinor(
                                      member.pending_refunds_minor,
                                      groupCurrency,
                                    )}{' '}
                                    pending
                                  </span>
                                </>
                              )}
                            </div>
                          </div>
                        );
                      })}
                    </div>
                  )}

                  <p className="hint" style={{ margin: 0 }}>
                    Based on each member&apos;s owed split minus confirmed refund credits, independent of who paid or received the refund.
                  </p>
                </article>

                <article
                  className="card stack-md"
                  aria-labelledby="spending-tags-categories-heading"
                >
                  <div className="flex-between">
                    <h3 id="spending-tags-categories-heading" className="history-heading">
                      Category Breakdown
                    </h3>
                    <div className="spending-tags-cat-actions">
                      {selectedCategory && (
                        <button
                          type="button"
                          className="btn btn-sm"
                          onClick={() => setSelectedCategory('')}
                        >
                          Clear category
                        </button>
                      )}
                      <span className="hint tabular">
                        {sortedCategories.length}{' '}
                        {sortedCategories.length === 1 ? 'category' : 'categories'}
                      </span>
                    </div>
                  </div>

                  {sortedCategories.length === 0 ? (
                    <p className="muted" style={{ margin: 0, fontSize: '0.85rem' }}>
                      No categorized spending under {selectedTagTitle}.
                    </p>
                  ) : (
                    <div className="spending-tag-list">
                      {sortedCategories.map((item) => {
                        const pct = Math.max(
                          0,
                          Math.min(
                            100,
                            Math.round(
                              (Math.max(0, item.net_spend_minor) / maxCatNet) * 100,
                            ),
                          ),
                        );
                        const sharePct = computeCategorySharePct(
                          item.net_spend_minor,
                          data.net_spend_minor,
                          catColorInfo.hasNegative,
                        );
                        const catToken =
                          catColorInfo.colorByKey.get(normalizeCategoryColorKey(item.category)) ??
                          'cat-other';
                        const catColor = categoryColorVar(catToken);
                        const catIcon = resolveCategoryIcon(item.category, categoryIcons);
                        const isSelected =
                          normalizeSpendingCategory(selectedCategory).toLowerCase() ===
                          normalizeSpendingCategory(item.category).toLowerCase();
                        return (
                          <button
                            key={item.category}
                            type="button"
                            className={`spending-tag-row spending-bar-btn${
                              isSelected ? ' is-selected' : ''
                            }`}
                            aria-pressed={isSelected}
                            onClick={() =>
                              setSelectedCategory(isSelected ? '' : item.category)
                            }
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
                                <strong
                                  className={
                                    item.net_spend_minor < 0 ? 'tone-pos' : undefined
                                  }
                                >
                                  {formatMinor(item.net_spend_minor, groupCurrency)}
                                </strong>
                                {sharePct !== null && (
                                  <span className="hint spending-tag-callout tabular">
                                    {sharePct}%
                                  </span>
                                )}
                                {item.confirmed_refunds_minor > 0 && (
                                  <span className="tone-pos spending-tag-callout">
                                    (after -
                                    {formatMinor(
                                      item.confirmed_refunds_minor,
                                      groupCurrency,
                                    )}{' '}
                                    {isMyShare ? 'credit' : 'refund'})
                                  </span>
                                )}
                                {item.pending_refunds_minor > 0 && (
                                  <span className="tone-warn spending-tag-callout">
                                    (
                                    {formatMinor(
                                      item.pending_refunds_minor,
                                      groupCurrency,
                                    )}{' '}
                                    pending)
                                  </span>
                                )}
                              </span>
                            </div>
                            <div className="spending-bar-track" aria-hidden="true">
                              {pct > 0 && (
                                <div
                                  className="spending-bar-fill spending-bar-fill-category"
                                  style={{ inlineSize: `${pct}%`, backgroundColor: catColor }}
                                />
                              )}
                            </div>
                          </button>
                        );
                      })}
                    </div>
                  )}

                  <p className="hint" style={{ margin: 0 }}>
                    Click any category bar to filter the matching expenses and refunds below.
                  </p>
                </article>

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
                      </p>
                    </div>
                    <div className="spending-matching-summary mono tabular">
                      <span className="hint">
                        {formatSpendingItemsCount(filteredItems)}
                      </span>
                      <strong
                        className={filteredTotals.netMinor < 0 ? 'tone-pos' : undefined}
                      >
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
                    <div className="feed-list spending-match-list">
                      {filteredItems.map(renderItem)}
                    </div>
                  )}
                </article>
              </>
            ) : null}
          </div>
        </div>
      )}
    </div>
  );
}
