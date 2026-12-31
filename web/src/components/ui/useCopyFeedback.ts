import { useCallback, useEffect, useRef, useState } from 'react';
import { copyTextToClipboard } from '../../lib/share';

// Page-wide dedup ensures VoiceOver re-announces identical consecutive feedback.
let lastCopyAnnouncement = '';

export type CopyFeedbackState = 'idle' | 'copied' | 'failed';

/**
 * Shared accessible copy-feedback state matching Modern Web Guidance:
 * keeps buttons enabled, resets after 2s, and deduplicates consecutive live-region messages.
 */
export function useCopyFeedback() {
  const [copyState, setCopyState] = useState<CopyFeedbackState>('idle');
  const [announcement, setAnnouncement] = useState('');
  const mountedRef = useRef(true);
  const timerRef = useRef<number | null>(null);
  const rafRef = useRef<number | null>(null);

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
      if (timerRef.current !== null) {
        window.clearTimeout(timerRef.current);
      }
      if (rafRef.current !== null) {
        window.cancelAnimationFrame(rafRef.current);
      }
    };
  }, []);

  const report = useCallback((ok: boolean) => {
    if (!mountedRef.current) {
      return;
    }
    if (timerRef.current !== null) {
      window.clearTimeout(timerRef.current);
    }
    if (rafRef.current !== null) {
      window.cancelAnimationFrame(rafRef.current);
    }
    let msg = ok ? 'Copied' : 'Copy failed';
    if (msg === lastCopyAnnouncement) {
      msg += '\u00A0';
    }
    lastCopyAnnouncement = msg;
    setCopyState(ok ? 'copied' : 'failed');
    setAnnouncement('');
    rafRef.current = window.requestAnimationFrame(() => {
      rafRef.current = null;
      if (mountedRef.current) {
        setAnnouncement(msg);
      }
    });
    timerRef.current = window.setTimeout(() => {
      timerRef.current = null;
      if (mountedRef.current) {
        setCopyState('idle');
        setAnnouncement('');
      }
    }, 2000);
  }, []);

  const copy = useCallback(
    async (text: string): Promise<boolean> => {
      const ok = await copyTextToClipboard(text);
      report(ok);
      return ok;
    },
    [report],
  );

  return {
    copyState,
    announcement,
    copy,
  };
}
