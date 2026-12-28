const SHARE_DB_NAME = 'splitledger-share-intake';
const SHARE_STORE_NAME = 'shares';
const SHARE_MAX_AGE_MS = 15 * 60 * 1000;

export const PENDING_SHARE_ID_KEY = 'splitledger:pending_share_id';
export const PENDING_INTAKE_ID_KEY = 'splitledger:pending_intake_id';

interface StoredShareRecord {
  id: string;
  createdAt: number;
  files: File[];
}

function openShareDB(): Promise<IDBDatabase> {
  return new Promise((resolve, reject) => {
    if (typeof indexedDB === 'undefined') {
      reject(new Error('IndexedDB unavailable'));
      return;
    }
    const req = indexedDB.open(SHARE_DB_NAME, 1);
    req.onupgradeneeded = () => {
      const db = req.result;
      if (!db.objectStoreNames.contains(SHARE_STORE_NAME)) {
        db.createObjectStore(SHARE_STORE_NAME, { keyPath: 'id' });
      }
    };
    req.onsuccess = () => resolve(req.result);
    req.onerror = () => reject(req.error ?? new Error('Failed to open share intake DB'));
  });
}

export async function readSharedFiles(shareId: string): Promise<File[]> {
  if (!shareId.trim()) {
    return [];
  }
  const db = await openShareDB();
  try {
    return await new Promise<File[]>((resolve, reject) => {
      const tx = db.transaction(SHARE_STORE_NAME, 'readonly');
      const store = tx.objectStore(SHARE_STORE_NAME);
      const getReq = store.get(shareId);
      let result: File[] = [];
      getReq.onsuccess = () => {
        const record = getReq.result as StoredShareRecord | undefined;
        if (
          record &&
          Array.isArray(record.files) &&
          typeof record.createdAt === 'number' &&
          Date.now() - record.createdAt <= SHARE_MAX_AGE_MS
        ) {
          result = record.files.map((item, idx) =>
            item instanceof File
              ? item
              : new File([item as Blob], `shared-receipt-${idx + 1}`, {
                  type: (item as Blob).type || 'application/octet-stream',
                }),
          );
        }
      };
      getReq.onerror = () => reject(getReq.error ?? new Error('Failed to read shared files'));
      tx.oncomplete = () => resolve(result);
      tx.onerror = () => reject(tx.error ?? new Error('Share intake transaction failed'));
    });
  } finally {
    db.close();
  }
}

export async function deleteSharedFiles(shareId: string): Promise<void> {
  if (!shareId.trim()) {
    return;
  }
  try {
    const db = await openShareDB();
    try {
      await new Promise<void>((resolve, reject) => {
        const tx = db.transaction(SHARE_STORE_NAME, 'readwrite');
        tx.objectStore(SHARE_STORE_NAME).delete(shareId);
        tx.oncomplete = () => resolve();
        tx.onerror = () => reject(tx.error);
      });
    } finally {
      db.close();
    }
  } catch {
    // Best-effort cleanup when IndexedDB is unavailable.
  }
}

export async function readAndDeleteSharedFiles(shareId: string): Promise<File[]> {
  const files = await readSharedFiles(shareId);
  await deleteSharedFiles(shareId);
  return files;
}

export async function clearAllSharedFiles(): Promise<void> {
  try {
    const db = await openShareDB();
    try {
      await new Promise<void>((resolve, reject) => {
        const tx = db.transaction(SHARE_STORE_NAME, 'readwrite');
        tx.objectStore(SHARE_STORE_NAME).clear();
        tx.oncomplete = () => resolve();
        tx.onerror = () => reject(tx.error);
      });
    } finally {
      db.close();
    }
  } catch {
    // Best-effort cleanup on logout when IndexedDB is unavailable.
  }
}

export function setPendingShareId(shareId: string): void {
  try {
    sessionStorage.setItem(PENDING_SHARE_ID_KEY, shareId);
  } catch {
    // Ignore storage errors in restricted browsing modes.
  }
}

export function getPendingShareId(): string | null {
  try {
    return sessionStorage.getItem(PENDING_SHARE_ID_KEY);
  } catch {
    return null;
  }
}

export function clearPendingShareId(): void {
  try {
    sessionStorage.removeItem(PENDING_SHARE_ID_KEY);
  } catch {
    // Ignore.
  }
}

export function setPendingIntakeId(intakeId: string): void {
  try {
    sessionStorage.setItem(PENDING_INTAKE_ID_KEY, intakeId);
  } catch {
    // Ignore.
  }
}

export function getPendingIntakeId(): string | null {
  try {
    return sessionStorage.getItem(PENDING_INTAKE_ID_KEY);
  } catch {
    return null;
  }
}

export function clearPendingIntakeId(): void {
  try {
    sessionStorage.removeItem(PENDING_INTAKE_ID_KEY);
  } catch {
    // Ignore.
  }
}

export function clearAllPendingIntakes(): void {
  clearPendingShareId();
  clearPendingIntakeId();
}
