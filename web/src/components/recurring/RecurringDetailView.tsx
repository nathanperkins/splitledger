import { useEffect, useMemo, useRef, useState, type FormEvent } from 'react';
import {
  api,
  ApiError,
  type GroupMemberDTO,
  type RecurringRuleDetailDTO,
  type RecurringRuleDTO,
} from '../../api/client';
import { formatDateWithYear } from '../../lib/dates';
import { formatExpenseTitle, splitExpenseDisplay } from '../../lib/expenseLabel';
import {
  currencyExponent,
  currencyInputMode,
  currencySymbol,
  formatMinor,
  minorToInputValue,
  normalizeCurrency,
  parseDecimalToMinor,
} from '../../lib/money';
import { isDayOfMonthAnchored } from '../../lib/recurring';
import { DiscardChangesDialog } from '../ui/ConfirmDialog';
import { CopyLinkButton } from '../ui/CopyLinkButton';
import { hasTooManyDecimals } from './recurringDetailHelpers';
import { LinkExpensesModal } from './LinkExpensesModal';
import { RecurringDetailHeader } from './RecurringDetailHeader';
import { RecurringEditForm } from './RecurringEditForm';
import { RecurringInstancesSection } from './RecurringInstancesSection';
import { RecurringStatsCard } from './RecurringStatsCard';
import { RecurringUnlinkDialogs } from './RecurringUnlinkDialogs';
import { useRecurringEditState } from './useRecurringEditState';
import { useRecurringLinking } from './useRecurringLinking';

interface RecurringDetailViewProps {
  groupId: string;
  groupCurrency?: string;
  ruleId: string;
  members: GroupMemberDTO[];
  groupCategories: string[];
  groupCategoryIcons?: Record<string, string>;
  suggestedTags?: string[];
  currentUserId: string;
  backLabel?: string;
  initialEdit?: boolean;
  onInitialEditConsumed?: () => void;
  onBack: () => void;
  onOpenExpense: (expenseId: string) => void;
  onConfirmRecurring: (rule: RecurringRuleDTO, amountMinor: number) => Promise<boolean>;
  onSkipRecurring: (rule: RecurringRuleDTO) => void;
  onStopRecurring: (rule: RecurringRuleDTO) => void;
  onResumeRecurring: (rule: RecurringRuleDTO) => void;
  busyRecurringIds: ReadonlySet<string>;
  externalError?: string;
  externalStatus?: string;
  onClearExternalStatus?: () => void;
  onMutated: () => void;
  onLoadedTitle?: (title: string) => void;
  refreshTick?: number;
  onEditingChange?: (editing: boolean) => void;
  offline?: boolean;
}

