import { useEffect, type ReactNode } from 'react';
import type {
  GroupDetailDTO,
  GroupSummaryDTO,
  LedgerResponse,
  MaintenanceState,
  UserDTO,
} from '../../api/client';
import { formatDateWithYear } from '../../lib/dates';
import { formatExpenseTitle } from '../../lib/expenseLabel';
import { formatMinor } from '../../lib/money';
import type { QueuedExpenseItem } from '../../lib/offlineQueue';
import { formatFrequencyAdjective, formatFrequencyPerUnit } from '../../lib/recurring';
import { AddMemberDialog, CreateGroupDialog } from '../groups/GroupDialogs';
import { InvitePartnerDialog } from '../groups/InvitePartnerDialog';
import { RemindSettleDialog } from '../ledger/RemindSettleDialog';
import { ConfirmDialog } from '../ui/ConfirmDialog';
import { createLazyModule, LazyBoundary } from '../ui/LazyBoundary';
import { ModalDialog } from '../ui/ModalDialog';
import type { useGroupActions } from './useGroupActions';
import type { useShellDialogs } from './useShellDialogs';

const scanReceiptDialogLazy = createLazyModule(() =>
  import('../receipts/ScanReceiptDialog').then((m) => ({ default: m.ScanReceiptDialog })),
);
const addExpenseDialogLazy = createLazyModule(() =>
  import('../expenses/AddExpenseDialog').then((m) => ({ default: m.AddExpenseDialog })),
);
const settleUpDialogLazy = createLazyModule(() =>
  import('../ledger/SettleUpDialog').then((m) => ({ default: m.SettleUpDialog })),
);
const profileSettingsDialogLazy = createLazyModule(() =>
  import('../groups/ProfileSettingsDialog').then((m) => ({ default: m.ProfileSettingsDialog })),
);
const connectedAppsDialogLazy = createLazyModule(() =>
  import('../groups/ConnectedAppsDialog').then((m) => ({ default: m.ConnectedAppsDialog })),
);

const ScanReceiptDialog = scanReceiptDialogLazy.Component;
const AddExpenseDialog = addExpenseDialogLazy.Component;
const SettleUpDialog = settleUpDialogLazy.Component;
const ProfileSettingsDialog = profileSettingsDialogLazy.Component;
const ConnectedAppsDialog = connectedAppsDialogLazy.Component;

interface AppDialogsProps {
  user: UserDTO;
  groups: GroupSummaryDTO[];
  activeGroupId: string | null;
  groupDetail: GroupDetailDTO | null;
  syncedGroup: GroupDetailDTO | null;
  syncedLedger: LedgerResponse | null;
  activeGroupCurrency: string;
  groupSuggestions: { groupId: string; tags: string[]; metadataKeys: string[] } | null;
  knownTags: string[];
  isOffline: boolean;
  actions: ReturnType<typeof useGroupActions>;
  dialogs: ReturnType<typeof useShellDialogs>;
  onCloseScanReceipt: () => void;
  onSelectGroupInScanDialog: (groupId: string) => void;
  sharedReceiptFiles: File[] | undefined;
  onReceiptCreated: (opts?: { keepOpen?: boolean }) => void;
  onCloseAddExpense: () => void;
  editingQueuedItem: QueuedExpenseItem | null;
  onExpenseCreated: (created: { id: string }) => void;
  onExpenseQueued: (item: QueuedExpenseItem, mode: 'created' | 'updated') => void;
  onSettled: () => void;
  onMemberAdded: (updated: GroupDetailDTO) => void;
  onGroupCreated: (created: GroupDetailDTO) => void;
  onUserSynced: (updated: UserDTO) => void;
  onUserUpdated: (updated: UserDTO) => void;
  onLogout: () => Promise<void>;
  maintenance: MaintenanceState | null;
  onOpenMaintenanceFromProfile: () => void;
  mcpConfig: { enabled: boolean; url: string };
  adminMaintenanceDialog: ReactNode;
  signOutConfirmDialog: ReactNode;
}

