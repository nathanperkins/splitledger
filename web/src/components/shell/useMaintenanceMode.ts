import { useEffect, useRef, useState } from 'react';
import { api, onMaintenanceBlocked, type MaintenanceState } from '../../api/client';

interface UseMaintenanceModeParams {
  authLoading: boolean;
  isCurrentUserAdmin: boolean;
  maintenance: MaintenanceState | null;
  setMaintenance: (next: MaintenanceState | null) => void;
  bumpRefresh: () => void;
  onBlockedNonAdmin: () => void;
}

export function useMaintenanceMode({
  authLoading,
  isCurrentUserAdmin,
  maintenance,
  setMaintenance,
  bumpRefresh,
  onBlockedNonAdmin,
}: UseMaintenanceModeParams) {
  const isCurrentUserAdminRef = useRef(isCurrentUserAdmin);
  isCurrentUserAdminRef.current = isCurrentUserAdmin;
  const maintenanceBlocksCurrentUser = Boolean(maintenance?.enabled && !isCurrentUserAdmin);

  const [maintenanceDialogOpen, setMaintenanceDialogOpen] = useState(false);
  const [maintenanceChecking, setMaintenanceChecking] = useState(false);
  const [maintenanceFeedback, setMaintenanceFeedback] = useState('');
  const [maintenanceActionBusy, setMaintenanceActionBusy] = useState(false);
  const [maintenanceActionError, setMaintenanceActionError] = useState('');

  // Immediately flip into splash screen if any API call returns 503 with maintenance state.
  useEffect(() => {
    return onMaintenanceBlocked((next) => {
      setMaintenance(next);
      setMaintenanceFeedback('');
      if (!isCurrentUserAdminRef.current) {
        setMaintenanceDialogOpen(false);
        onBlockedNonAdmin();
      }
    });
  }, [onBlockedNonAdmin, setMaintenance]);

  // Gentle periodic check while a non-admin or signed-out user is on the maintenance splash page.
  useEffect(() => {
    if (!maintenanceBlocksCurrentUser || authLoading) {
      return;
    }
    let activeController: AbortController | null = null;
    const id = window.setInterval(() => {
      if (document.hidden) {
        return;
      }
      activeController?.abort();
      const controller = new AbortController();
      activeController = controller;
      void api
        .getMaintenanceStatus(controller.signal)
        .then((next) => {
          if (controller.signal.aborted) {
            return;
          }
          setMaintenance(next);
          if (!next.enabled) {
            setMaintenanceFeedback('');
            bumpRefresh();
          }
        })
        .catch(() => {
          // Keep showing current splash state until next check succeeds.
        });
    }, 60_000);
    return () => {
      window.clearInterval(id);
      activeController?.abort();
    };
  }, [maintenanceBlocksCurrentUser, authLoading, bumpRefresh, setMaintenance]);

  const handleCheckMaintenance = async () => {
    if (maintenanceChecking) {
      return;
    }
    setMaintenanceChecking(true);
    setMaintenanceFeedback('');
    try {
      const next = await api.getMaintenanceStatus();
      setMaintenance(next);
      if (next.enabled) {
        setMaintenanceFeedback('Still in maintenance mode. Please check again shortly.');
      } else {
        setMaintenanceFeedback('');
        bumpRefresh();
      }
    } catch (err) {
      setMaintenanceFeedback(
        err instanceof Error ? err.message : 'Unable to check status right now.',
      );
    } finally {
      setMaintenanceChecking(false);
    }
  };

  const handleTurnOffMaintenance = async () => {
    if (maintenanceActionBusy) {
      return;
    }
    setMaintenanceActionBusy(true);
    setMaintenanceActionError('');
    try {
      const next = await api.updateMaintenanceStatus({ enabled: false });
      setMaintenance(next);
      bumpRefresh();
    } catch (err) {
      setMaintenanceActionError(
        err instanceof Error ? err.message : 'Failed to turn off maintenance mode.',
      );
    } finally {
      setMaintenanceActionBusy(false);
    }
  };

  return {
    maintenanceBlocksCurrentUser,
    maintenanceDialogOpen,
    setMaintenanceDialogOpen,
    maintenanceChecking,
    maintenanceFeedback,
    maintenanceActionBusy,
    maintenanceActionError,
    setMaintenanceActionError,
    handleCheckMaintenance,
    handleTurnOffMaintenance,
  };
}
