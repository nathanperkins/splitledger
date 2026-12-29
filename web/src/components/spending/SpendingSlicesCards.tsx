import {
  type SpendingFixedVariableDTO,
  type SpendingMerchantDTO,
  type SpendingSharedPersonalDTO,
} from '../../api/client';
import { formatMinor } from '../../lib/money';
import {
  computeBarWidthPct,
  computeFixedVariableSplit,
  computeSharedPersonalSplit,
  formatMerchantCounts,
} from '../../lib/spending';

interface SpendingSlicesCardsProps {
  sharedVsPersonal?: SpendingSharedPersonalDTO;
  fixedVsVariable?: SpendingFixedVariableDTO;
  topMerchants: SpendingMerchantDTO[];
  groupCurrency: string;
  isMyShare: boolean;
  periodLabel: string;
  activeMerchantKey: string;
  onSelectMerchant: (merchantKey: string) => void;
}

export function SpendingSlicesCards({
  sharedVsPersonal,
  fixedVsVariable,
  topMerchants,
  groupCurrency,
  isMyShare,
  periodLabel,
  activeMerchantKey,
  onSelectMerchant,
}: SpendingSlicesCardsProps) {
  const sharedSplit = sharedVsPersonal
    ? computeSharedPersonalSplit(sharedVsPersonal)
    : null;
  const fixedSplit = fixedVsVariable
    ? computeFixedVariableSplit(fixedVsVariable)
    : null;

  const sharedAriaLabel =
    sharedVsPersonal && sharedSplit
      ? [
          sharedSplit.sharedPct !== null
            ? `Shared ${formatMinor(sharedVsPersonal.shared_net_minor, groupCurrency)} (${sharedSplit.sharedPct}%)`
            : `Shared ${formatMinor(sharedVsPersonal.shared_net_minor, groupCurrency)}`,
          sharedSplit.personalPct !== null
            ? `Personal ${formatMinor(sharedVsPersonal.personal_net_minor, groupCurrency)} (${sharedSplit.personalPct}%)`
            : `Personal ${formatMinor(sharedVsPersonal.personal_net_minor, groupCurrency)}`,
        ].join(', ')
      : '';

  const fixedAriaLabel =
    fixedVsVariable && fixedSplit
      ? [
          fixedSplit.fixedPct !== null
            ? `Fixed ${formatMinor(fixedVsVariable.fixed_net_minor, groupCurrency)} (${fixedSplit.fixedPct}%)`
            : `Fixed ${formatMinor(fixedVsVariable.fixed_net_minor, groupCurrency)}`,
          fixedSplit.variablePct !== null
            ? `Variable ${formatMinor(fixedVsVariable.variable_net_minor, groupCurrency)} (${fixedSplit.variablePct}%)`
            : `Variable ${formatMinor(fixedVsVariable.variable_net_minor, groupCurrency)}`,
        ].join(', ')
      : '';

  const maxMerchantNet = Math.max(
    0,
    ...topMerchants.map((m) => (m.net_spend_minor > 0 ? m.net_spend_minor : 0)),
  );

  if (!sharedVsPersonal && !fixedVsVariable && topMerchants.length === 0) {
    return null;
  }

  return (
    <div className="stack-md spending-slices-wrap">
      {(sharedVsPersonal || fixedVsVariable) && (
        <div className="spending-slices-grid">
          {sharedVsPersonal && sharedSplit && (
            <article
              className="card stack-sm"
              aria-labelledby="spending-period-shared-heading"
            >
              <div className="flex-between">
                <h3 id="spending-period-shared-heading" className="history-heading">
                  Shared vs. Personal
                </h3>
                <span className="hint">{isMyShare ? 'Your share' : 'All members'}</span>
              </div>

              {!sharedSplit.isEmpty ? (
                <div
                  className="spending-split-bar"
                  role="img"
                  aria-label={sharedAriaLabel}
                >
                  {sharedSplit.barSharedWidthPct > 0 && (
                    <div
                      className="spending-split-seg spending-split-seg-shared"
                      style={{ inlineSize: `${sharedSplit.barSharedWidthPct}%` }}
                    />
                  )}
                  {sharedSplit.barPersonalWidthPct > 0 && (
                    <div
                      className="spending-split-seg spending-split-seg-personal"
                      style={{ inlineSize: `${sharedSplit.barPersonalWidthPct}%` }}
                    />
                  )}
                </div>
              ) : (
                <div
                  className="spending-split-bar is-empty"
                  role="img"
                  aria-label={sharedAriaLabel || 'No shared or personal spend'}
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
                        sharedVsPersonal.shared_net_minor < 0 ? ' tone-pos' : ''
                      }`}
                    >
                      {formatMinor(sharedVsPersonal.shared_net_minor, groupCurrency)}
                    </strong>
                    {sharedSplit.sharedPct !== null ? (
                      <span className="hint tabular">{sharedSplit.sharedPct}%</span>
                    ) : sharedVsPersonal.shared_net_minor < 0 ? (
                      <span className="hint tone-pos">Net credit</span>
                    ) : null}
                    {(sharedVsPersonal.shared_confirmed_refunds_minor > 0 ||
                      sharedVsPersonal.shared_pending_refunds_minor > 0) && (
                      <span className="spending-split-meta tabular">
                        Gross{' '}
                        {formatMinor(sharedVsPersonal.shared_gross_minor, groupCurrency)}
                        {sharedVsPersonal.shared_confirmed_refunds_minor > 0 &&
                          ` · -${formatMinor(sharedVsPersonal.shared_confirmed_refunds_minor, groupCurrency)} ${isMyShare ? 'credited' : 'refunded'}`}
                        {sharedVsPersonal.shared_pending_refunds_minor > 0 &&
                          ` · ${formatMinor(sharedVsPersonal.shared_pending_refunds_minor, groupCurrency)} pending`}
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
                        sharedVsPersonal.personal_net_minor < 0 ? ' tone-pos' : ''
                      }`}
                    >
                      {formatMinor(sharedVsPersonal.personal_net_minor, groupCurrency)}
                    </strong>
                    {sharedSplit.personalPct !== null ? (
                      <span className="hint tabular">{sharedSplit.personalPct}%</span>
                    ) : sharedVsPersonal.personal_net_minor < 0 ? (
                      <span className="hint tone-pos">Net credit</span>
                    ) : null}
                    {(sharedVsPersonal.personal_confirmed_refunds_minor > 0 ||
                      sharedVsPersonal.personal_pending_refunds_minor > 0) && (
                      <span className="spending-split-meta tabular">
                        Gross{' '}
                        {formatMinor(sharedVsPersonal.personal_gross_minor, groupCurrency)}
                        {sharedVsPersonal.personal_confirmed_refunds_minor > 0 &&
                          ` · -${formatMinor(sharedVsPersonal.personal_confirmed_refunds_minor, groupCurrency)} ${isMyShare ? 'credited' : 'refunded'}`}
                        {sharedVsPersonal.personal_pending_refunds_minor > 0 &&
                          ` · ${formatMinor(sharedVsPersonal.personal_pending_refunds_minor, groupCurrency)} pending`}
                      </span>
                    )}
                  </dd>
                </div>
              </dl>
            </article>
          )}

          {fixedVsVariable && fixedSplit && (
            <article
              className="card stack-sm"
              aria-labelledby="spending-period-fixed-heading"
            >
              <div className="flex-between">
                <h3 id="spending-period-fixed-heading" className="history-heading">
                  Fixed vs. Variable
                </h3>
                <span className="hint">Linked to a recurring rule</span>
              </div>

              {!fixedSplit.isEmpty ? (
                <div
                  className="spending-split-bar"
                  role="img"
                  aria-label={fixedAriaLabel}
                >
                  {fixedSplit.barFixedWidthPct > 0 && (
                    <div
                      className="spending-split-seg spending-split-seg-fixed"
                      style={{ inlineSize: `${fixedSplit.barFixedWidthPct}%` }}
                    />
                  )}
                  {fixedSplit.barVariableWidthPct > 0 && (
                    <div
                      className="spending-split-seg spending-split-seg-variable"
                      style={{ inlineSize: `${fixedSplit.barVariableWidthPct}%` }}
                    />
                  )}
                </div>
              ) : (
                <div
                  className="spending-split-bar is-empty"
                  role="img"
                  aria-label={fixedAriaLabel || 'No fixed or variable spend'}
                />
              )}

              <dl className="spending-split-legend">
                <div className="spending-split-legend-item">
                  <dt className="spending-split-label">
                    <span
                      className="spending-split-swatch spending-split-seg-fixed"
                      aria-hidden="true"
                    />
                    <span>Fixed</span>
                  </dt>
                  <dd className="spending-split-values">
                    <strong
                      className={`mono tabular${
                        fixedVsVariable.fixed_net_minor < 0 ? ' tone-pos' : ''
                      }`}
                    >
                      {formatMinor(fixedVsVariable.fixed_net_minor, groupCurrency)}
                    </strong>
                    {fixedSplit.fixedPct !== null ? (
                      <span className="hint tabular">{fixedSplit.fixedPct}%</span>
                    ) : fixedVsVariable.fixed_net_minor < 0 ? (
                      <span className="hint tone-pos">Net credit</span>
                    ) : null}
                    {(fixedVsVariable.fixed_confirmed_refunds_minor > 0 ||
                      fixedVsVariable.fixed_pending_refunds_minor > 0) && (
                      <span className="spending-split-meta tabular">
                        Gross{' '}
                        {formatMinor(fixedVsVariable.fixed_gross_minor, groupCurrency)}
                        {fixedVsVariable.fixed_confirmed_refunds_minor > 0 &&
                          ` · -${formatMinor(fixedVsVariable.fixed_confirmed_refunds_minor, groupCurrency)} ${isMyShare ? 'credited' : 'refunded'}`}
                        {fixedVsVariable.fixed_pending_refunds_minor > 0 &&
                          ` · ${formatMinor(fixedVsVariable.fixed_pending_refunds_minor, groupCurrency)} pending`}
                      </span>
                    )}
                  </dd>
                </div>

                <div className="spending-split-legend-item">
                  <dt className="spending-split-label">
                    <span
                      className="spending-split-swatch spending-split-seg-variable"
                      aria-hidden="true"
                    />
                    <span>Variable</span>
                  </dt>
                  <dd className="spending-split-values">
                    <strong
                      className={`mono tabular${
                        fixedVsVariable.variable_net_minor < 0 ? ' tone-pos' : ''
                      }`}
                    >
                      {formatMinor(fixedVsVariable.variable_net_minor, groupCurrency)}
                    </strong>
                    {fixedSplit.variablePct !== null ? (
                      <span className="hint tabular">{fixedSplit.variablePct}%</span>
                    ) : fixedVsVariable.variable_net_minor < 0 ? (
                      <span className="hint tone-pos">Net credit</span>
                    ) : null}
                    {(fixedVsVariable.variable_confirmed_refunds_minor > 0 ||
                      fixedVsVariable.variable_pending_refunds_minor > 0) && (
                      <span className="spending-split-meta tabular">
                        Gross{' '}
                        {formatMinor(fixedVsVariable.variable_gross_minor, groupCurrency)}
                        {fixedVsVariable.variable_confirmed_refunds_minor > 0 &&
                          ` · -${formatMinor(fixedVsVariable.variable_confirmed_refunds_minor, groupCurrency)} ${isMyShare ? 'credited' : 'refunded'}`}
                        {fixedVsVariable.variable_pending_refunds_minor > 0 &&
                          ` · ${formatMinor(fixedVsVariable.variable_pending_refunds_minor, groupCurrency)} pending`}
                      </span>
                    )}
                  </dd>
                </div>
              </dl>
            </article>
          )}
        </div>
      )}

      {topMerchants.length > 0 && (
        <article
          className="card stack-md"
          aria-labelledby="spending-top-merchants-heading"
        >
          <div className="flex-between spending-slices-head">
            <h3 id="spending-top-merchants-heading" className="history-heading">
              Top Merchants
            </h3>
            <div className="spending-slices-actions">
              {activeMerchantKey && (
                <button
                  type="button"
                  className="btn btn-sm"
                  onClick={() => onSelectMerchant('')}
                >
                  Clear merchant
                </button>
              )}
              <span className="hint tabular">
                {topMerchants.length}{' '}
                {topMerchants.length === 1 ? 'merchant' : 'merchants'}
              </span>
            </div>
          </div>

          <ul className="spending-merchant-list" role="list">
            {topMerchants.map((merchant) => {
              const pct = computeBarWidthPct(merchant.net_spend_minor, maxMerchantNet);
              const isSelected = activeMerchantKey === merchant.merchant_key;
              const isNegative = merchant.net_spend_minor < 0;
              return (
                <li key={merchant.merchant_key}>
                  <button
                    type="button"
                    className={`spending-tag-row spending-bar-btn spending-merchant-btn${
                      isSelected ? ' is-selected' : ''
                    }`}
                    aria-pressed={isSelected}
                    onClick={() =>
                      onSelectMerchant(isSelected ? '' : merchant.merchant_key)
                    }
                  >
                    <div className="spending-tag-head spending-merchant-head">
                      <span className="spending-tag-name spending-merchant-name">
                        {merchant.display_name}
                      </span>
                      <span className="spending-tag-amounts mono tabular">
                        <strong className={isNegative ? 'tone-pos' : undefined}>
                          {formatMinor(merchant.net_spend_minor, groupCurrency)}
                        </strong>
                        {merchant.confirmed_refunds_minor > 0 && (
                          <span className="tone-pos spending-tag-callout">
                            (after -{formatMinor(merchant.confirmed_refunds_minor, groupCurrency)}{' '}
                            {isMyShare ? 'credit' : 'refund'})
                          </span>
                        )}
                        {merchant.pending_refunds_minor > 0 && (
                          <span className="tone-warn spending-tag-callout">
                            ({formatMinor(merchant.pending_refunds_minor, groupCurrency)} pending)
                          </span>
                        )}
                      </span>
                    </div>
                    <div className="spending-merchant-meta tabular">
                      <span>
                        {formatMerchantCounts(merchant.visit_count, merchant.refund_count)}
                      </span>
                      {merchant.visit_count > 0 && (
                        <>
                          <span aria-hidden="true">·</span>
                          <span>
                            avg {formatMinor(merchant.avg_expense_minor, groupCurrency)}
                          </span>
                        </>
                      )}
                    </div>
                    <div className="spending-bar-track" aria-hidden="true">
                      {pct > 0 && (
                        <div
                          className="spending-merchant-bar-fill"
                          style={{ inlineSize: `${pct}%` }}
                        />
                      )}
                    </div>
                  </button>
                </li>
              );
            })}
          </ul>

          <p className="hint" style={{ margin: 0 }}>
            Top {topMerchants.length === 1 ? 'merchant' : `${topMerchants.length} merchants`} by net spend in {periodLabel}. Click any merchant row to filter Matching Expenses &amp; Refunds.
          </p>
        </article>
      )}
    </div>
  );
}