export function RecurringDetailView({
  groupId,
  groupCurrency = 'USD',
  ruleId,
  members,
  groupCategories,
  groupCategoryIcons,
  suggestedTags = [],
  currentUserId,
  backLabel = 'Back to Recurring',
  initialEdit = false,
  onInitialEditConsumed,
  onBack,
  onOpenExpense,
  onConfirmRecurring,
  onSkipRecurring,
  onStopRecurring,
  onResumeRecurring,
  busyRecurringIds,
  externalError = '',
  externalStatus = '',
  onClearExternalStatus,
  onMutated,
  onLoadedTitle,
  refreshTick = 0,
  onEditingChange,
  offline = false,
}: RecurringDetailViewProps) {
  const currency = normalizeCurrency(groupCurrency);
  const symbol = currencySymbol(currency);
  const amountStep = currencyExponent(currency) === 0 ? '1' : '0.01';
  const amountInputMode = currencyInputMode(currency);
  const zeroStr = formatMinor(0, currency);
  const [detail, setDetail] = useState<RecurringRuleDetailDTO | null>(null);
  const [loading, setLoading] = useState(true);
  const [loadError, setLoadError] = useState('');
  const [actionError, setActionError] = useState('');
  const lastLoadedKeyRef = useRef('');
  const [statusMsg, setStatusMsg] = useState('');
  const [reloadTick, setReloadTick] = useState(0);
  const loadSeqRef = useRef(0);

  const clearStatus = () => {
    setStatusMsg('');
    onClearExternalStatus?.();
  };

  const triggerReload = () => {
    setReloadTick((t) => t + 1);
  };

  // Due-occurrence confirm form state.
  const [dueAmountInput, setDueAmountInput] = useState('');
  const [dueError, setDueError] = useState('');
  const [confirmedRunDate, setConfirmedRunDate] = useState<string | null>(null);
  const dueInputRef = useRef<HTMLInputElement>(null);

  const edit = useRecurringEditState({
    groupId,
    ruleId,
    detail,
    members,
    currency,
    offline,
    onEditingChange,
    setDetail,
    setActionError,
    setStatusMsg,
    clearStatus,
    onLoadedTitle,
    onMutated,
    triggerReload,
    onBack,
  });

  const linkingState = useRecurringLinking({
    groupId,
    ruleId,
    detail,
    setActionError,
    setStatusMsg,
    clearStatus,
    onMutated,
    triggerReload,
  });

  const memberNames = useMemo(() => new Map(members.map((m) => [m.id, m.name])), [members]);

  useEffect(() => {
    const requestKey = `${groupId}:${ruleId}`;
    const isSilentRefresh = lastLoadedKeyRef.current === requestKey && detail !== null;
    if (isSilentRefresh && edit.isEditingRef.current) {
      return;
    }
    const seq = ++loadSeqRef.current;
    const controller = new AbortController();
    if (!isSilentRefresh) {
      setLoading(true);
      setLoadError('');
    }
    api
      .getRecurringRule(groupId, ruleId, controller.signal)
      .then((res) => {
        if (controller.signal.aborted || seq !== loadSeqRef.current) {
          return;
        }
        if (isSilentRefresh && edit.isEditingRef.current) {
          return;
        }
        lastLoadedKeyRef.current = requestKey;
        setDetail(res);
        setLoading(false);
        onLoadedTitle?.(formatExpenseTitle(res.rule.payee, res.rule.description));
        if (initialEdit && res.rule.active && !edit.consumedInitialEditRef.current) {
          edit.consumedInitialEditRef.current = true;
          edit.initEditForm(res.rule);
          edit.setIsEditing(true);
          onInitialEditConsumed?.();
          window.requestAnimationFrame(() => edit.editPayeeRef.current?.focus());
        }
      })
      .catch((err) => {
        if (controller.signal.aborted || seq !== loadSeqRef.current) {
          return;
        }
        if (isSilentRefresh) {
          return;
        }
        setLoadError(
          err instanceof ApiError
            ? err.message
            : err instanceof Error
              ? err.message
              : 'Failed to load recurring bill.',
        );
        setLoading(false);
      });
    return () => controller.abort();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [groupId, ruleId, reloadTick, refreshTick]);

  const ruleIdFromDetail = detail?.rule.id;
  const ruleNextRunDate = detail?.rule.next_run_date;
  const ruleAmountMinor = detail?.rule.amount_minor;
  useEffect(() => {
    if (ruleIdFromDetail === undefined || ruleAmountMinor === undefined) {
      return;
    }
    setDueAmountInput(minorToInputValue(ruleAmountMinor, currency));
    setDueError('');
  }, [ruleIdFromDetail, ruleNextRunDate, ruleAmountMinor, currency]);

  useEffect(() => {
    setConfirmedRunDate((prev) =>
      prev && detail?.rule.is_due && prev === detail.rule.next_run_date ? prev : null,
    );
  }, [detail?.rule.id, detail?.rule.next_run_date, detail?.rule.is_due]);

  const handleConfirmDue = async (e: FormEvent) => {
    e.preventDefault();
    if (offline) {
      setActionError("You're offline — reconnect to confirm recurring bills.");
      return;
    }
    if (
      !detail ||
      !detail.rule.active ||
      !detail.rule.is_due ||
      busyRecurringIds.has(detail.rule.id)
    ) {
      return;
    }
    const maxDecimals = currencyExponent(currency);
    const decimalErrMsg =
      maxDecimals === 0
        ? `Enter a whole ${currency} amount (no decimals).`
        : `Enter at most ${maxDecimals} decimal places.`;
    if (hasTooManyDecimals(dueAmountInput, currency)) {
      setDueError(decimalErrMsg);
      dueInputRef.current?.focus();
      return;
    }
    const minor = parseDecimalToMinor(dueAmountInput, currency);
    if (minor === null || minor <= 0) {
      setDueError(`Enter an amount greater than ${zeroStr}.`);
      dueInputRef.current?.focus();
      return;
    }
    setDueError('');
    setActionError('');
    clearStatus();
    const confirmedDate = detail.rule.next_run_date;
    const ok = await onConfirmRecurring(detail.rule, minor);
    if (ok) {
      setConfirmedRunDate(confirmedDate);
      setStatusMsg(
        `Confirmed ${formatMinor(minor, currency)} for ${formatDateWithYear(confirmedDate)}.`,
      );
    }
  };

  const categoriesForSelect = useMemo(() => {
    const out = [...groupCategories];
    const currentCat = detail?.rule.category;
    if (currentCat && !out.some((c) => c.toLowerCase() === currentCat.toLowerCase())) {
      out.push(currentCat);
    }
    if (out.length === 0) {
      out.push('Other');
    }
    return out;
  }, [groupCategories, detail?.rule.category]);

  if (loading && !detail) {
    return (
      <section className="stack-md" aria-label="Recurring bill detail">
        <div className="detail-nav">
          <button type="button" className="btn btn-sm" onClick={onBack}>
            ← {backLabel}
          </button>
        </div>
        <div className="card">
          <p className="muted" style={{ margin: 0 }}>
            Loading recurring bill…
          </p>
        </div>
      </section>
    );
  }

  if (loadError && !detail) {
    return (
      <section className="stack-md" aria-label="Recurring bill detail">
        <div className="detail-nav">
          <button type="button" className="btn btn-sm" onClick={onBack}>
            ← {backLabel}
          </button>
        </div>
        <div className="alert alert-danger" role="alert">
          {loadError}
        </div>
      </section>
    );
  }

  if (!detail) {
    return null;
  }

  const { rule, instances, stats } = detail;
  const { primary, secondary } = splitExpenseDisplay(rule.payee, rule.description);
  const fullTitle = formatExpenseTitle(rule.payee, rule.description);
  const busy = busyRecurringIds.has(rule.id);
  const editAmountMinor = parseDecimalToMinor(edit.editDollars, currency) ?? rule.amount_minor;
  const anchoredEdit = isDayOfMonthAnchored(edit.editFrequency, edit.editIntervalUnit);

  return (
    <section className="stack-md recurring-detail-view" aria-labelledby="recurring-detail-title">
      <div className="detail-nav">
        <button
          type="button"
          className="btn btn-sm"
          disabled={edit.saving}
          onClick={edit.handleRequestBack}
        >
          ← {backLabel}
        </button>
        <CopyLinkButton
          target={{ kind: 'recurring', groupId, ruleId }}
          ariaLabel={`Copy link to recurring bill ${fullTitle}`}
        />
      </div>

      {offline && (
        <div className="alert alert-warn" role="status" aria-live="polite">
          Offline — reconnect to modify recurring bills.
        </div>
      )}
      {(statusMsg || externalStatus) && (
        <div className="alert alert-ok" role="status" aria-live="polite">
          {statusMsg || externalStatus}
        </div>
      )}
      {(actionError || externalError) && (
        <div className="alert alert-danger" role="alert">
          {actionError || externalError}
        </div>
      )}

      <article className="card detail-card stack-md">
        <RecurringDetailHeader
          rule={rule}
          primary={primary}
          secondary={secondary}
          fullTitle={fullTitle}
          members={members}
          memberNames={memberNames}
          groupCategoryIcons={groupCategoryIcons}
          currentUserId={currentUserId}
          currency={currency}
          symbol={symbol}
          amountStep={amountStep}
          amountInputMode={amountInputMode}
          zeroStr={zeroStr}
          offline={offline}
          busy={busy}
          isEditing={edit.isEditing}
          confirmedRunDate={confirmedRunDate}
          dueAmountInput={dueAmountInput}
          dueError={dueError}
          dueInputRef={dueInputRef}
          onDueAmountChange={(value) => {
            setDueAmountInput(value);
            if (dueError) {
              setDueError('');
            }
          }}
          onConfirmDue={handleConfirmDue}
          onOpenEdit={edit.handleOpenEdit}
          onStopRecurring={onStopRecurring}
          onResumeRecurring={onResumeRecurring}
          onSkipRecurring={onSkipRecurring}
        />

        {edit.isEditing && rule.active && (
          <RecurringEditForm
            rule={rule}
            members={members}
            categoriesForSelect={categoriesForSelect}
            groupCategoryIcons={groupCategoryIcons}
            suggestedTags={suggestedTags}
            currency={currency}
            symbol={symbol}
            amountStep={amountStep}
            amountInputMode={amountInputMode}
            offline={offline}
            saving={edit.saving}
            saveError={edit.saveError}
            editPayeeRef={edit.editPayeeRef}
            editIntervalCountRef={edit.editIntervalCountRef}
            editPayee={edit.editPayee}
            editDesc={edit.editDesc}
            editIcon={edit.editIcon}
            editDollars={edit.editDollars}
            editPaidBy={edit.editPaidBy}
            editCategory={edit.editCategory}
            editTags={edit.editTags}
            editFrequency={edit.editFrequency}
            editIntervalCount={edit.editIntervalCount}
            editIntervalUnit={edit.editIntervalUnit}
            editIntervalError={edit.editIntervalError}
            editDayOfMonth={edit.editDayOfMonth}
            editNextRunDate={edit.editNextRunDate}
            editUseDefaultSplit={edit.editUseDefaultSplit}
            editSplitDraft={edit.editSplitDraft}
            editAmountMinor={editAmountMinor}
            anchoredEdit={anchoredEdit}
            onPayeeChange={edit.setEditPayee}
            onDescChange={edit.setEditDesc}
            onIconChange={edit.setEditIcon}
            onDollarsChange={edit.setEditDollars}
            onPaidByChange={edit.setEditPaidBy}
            onCategoryChange={edit.setEditCategory}
            onTagsChange={edit.setEditTags}
            onFrequencyChange={edit.handleFrequencyChange}
            onIntervalCountChange={edit.setEditIntervalCount}
            onIntervalErrorChange={(nextErr) => {
              if (!nextErr && edit.editIntervalError && edit.saveError === edit.editIntervalError) {
                edit.setSaveError('');
              }
              edit.setEditIntervalError(nextErr);
            }}
            onIntervalUnitChange={edit.handleIntervalUnitChange}
            onDayOfMonthChange={edit.setEditDayOfMonth}
            onNextRunDateChange={edit.setEditNextRunDate}
            onUseDefaultSplitChange={edit.setEditUseDefaultSplit}
            onSplitDraftChange={edit.setEditSplitDraft}
            onSubmit={edit.handleSaveEdit}
            onRequestCancel={edit.handleRequestCancelEdit}
          />
        )}
      </article>

      <RecurringStatsCard
        stats={stats}
        instances={instances}
        currency={currency}
        fullTitle={fullTitle}
      />

      <RecurringInstancesSection
        rule={rule}
        instances={instances}
        fullTitle={fullTitle}
        currency={currency}
        groupCategoryIcons={groupCategoryIcons}
        offline={offline}
        bulkUnlinking={linkingState.bulkUnlinking}
        unlinkingId={linkingState.unlinkingId}
        selectedInstanceIds={linkingState.selectedInstanceIds}
        selectedInstanceCount={linkingState.selectedInstanceCount}
        allInstancesSelected={linkingState.allInstancesSelected}
        instanceSelectAllRef={linkingState.instanceSelectAllRef}
        onOpenExpense={onOpenExpense}
        onOpenLinkModal={linkingState.openLinkModal}
        onToggleInstance={linkingState.handleToggleInstance}
        onToggleSelectAllInstances={linkingState.handleToggleSelectAllInstances}
        onClearSelectedInstances={linkingState.clearSelectedInstances}
        onOpenBulkUnlinkConfirm={linkingState.openBulkUnlinkConfirm}
        onOpenSingleUnlink={linkingState.openSingleUnlink}
      />

      <LinkExpensesModal
        open={linkingState.linkModalOpen}
        fullTitle={fullTitle}
        currency={currency}
        groupCategoryIcons={groupCategoryIcons}
        offline={offline}
        linkQuery={linkingState.linkQuery}
        linkError={linkingState.linkError}
        linkLoading={linkingState.linkLoading}
        linkHasMore={linkingState.linkHasMore}
        linkTotalCount={linkingState.linkTotalCount}
        sortedLinkCandidates={linkingState.sortedLinkCandidates}
        selectableLinkIds={linkingState.selectableLinkIds}
        selectedLinks={linkingState.selectedLinks}
        selectedReassignCount={linkingState.selectedReassignCount}
        hiddenSelectedCount={linkingState.hiddenSelectedCount}
        allSelectableChecked={linkingState.allSelectableChecked}
        linking={linkingState.linking}
        selectAllRef={linkingState.selectAllRef}
        onClose={() => linkingState.closeLinkModal()}
        onQueryChange={linkingState.setLinkQuery}
        onToggleSelectAll={linkingState.handleToggleSelectAll}
        onToggleCandidate={linkingState.handleToggleLinkCandidate}
        onClearSelection={linkingState.clearSelectedLinks}
        onBulkAttach={() => void linkingState.handleBulkAttach()}
      />

      <RecurringUnlinkDialogs
        fullTitle={fullTitle}
        currency={currency}
        offline={offline}
        selectedInstances={linkingState.selectedInstances}
        selectedInstanceCount={linkingState.selectedInstanceCount}
        bulkUnlinkConfirmOpen={linkingState.bulkUnlinkConfirmOpen}
        bulkUnlinking={linkingState.bulkUnlinking}
        bulkUnlinkError={linkingState.bulkUnlinkError}
        onCloseBulkUnlinkModal={() => linkingState.closeBulkUnlinkModal()}
        onBulkDetach={() => void linkingState.handleBulkDetach()}
        unlinkTarget={linkingState.unlinkTarget}
        unlinkingId={linkingState.unlinkingId}
        unlinkError={linkingState.unlinkError}
        onConfirmDetach={(expenseId) => void linkingState.handleDetach(expenseId)}
        onCancelUnlink={linkingState.cancelSingleUnlink}
      />

      <DiscardChangesDialog
        open={edit.pendingDiscardAction !== null}
        onKeepEditing={edit.handleKeepEditing}
        onDiscard={edit.handleDiscard}
      />
    </section>
  );
}