export function AppDialogs({
  user,
  groups,
  activeGroupId,
  groupDetail,
  syncedGroup,
  syncedLedger,
  activeGroupCurrency,
  groupSuggestions,
  knownTags,
  isOffline,
  actions,
  dialogs,
  onCloseScanReceipt,
  onSelectGroupInScanDialog,
  sharedReceiptFiles,
  onReceiptCreated,
  onCloseAddExpense,
  editingQueuedItem,
  onExpenseCreated,
  onExpenseQueued,
  onSettled,
  onMemberAdded,
  onGroupCreated,
  onUserSynced,
  onUserUpdated,
  onLogout,
  maintenance,
  onOpenMaintenanceFromProfile,
  mcpConfig,
  adminMaintenanceDialog,
  signOutConfirmDialog,
}: AppDialogsProps) {
  const {
    scanReceiptOpen,
    addExpenseOpen,
    duplicateExpense,
    addExpenseSession,
    settleUpOpen,
    invitePartnerOpen,
    setInvitePartnerOpen,
    addMemberOpen,
    setAddMemberOpen,
    newGroupOpen,
    setNewGroupOpen,
    profileOpen,
    setProfileOpen,
    connectedAppsOpen,
    setConnectedAppsOpen,
  } = dialogs;
  const {
    stopConfirmTarget,
    setStopConfirmTarget,
    handleConfirmStopRecurring,
    skipConfirmTarget,
    setSkipConfirmTarget,
    skipConfirmError,
    setSkipConfirmError,
    handleConfirmSkipRecurring,
    busyRecurringIds,
  } = actions;

  const scanDialogGroup = syncedGroup ?? (scanReceiptOpen ? groupDetail : null);
  const scanGroupSwitching = Boolean(
    scanReceiptOpen && scanDialogGroup && activeGroupId && scanDialogGroup.id !== activeGroupId,
  );
  const hasSyncedGroup = Boolean(syncedGroup);

  // Warm AddExpenseDialog on idle while online so offline expense queuing works
  // even if the user goes offline before ever opening the dialog.
  useEffect(() => {
    if (!hasSyncedGroup || isOffline) {
      return;
    }
    const prefetch = () => {
      addExpenseDialogLazy.prefetch();
    };
    if (typeof window.requestIdleCallback === 'function') {
      const id = window.requestIdleCallback(prefetch, { timeout: 3000 });
      return () => window.cancelIdleCallback(id);
    }
    const timer = window.setTimeout(prefetch, 1500);
    return () => window.clearTimeout(timer);
  }, [hasSyncedGroup, isOffline]);

  return (
    <>
      {scanReceiptOpen && scanDialogGroup && (
        <LazyBoundary
          dialogTitle="Scan Receipt"
          loadingLabel="Loading receipt scanner…"
          errorLabel="the receipt scanner"
          onReset={scanReceiptDialogLazy.reset}
          onCloseDialog={onCloseScanReceipt}
        >
          <ScanReceiptDialog
            open={scanReceiptOpen}
            onClose={onCloseScanReceipt}
            group={scanDialogGroup}
            selectedGroupId={activeGroupId ?? scanDialogGroup.id}
            groupSwitching={scanGroupSwitching}
            groups={groups}
            onSelectGroup={onSelectGroupInScanDialog}
            currentUserId={user.id}
            suggestedTags={
              groupSuggestions?.groupId === scanDialogGroup.id ? groupSuggestions.tags : knownTags
            }
            suggestedMetadataKeys={
              groupSuggestions?.groupId === scanDialogGroup.id ? groupSuggestions.metadataKeys : []
            }
            initialFiles={sharedReceiptFiles}
            onCreated={onReceiptCreated}
          />
        </LazyBoundary>
      )}

      {syncedGroup && (
        <>
          {addExpenseOpen && (
            <LazyBoundary
              dialogTitle="Add Expense"
              loadingLabel="Loading expense form…"
              errorLabel="the expense form"
              onReset={addExpenseDialogLazy.reset}
              onCloseDialog={onCloseAddExpense}
            >
              <AddExpenseDialog
                open={addExpenseOpen}
                onClose={onCloseAddExpense}
                group={syncedGroup}
                currentUserId={user.id}
                suggestedTags={
                  groupSuggestions?.groupId === syncedGroup.id ? groupSuggestions.tags : knownTags
                }
                suggestedMetadataKeys={
                  groupSuggestions?.groupId === syncedGroup.id ? groupSuggestions.metadataKeys : []
                }
                duplicateExpense={duplicateExpense}
                editingQueuedItem={editingQueuedItem}
                sessionKey={addExpenseSession}
                readOnlyOffline={isOffline}
                onCreated={onExpenseCreated}
                onQueued={onExpenseQueued}
              />
            </LazyBoundary>
          )}

          {settleUpOpen && syncedLedger && (
            <LazyBoundary
              dialogTitle="Settle Up"
              loadingLabel="Loading settlement form…"
              errorLabel="the settlement dialog"
              onReset={settleUpDialogLazy.reset}
              onCloseDialog={dialogs.closeSettleUp}
            >
              <SettleUpDialog
                open={settleUpOpen}
                onClose={dialogs.closeSettleUp}
                group={syncedGroup}
                ledger={syncedLedger}
                currentUserId={user.id}
                initialToUserId={dialogs.settleUpToUserId}
                onOpenRemind={dialogs.openRemindSettle}
                onSettled={onSettled}
              />
            </LazyBoundary>
          )}

          {dialogs.remindSettleOpen && syncedLedger && (
            <RemindSettleDialog
              open={dialogs.remindSettleOpen}
              onClose={dialogs.closeRemindSettle}
              group={syncedGroup}
              ledger={syncedLedger}
              currentUserId={user.id}
              initialSelection={dialogs.remindSelection}
            />
          )}

          <InvitePartnerDialog
            open={invitePartnerOpen}
            onClose={() => setInvitePartnerOpen(false)}
            group={syncedGroup}
          />

          <AddMemberDialog
            open={addMemberOpen}
            onClose={() => setAddMemberOpen(false)}
            group={syncedGroup}
            onUpdated={onMemberAdded}
          />
        </>
      )}

      <ModalDialog
        open={stopConfirmTarget !== null}
        onClose={() => setStopConfirmTarget(null)}
        title={
          stopConfirmTarget
            ? `Stop repeating ${formatFrequencyAdjective(stopConfirmTarget.rule.frequency)} bill?`
            : 'Stop repeating bill?'
        }
        subtitle={
          stopConfirmTarget
            ? `${formatExpenseTitle(stopConfirmTarget.rule.payee, stopConfirmTarget.rule.description)} · Next due ${formatDateWithYear(stopConfirmTarget.rule.next_run_date)}`
            : undefined
        }
      >
        {stopConfirmTarget && (
          <div className="form-stack">
            <p style={{ margin: 0, fontSize: '0.9rem' }}>
              <strong>
                {formatExpenseTitle(
                  stopConfirmTarget.rule.payee,
                  stopConfirmTarget.rule.description,
                )}
              </strong>{' '}
              ({formatMinor(stopConfirmTarget.rule.amount_minor, activeGroupCurrency)}/
              {formatFrequencyPerUnit(stopConfirmTarget.rule.frequency)}) will no longer appear as a
              suggested recurring bill. Existing expenses in your ledger will not be affected.
            </p>
            <div className="form-actions">
              <button
                type="button"
                className="btn"
                data-initial-focus="true"
                onClick={() => setStopConfirmTarget(null)}
              >
                Cancel
              </button>
              <button
                type="button"
                className="btn btn-danger"
                disabled={isOffline || busyRecurringIds.has(stopConfirmTarget.rule.id)}
                title={isOffline ? 'Requires an internet connection' : undefined}
                onClick={handleConfirmStopRecurring}
              >
                Stop repeating
              </button>
            </div>
          </div>
        )}
      </ModalDialog>

      <ConfirmDialog
        open={skipConfirmTarget !== null}
        title="Skip this occurrence?"
        subtitle={
          skipConfirmTarget
            ? `${formatExpenseTitle(skipConfirmTarget.payee, skipConfirmTarget.description)} · Due ${formatDateWithYear(skipConfirmTarget.next_run_date)}`
            : undefined
        }
        description={
          skipConfirmTarget ? (
            <>
              Skip{' '}
              <strong>
                {formatExpenseTitle(skipConfirmTarget.payee, skipConfirmTarget.description)}
              </strong>{' '}
              ({formatMinor(skipConfirmTarget.amount_minor, activeGroupCurrency)}) due{' '}
              <strong>{formatDateWithYear(skipConfirmTarget.next_run_date)}</strong>? This will
              advance the next due date without recording an expense. You can adjust it in the
              Recurring tab.
            </>
          ) : null
        }
        confirmLabel="Skip Occurrence"
        confirmVariant="primary"
        busy={skipConfirmTarget ? busyRecurringIds.has(skipConfirmTarget.id) : false}
        busyLabel="Skipping…"
        confirmDisabled={isOffline}
        confirmDisabledTitle="Requires an internet connection"
        error={skipConfirmError}
        onConfirm={() => void handleConfirmSkipRecurring()}
        onCancel={() => {
          setSkipConfirmTarget(null);
          setSkipConfirmError('');
        }}
      />

      <CreateGroupDialog
        open={newGroupOpen}
        onClose={() => setNewGroupOpen(false)}
        onCreated={onGroupCreated}
      />

      {profileOpen && (
        <LazyBoundary
          dialogTitle="Profile & Avatar"
          loadingLabel="Loading profile settings…"
          errorLabel="profile settings"
          onReset={profileSettingsDialogLazy.reset}
          onCloseDialog={() => setProfileOpen(false)}
        >
          <ProfileSettingsDialog
            open={profileOpen}
            onClose={() => setProfileOpen(false)}
            user={user}
            onSynced={onUserSynced}
            onUpdated={onUserUpdated}
            onLogout={onLogout}
            maintenanceEnabled={Boolean(maintenance?.enabled)}
            onOpenMaintenance={onOpenMaintenanceFromProfile}
          />
        </LazyBoundary>
      )}
      {mcpConfig.enabled && connectedAppsOpen && (
        <LazyBoundary
          dialogTitle="Connected AI Apps"
          loadingLabel="Loading connected apps…"
          errorLabel="connected apps"
          onReset={connectedAppsDialogLazy.reset}
          onCloseDialog={() => setConnectedAppsOpen(false)}
        >
          <ConnectedAppsDialog
            key={user.id}
            open={connectedAppsOpen}
            onClose={() => setConnectedAppsOpen(false)}
            mcpUrl={mcpConfig.url}
          />
        </LazyBoundary>
      )}
      {adminMaintenanceDialog}
      {signOutConfirmDialog}
    </>
  );
}
