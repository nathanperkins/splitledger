import { useCallback, useEffect, useRef, useState } from 'react';
import {
  APP_UPDATE_CHECK_MIN_INTERVAL_MS,
  APP_UPDATE_POLL_INTERVAL_MS,
  APP_UPDATE_RELOAD_FALLBACK_MS,
  extractEntryScriptSrc,
  isNewerBuild,
  pickPreferredEntryScriptSrc,
} from '../../lib/appUpdate';

export interface AppUpdateState {
  updateAvailable: boolean;
  isRefreshing: boolean;
  applyUpdate: () => void;
  dismissUpdate: () => void;
}

function readCurrentEntryScriptSrc(): string | null {
  if (typeof document === 'undefined') {
    return null;
  }
  const scripts = document.querySelectorAll('script[type="module"][src^="/assets/"]');
  return pickPreferredEntryScriptSrc(Array.from(scripts, (el) => el.getAttribute('src')));
}

export function useAppUpdate(): AppUpdateState {
  const [updateAvailable, setUpdateAvailable] = useState(false);
  const [isRefreshing, setIsRefreshing] = useState(false);

  const currentEntrySrcRef = useRef<string | null>(null);
  const detectedEntrySrcRef = useRef<string | null>(null);
  const dismissedEntrySrcsRef = useRef<Set<string>>(new Set());
  const regRef = useRef<ServiceWorkerRegistration | null>(null);
  const waitingWorkerRef = useRef<ServiceWorker | null>(null);
  const dismissedWorkersRef = useRef<WeakSet<ServiceWorker>>(new WeakSet());
  const lastCheckAtRef = useRef<number>(0);
  const checkInFlightRef = useRef<boolean>(false);
  const reloadingRef = useRef<boolean>(false);
  const fallbackTimerRef = useRef<number | null>(null);
  const controllerChangeCleanupRef = useRef<(() => void) | null>(null);

  useEffect(() => {
    currentEntrySrcRef.current = readCurrentEntryScriptSrc();
    lastCheckAtRef.current = Date.now();
    if (typeof window === 'undefined' || typeof document === 'undefined') {
      return;
    }

    let cancelled = false;
    let attached = false;
    let activeReg: ServiceWorkerRegistration | null = null;
    const workerCleanups: Array<() => void> = [];
    const attachedWorkers = new WeakSet<ServiceWorker>();

    const markWaiting = (worker: ServiceWorker | null) => {
      if (cancelled || !worker) {
        return;
      }
      if (!('serviceWorker' in navigator) || !navigator.serviceWorker.controller) {
        return;
      }
      waitingWorkerRef.current = worker;
      if (!dismissedWorkersRef.current.has(worker)) {
        setUpdateAvailable(true);
      }
    };

    const watchWorker = (worker: ServiceWorker | null) => {
      if (!worker || attachedWorkers.has(worker)) {
        return;
      }
      attachedWorkers.add(worker);
      const onStateChange = () => {
        if (worker.state === 'installed') {
          markWaiting(worker);
        } else if (
          (worker.state === 'redundant' || worker.state === 'activated') &&
          waitingWorkerRef.current === worker
        ) {
          waitingWorkerRef.current = null;
        }
      };
      worker.addEventListener('statechange', onStateChange);
      workerCleanups.push(() => worker.removeEventListener('statechange', onStateChange));
    };

    const onUpdateFound = () => {
      if (activeReg) {
        watchWorker(activeReg.installing);
      }
    };

    const attachRegistration = (reg: ServiceWorkerRegistration | undefined) => {
      if (cancelled || attached || !reg) {
        return;
      }
      attached = true;
      activeReg = reg;
      regRef.current = reg;
      if (reg.waiting) {
        markWaiting(reg.waiting);
      }
      watchWorker(reg.installing);
      reg.addEventListener('updatefound', onUpdateFound);
    };

    if ('serviceWorker' in navigator) {
      navigator.serviceWorker
        .getRegistration('/')
        .then((reg) => {
          if (reg) {
            attachRegistration(reg);
            return undefined;
          }
          return navigator.serviceWorker.ready.then((readyReg) => {
            attachRegistration(readyReg);
          });
        })
        .catch(() => {
          // Progressive enhancement: ignore unsupported/blocked SW lookups.
        });
    }

    const checkForUpdate = async () => {
      if (cancelled || checkInFlightRef.current) {
        return;
      }
      if (!navigator.onLine || document.visibilityState !== 'visible') {
        return;
      }
      const now = Date.now();
      if (now - lastCheckAtRef.current < APP_UPDATE_CHECK_MIN_INTERVAL_MS) {
        return;
      }
      lastCheckAtRef.current = now;
      checkInFlightRef.current = true;
      try {
        const currentSrc = currentEntrySrcRef.current;
        if (currentSrc) {
          try {
            const res = await fetch('/', { cache: 'no-store', credentials: 'same-origin' });
            const contentType = res.headers.get('content-type') ?? '';
            if (res.ok && contentType.toLowerCase().includes('text/html')) {
              const html = await res.text();
              if (!cancelled && isNewerBuild(currentSrc, html)) {
                const nextSrc = extractEntryScriptSrc(html);
                if (nextSrc) {
                  detectedEntrySrcRef.current = nextSrc;
                  if (!dismissedEntrySrcsRef.current.has(nextSrc)) {
                    setUpdateAvailable(true);
                  }
                }
              }
            }
          } catch {
            // Swallow offline or transient network errors during HTML version checks.
          }
        }
        try {
          await regRef.current?.update();
        } catch {
          // Swallow offline or transient network errors during SW update checks.
        }
      } finally {
        checkInFlightRef.current = false;
      }
    };

    const onVisibilityChange = () => {
      if (document.visibilityState === 'visible') {
        void checkForUpdate();
      }
    };
    const onOnline = () => {
      void checkForUpdate();
    };

    document.addEventListener('visibilitychange', onVisibilityChange);
    window.addEventListener('online', onOnline);
    const pollId = window.setInterval(() => {
      if (document.visibilityState === 'visible') {
        void checkForUpdate();
      }
    }, APP_UPDATE_POLL_INTERVAL_MS);

    return () => {
      cancelled = true;
      document.removeEventListener('visibilitychange', onVisibilityChange);
      window.removeEventListener('online', onOnline);
      window.clearInterval(pollId);
      if (activeReg) {
        activeReg.removeEventListener('updatefound', onUpdateFound);
      }
      for (const cleanup of workerCleanups) {
        cleanup();
      }
      if (fallbackTimerRef.current !== null) {
        window.clearTimeout(fallbackTimerRef.current);
        fallbackTimerRef.current = null;
      }
      if (controllerChangeCleanupRef.current) {
        controllerChangeCleanupRef.current();
        controllerChangeCleanupRef.current = null;
      }
    };
  }, []);

  const applyUpdate = useCallback(() => {
    if (typeof window === 'undefined' || reloadingRef.current) {
      return;
    }
    reloadingRef.current = true;
    setIsRefreshing(true);

    const doReload = () => {
      if (fallbackTimerRef.current !== null) {
        window.clearTimeout(fallbackTimerRef.current);
        fallbackTimerRef.current = null;
      }
      if (controllerChangeCleanupRef.current) {
        controllerChangeCleanupRef.current();
        controllerChangeCleanupRef.current = null;
      }
      window.location.reload();
    };

    const waiting =
      regRef.current?.waiting ??
      (waitingWorkerRef.current?.state === 'installed' ? waitingWorkerRef.current : null);
    if (!waiting || typeof navigator === 'undefined' || !('serviceWorker' in navigator)) {
      doReload();
      return;
    }

    let triggered = false;
    const triggerReload = () => {
      if (triggered) {
        return;
      }
      triggered = true;
      doReload();
    };

    navigator.serviceWorker.addEventListener('controllerchange', triggerReload, { once: true });
    controllerChangeCleanupRef.current = () => {
      navigator.serviceWorker.removeEventListener('controllerchange', triggerReload);
    };
    fallbackTimerRef.current = window.setTimeout(triggerReload, APP_UPDATE_RELOAD_FALLBACK_MS);

    try {
      waiting.postMessage({ type: 'SKIP_WAITING' });
    } catch {
      triggerReload();
    }
  }, []);

  const dismissUpdate = useCallback(() => {
    if (detectedEntrySrcRef.current) {
      dismissedEntrySrcsRef.current.add(detectedEntrySrcRef.current);
    }
    const waiting =
      regRef.current?.waiting ??
      (waitingWorkerRef.current?.state === 'installed' ? waitingWorkerRef.current : null);
    if (waiting) {
      dismissedWorkersRef.current.add(waiting);
    }
    setUpdateAvailable(false);
  }, []);

  return { updateAvailable, isRefreshing, applyUpdate, dismissUpdate };
}
