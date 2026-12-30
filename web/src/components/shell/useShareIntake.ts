import { useCallback, useEffect, useRef, useState, type MutableRefObject } from 'react';
import {
  clearAllSharedFiles,
  clearPendingShareId,
  deleteSharedFiles,
  getPendingShareId,
  readSharedFiles,
  setPendingShareId,
} from '../../lib/shareIntake';
import { getShareErrorMessage } from './shellHelpers';

interface UseShareIntakeParams {
  authenticated: boolean;
  hasSyncedGroup: boolean;
  groupsReadyForUser: string | null;
  currentUserId: string | null;
  groupsLength: number;
  switchSeqRef: MutableRefObject<number>;
  onOpenScanReceipt: () => void;
}

export function useShareIntake({
  authenticated,
  hasSyncedGroup,
  groupsReadyForUser,
  currentUserId,
  groupsLength,
  switchSeqRef,
  onOpenScanReceipt,
}: UseShareIntakeParams) {
  const [sharedReceiptFiles, setSharedReceiptFiles] = useState<File[] | undefined>(undefined);
  const [shareIntakeBanner, setShareIntakeBanner] = useState('');
  const [shareIntakeTick, setShareIntakeTick] = useState(0);
  const consumingShareIdRef = useRef<string | null>(null);

  const clearShareIntake = useCallback(() => {
    setSharedReceiptFiles(undefined);
    consumingShareIdRef.current = null;
    setShareIntakeBanner('');
    clearPendingShareId();
    void clearAllSharedFiles();
  }, []);

  // Capture Android PWA share_id or share_error from URL immediately,
  // stripping query params so reloads never re-trigger or leak identifiers.
  useEffect(() => {
    const params = new URLSearchParams(window.location.search);
    const shareError = params.get('share_error');
    const shareId = params.get('share_id');
    let changed = false;
    if (shareError) {
      params.delete('share_error');
      changed = true;
      setShareIntakeBanner(getShareErrorMessage(shareError));
    }
    if (shareId) {
      setPendingShareId(shareId);
      params.delete('share_id');
      changed = true;
    }
    if (changed) {
      const qs = params.toString();
      const nextUrl = `${window.location.pathname}${qs ? `?${qs}` : ''}${window.location.hash}`;
      window.history.replaceState(window.history.state, '', nextUrl);
      setShareIntakeTick((t) => t + 1);
    }
  }, []);

  // Consume any pending share_id once the user is signed in and a group is loaded.
  // Avoid clearing sessionStorage or deleting IndexedDB before the async read settles so
  // React StrictMode double-mounts or unrelated re-renders never drop the shared receipt.
  useEffect(() => {
    if (!authenticated) {
      return;
    }
    const pendingShare = getPendingShareId();
    if (!hasSyncedGroup) {
      if (groupsReadyForUser === currentUserId && groupsLength === 0 && pendingShare) {
        setShareIntakeBanner('Create or join a group first to scan your shared receipt.');
      }
      return;
    }
    if (pendingShare) {
      if (consumingShareIdRef.current === pendingShare) {
        return;
      }
      consumingShareIdRef.current = pendingShare;
      const startSeq = switchSeqRef.current;
      void readSharedFiles(pendingShare)
        .then((files) => {
          if (consumingShareIdRef.current === pendingShare) {
            consumingShareIdRef.current = null;
          }
          if (switchSeqRef.current !== startSeq) {
            return;
          }
          clearPendingShareId();
          void deleteSharedFiles(pendingShare);
          if (files.length === 0) {
            setShareIntakeBanner('Shared receipt expired or was empty. Please share it again.');
            return;
          }
          setShareIntakeBanner('');
          setSharedReceiptFiles(files);
          onOpenScanReceipt();
        })
        .catch(() => {
          if (consumingShareIdRef.current === pendingShare) {
            consumingShareIdRef.current = null;
          }
          if (switchSeqRef.current !== startSeq) {
            return;
          }
          clearPendingShareId();
          void deleteSharedFiles(pendingShare);
          setShareIntakeBanner('Could not open the shared receipt. Please share it again.');
        });
    }
  }, [
    authenticated,
    hasSyncedGroup,
    groupsReadyForUser,
    currentUserId,
    groupsLength,
    shareIntakeTick,
    switchSeqRef,
    onOpenScanReceipt,
  ]);

  return {
    sharedReceiptFiles,
    setSharedReceiptFiles,
    shareIntakeBanner,
    setShareIntakeBanner,
    clearShareIntake,
  };
}
