import { useCallback, useEffect, useRef, useState } from 'react';
import {
  APP_UPDATE_CHECK_MIN_INTERVAL_MS,
  APP_UPDATE_POLL_INTERVAL_MS,
  APP_UPDATE_RELOAD_FALLBACK_MS,
  classifyBuildComparison,
  extractEntryScriptSrc,
  pickPreferredEntryScriptSrc,
  type BuildComparison,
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

async function fetchBuildComparison(
  currentSrc: string | null,
): Promise<{ status: BuildComparison; nextSrc: string | null }> {
  if (!currentSrc) {
    return { status: 'unknown', nextSrc: null };
  }
  try {
    const res = await fetch('/', { cache: 'no-store', credentials: 'same-origin' });
    const contentType = res.headers.get('content-type') ?? '';
    if (!res.ok || !contentType.toLowerCase().includes('text/html')) {
      return { status: 'unknown', nextSrc: null };
    }
    const html = await res.text();
    return {
      status: classifyBuildComparison(currentSrc, html),
      nextSrc: extractEntryScriptSrc(html),
    };
  } catch {
    return { status: 'unknown', nextSrc: null };
  }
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
  const autoActivatingWorkersRef = useRef<WeakSet<ServiceWorker>>(new WeakSet());
  const silentSkipWaitingWorkerRef = useRef<ServiceWorker | null>(null);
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
    let hadController = 'serviceWorker' in navigator && Boolean(navigator.serviceWorker.controller);
    const workerCleanups: Array<() => void> = [];
    const attachedWorkers = new WeakSet<ServiceWorker>();
    const inFlightWaitingChecks = new WeakSet<ServiceWorker>();

    const watchWorker = (worker: ServiceWorker | null) => {
      if (!worker || attachedWorkers.has(worker)) {
        return;
      }
      attachedWorkers.add(worker);
      const onStateChange = () => {
        if (worker.state === 'installed') {
          void handleWaitingWorker(worker);
        } else if (worker.state === 'redundant' || worker.state === 'activated') {
          if (worker.state === 'redundant' && silentSkipWaitingWorkerRef.current === worker) {
            silentSkipWaitingWorkerRef.current = null;
          }
          if (waitingWorkerRef.current === worker) {
            waitingWorkerRef.current = null;
          }
        }
      };
      worker.addEventListener('statechange', onStateChange);
      workerCleanups.push(() => worker.removeEventListener('statechange', onStateChange));
    };

    const silentlyActivateWaiting = (worker: ServiceWorker) => {
      if (!('serviceWorker' in navigator) || !navigator.serviceWorker.controller) {
        return;
      }
      if (autoActivatingWorkersRef.current.has(worker) || worker.state !== 'installed') {
        return;
      }
      watchWorker(worker);
      autoActivatingWorkersRef.current.add(worker);
      silentSkipWaitingWorkerRef.current = worker;
      try {
        worker.postMessage({ type: 'SKIP_WAITING' });
      } catch {
        autoActivatingWorkersRef.current.delete(worker);
        if (silentSkipWaitingWorkerRef.current === worker) {
          silentSkipWaitingWorkerRef.current = null;
        }
      }
    };

    const handleWaitingWorker = async (
      worker: ServiceWorker | null,
      prefetched?: { status: BuildComparison; nextSrc: string | null },
    ) => {
      if (cancelled || reloadingRef.current || !worker || worker.state !== 'installed') {
        return;
      }
      if (!('serviceWorker' in navigator) || !navigator.serviceWorker.controller) {
        return;
      }
      watchWorker(worker);
      waitingWorkerRef.current = worker;
      if (autoActivatingWorkersRef.current.has(worker) || inFlightWaitingChecks.has(worker)) {
        return;
      }
      if (!navigator.onLine) {
        return;
      }
      const currentSrc = currentEntrySrcRef.current;
      if (!currentSrc) {
        if (!dismissedWorkersRef.current.has(worker)) {
          setUpdateAvailable(true);
        }
        return;
      }
      let comparison: { status: BuildComparison; nextSrc: string | null };
      if (prefetched) {
        comparison = prefetched;
      } else {
        inFlightWaitingChecks.add(worker);
        try {
          comparison = await fetchBuildComparison(currentSrc);
        } finally {
          inFlightWaitingChecks.delete(worker);
        }
      }
      if (cancelled || reloadingRef.current || worker.state !== 'installed') {
        return;
      }
      if (comparison.status === 'same') {
        silentlyActivateWaiting(worker);
        return;
      }
      if (comparison.status === 'newer' && comparison.nextSrc) {
        detectedEntrySrcRef.current = comparison.nextSrc;
        if (
          !dismissedEntrySrcsRef.current.has(comparison.nextSrc) &&
          !dismissedWorkersRef.current.has(worker)
        ) {
          setUpdateAvailable(true);
        }
        return;
      }
      if (navigator.onLine && !dismissedWorkersRef.current.has(worker)) {
        setUpdateAvailable(true);
      }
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
        watchWorker(reg.waiting);
        void handleWaitingWorker(reg.waiting);
      }
      watchWorker(reg.installing);
      reg.addEventListener('updatefound', onUpdateFound);
    };

    const checkForUpdate = async (opts?: { force?: boolean }) => {
      if (cancelled || checkInFlightRef.current) {
        return;
      }
      if (!navigator.onLine || document.visibilityState !== 'visible') {
        return;
      }
      const now = Date.now();
      if (!opts?.force && now - lastCheckAtRef.current < APP_UPDATE_CHECK_MIN_INTERVAL_MS) {
        return;
      }
      lastCheckAtRef.current = now;
      checkInFlightRef.current = true;
      try {
        const [buildSettled] = await Promise.allSettled([
          fetchBuildComparison(currentEntrySrcRef.current),
          regRef.current?.update(),
        ]);
        if (cancelled) {
          return;
        }
        const buildResult =
          buildSettled.status === 'fulfilled'
            ? buildSettled.value
            : { status: 'unknown' as BuildComparison, nextSrc: null };
        if (buildResult.status === 'newer' && buildResult.nextSrc) {
          detectedEntrySrcRef.current = buildResult.nextSrc;
          if (!dismissedEntrySrcsRef.current.has(buildResult.nextSrc)) {
            setUpdateAvailable(true);
          }
        } else if (regRef.current?.waiting) {
          void handleWaitingWorker(regRef.current.waiting, buildResult);
        }
      } finally {
        checkInFlightRef.current = false;
      }
    };

    const onPassiveControllerChange = () => {
      if (reloadingRef.current) {
        return;
      }
      if (!hadController) {
        hadController = true;
        return;
      }
      const controller = navigator.serviceWorker.controller;
      if (controller && autoActivatingWorkersRef.current.has(controller)) {
        if (silentSkipWaitingWorkerRef.current === controller) {
          silentSkipWaitingWorkerRef.current = null;
        }
        return;
      }
      if (document.visibilityState === 'visible' && navigator.onLine) {
        void checkForUpdate({ force: true });
      }
    };

    if ('serviceWorker' in navigator) {
      navigator.serviceWorker.addEventListener('controllerchange', onPassiveControllerChange);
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
      if ('serviceWorker' in navigator) {
        navigator.serviceWorker.removeEventListener('controllerchange', onPassiveControllerChange);
      }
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

    void (async () => {
      let reg = regRef.current;
      if (!reg && typeof navigator !== 'undefined' && 'serviceWorker' in navigator) {
        try {
          reg = (await navigator.serviceWorker.getRegistration('/')) ?? null;
          if (reg) {
            regRef.current = reg;
          }
        } catch {
          reg = null;
        }
      }

      const waiting =
        reg?.waiting ??
        (waitingWorkerRef.current?.state === 'installed' ? waitingWorkerRef.current : null);
      const installing = !waiting ? (reg?.installing ?? null) : null;

      if (
        (!waiting && !installing) ||
        typeof navigator === 'undefined' ||
        !('serviceWorker' in navigator)
      ) {
        doReload();
        return;
      }

      let triggered = false;
      let detachInstallingListener: (() => void) | null = null;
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
        detachInstallingListener?.();
        detachInstallingListener = null;
      };
      fallbackTimerRef.current = window.setTimeout(triggerReload, APP_UPDATE_RELOAD_FALLBACK_MS);

      const postSkipWaiting = (target: ServiceWorker) => {
        try {
          target.postMessage({ type: 'SKIP_WAITING' });
        } catch {
          triggerReload();
        }
      };

      if (waiting) {
        postSkipWaiting(waiting);
        return;
      }
      if (installing) {
        if (installing.state === 'installed') {
          postSkipWaiting(installing);
          return;
        }
        if (installing.state === 'activated' || installing.state === 'redundant') {
          triggerReload();
          return;
        }
        const onInstallingStateChange = () => {
          if (installing.state === 'installed') {
            detachInstallingListener?.();
            detachInstallingListener = null;
            postSkipWaiting(installing);
          } else if (installing.state === 'activated' || installing.state === 'redundant') {
            detachInstallingListener?.();
            detachInstallingListener = null;
            triggerReload();
          }
        };
        installing.addEventListener('statechange', onInstallingStateChange);
        detachInstallingListener = () => {
          installing.removeEventListener('statechange', onInstallingStateChange);
        };
      }
    })();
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
