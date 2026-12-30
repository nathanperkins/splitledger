import type { ReactNode } from 'react';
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
import { AddExpenseDialog } from '../expenses/AddExpenseDialog';
import { ConnectedAppsDialog } from '../groups/ConnectedAppsDialog';
import { AddMemberDialog, CreateGroupDialog } from '../groups/GroupDialogs';
import { InvitePartnerDialog } from '../groups/InvitePartnerDialog';
import { ProfileSettingsDialog } from '../groups/ProfileSettingsDialog';
import { SettleUpDialog } from '../ledger/SettleUpDialog';
import { ScanReceiptDialog } from '../receipts/ScanReceiptDialog';
import { ConfirmDialog } from '../ui/ConfirmDialog';
import { ModalDialog } from '../ui/ModalDialog';
import type { useGroupActions } from './useGroupActions';
import type { useShellDialogs } from './useShellDialogs';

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
    setSettleUpOpen,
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

  return (
    <>
      {scanDialogGroup && (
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
      )}

      {syncedGroup && (
        <>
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

          {syncedLedger && (
            <SettleUpDialog
              open={settleUpOpen}
              onClose={() => setSettleUpOpen(false)}
              group={syncedGroup}
              ledger={syncedLedger}
              currentUserId={user.id}
              onSettled={onSettled}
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
      {mcpConfig.enabled && (
        <ConnectedAppsDialog
          key={user.id}
          open={connectedAppsOpen}
          onClose={() => setConnectedAppsOpen(false)}
          mcpUrl={mcpConfig.url}
        />
      )}
      {adminMaintenanceDialog}
      {signOutConfirmDialog}
    </>
  );
}
