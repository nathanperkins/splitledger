import { useCallback, useState } from 'react';
import type { ExpenseDetailDTO } from '../../api/client';
import type { RemindSettleInitialSelection } from '../ledger/RemindSettleDialog';

export function useShellDialogs() {
  const [addExpenseOpen, setAddExpenseOpen] = useState(false);
  const [duplicateExpense, setDuplicateExpense] = useState<ExpenseDetailDTO | null>(null);
  const [addExpenseSession, setAddExpenseSession] = useState(0);
  const [expenseDetailRefreshTick, setExpenseDetailRefreshTick] = useState(0);
  const [scanReceiptOpen, setScanReceiptOpen] = useState(false);
  const [settleUpOpen, setSettleUpOpen] = useState(false);
  const [settleUpToUserId, setSettleUpToUserId] = useState<string | null>(null);
  const [remindSettleOpen, setRemindSettleOpen] = useState(false);
  const [remindSelection, setRemindSelection] = useState<RemindSettleInitialSelection | null>(null);
  const [newGroupOpen, setNewGroupOpen] = useState(false);
  const [invitePartnerOpen, setInvitePartnerOpen] = useState(false);
  const [addMemberOpen, setAddMemberOpen] = useState(false);
  const [profileOpen, setProfileOpen] = useState(false);
  const [connectedAppsOpen, setConnectedAppsOpen] = useState(false);
  const [menuOpen, setMenuOpen] = useState(false);

  const closeMenu = useCallback(() => setMenuOpen(false), []);
  const toggleMenu = useCallback(() => setMenuOpen((prev) => !prev), []);
  const closeConnectedAppsDialog = useCallback(() => setConnectedAppsOpen(false), []);
  const openScanReceipt = useCallback(() => setScanReceiptOpen(true), []);
  const closeAddExpenseDialog = useCallback(() => setAddExpenseOpen(false), []);
  const openSettleUp = useCallback((toUserId?: string | null) => {
    setSettleUpToUserId(toUserId?.trim() || null);
    setSettleUpOpen(true);
  }, []);
  const closeSettleUp = useCallback(() => {
    setSettleUpOpen(false);
    setSettleUpToUserId(null);
  }, []);
  const openRemindSettle = useCallback((selection?: RemindSettleInitialSelection | null) => {
    setRemindSelection(selection ?? null);
    setRemindSettleOpen(true);
  }, []);
  const closeRemindSettle = useCallback(() => {
    setRemindSettleOpen(false);
    setRemindSelection(null);
  }, []);
  const openDuplicateExpense = useCallback((expense: ExpenseDetailDTO) => {
    setDuplicateExpense(expense);
    setAddExpenseSession((s) => s + 1);
    setAddExpenseOpen(true);
  }, []);
  const openNewExpense = useCallback(() => {
    setDuplicateExpense(null);
    setAddExpenseSession((s) => s + 1);
    setAddExpenseOpen(true);
  }, []);
  const bumpExpenseDetailRefresh = useCallback(() => {
    setExpenseDetailRefreshTick((t) => t + 1);
  }, []);

  const closeAllShellDialogs = useCallback(() => {
    setMenuOpen(false);
    setProfileOpen(false);
    setConnectedAppsOpen(false);
    setAddExpenseOpen(false);
    setDuplicateExpense(null);
    setScanReceiptOpen(false);
    setSettleUpOpen(false);
    setSettleUpToUserId(null);
    setRemindSettleOpen(false);
    setRemindSelection(null);
    setNewGroupOpen(false);
    setInvitePartnerOpen(false);
    setAddMemberOpen(false);
  }, []);

  const resetGroupDialogs = useCallback((preserveScanReceipt: boolean) => {
    setAddExpenseOpen(false);
    setDuplicateExpense(null);
    if (!preserveScanReceipt) {
      setScanReceiptOpen(false);
    }
    setSettleUpOpen(false);
    setSettleUpToUserId(null);
    setRemindSettleOpen(false);
    setRemindSelection(null);
    setInvitePartnerOpen(false);
  }, []);

  return {
    addExpenseOpen,
    setAddExpenseOpen,
    duplicateExpense,
    setDuplicateExpense,
    addExpenseSession,
    expenseDetailRefreshTick,
    bumpExpenseDetailRefresh,
    scanReceiptOpen,
    setScanReceiptOpen,
    settleUpOpen,
    setSettleUpOpen,
    settleUpToUserId,
    openSettleUp,
    closeSettleUp,
    remindSettleOpen,
    remindSelection,
    openRemindSettle,
    closeRemindSettle,
    newGroupOpen,
    setNewGroupOpen,
    invitePartnerOpen,
    setInvitePartnerOpen,
    addMemberOpen,
    setAddMemberOpen,
    profileOpen,
    setProfileOpen,
    connectedAppsOpen,
    setConnectedAppsOpen,
    menuOpen,
    closeMenu,
    toggleMenu,
    closeConnectedAppsDialog,
    openScanReceipt,
    closeAddExpenseDialog,
    openDuplicateExpense,
    openNewExpense,
    closeAllShellDialogs,
    resetGroupDialogs,
  };
}
