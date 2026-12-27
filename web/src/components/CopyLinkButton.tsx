import { useEffect, useRef, useState, type MouseEvent } from 'react';
import { buildShareUrl, copyTextToClipboard } from '../lib/share';
import type { AppRoute } from '../lib/router';

// Page-wide dedup ensures VoiceOver re-announces identical consecutive feedback.
let lastCopyAnnouncement = '';

interface CopyLinkButtonProps {
  /** Canonical AppRoute or root-relative path to copy as an absolute URL. */
  target: AppRoute | string;
  /** Accessible name describing what link is copied (required for icon-only buttons). */
  ariaLabel?: string;
  /** Optional visible idle label. Defaults to "Copy link". */
  label?: string;
  /** When true, renders a compact icon-only button suitable for dense card rows. */
  iconOnly?: boolean;
  className?: string;
}

function LinkIcon() {
  return (
    <svg
      width="14"
      height="14"
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth="2"
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
    >
      <path d="M10 13a5 5 0 0 0 7.54.54l3-3a5 5 0 0 0-7.07-7.07l-1.72 1.71" />
      <path d="M14 11a5 5 0 0 0-7.54-.54l-3 3a5 5 0 0 0 7.07 7.07l1.71-1.71" />
    </svg>
  );
}

function CheckIcon() {
  return (
    <svg
      width="14"
      height="14"
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth="2.4"
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
    >
      <polyline points="20 6 9 17 4 12" />
    </svg>
  );
}

export function CopyLinkButton({
  target,
  ariaLabel,
  label = 'Copy link',
  iconOnly = false,
  className = '',
}: CopyLinkButtonProps) {
  const [copyState, setCopyState] = useState<'idle' | 'copied' | 'failed'>('idle');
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

  const report = (ok: boolean) => {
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
  };

  const handleClick = async (event: MouseEvent<HTMLButtonElement>) => {
    event.stopPropagation();
    const url = buildShareUrl(target);
    const ok = await copyTextToClipboard(url);
    report(ok);
  };

  const statusText =
    copyState === 'copied' ? 'Copied' : copyState === 'failed' ? 'Copy failed' : '';
  const visibleLabel = statusText || label;

  return (
    <span className={`share-link-wrap${className ? ` ${className}` : ''}`}>
      <button
        type="button"
        className={`btn btn-sm copy-button share-link-btn${iconOnly ? ' share-link-btn-icon' : ''}`}
        data-copied={copyState === 'copied' ? '' : undefined}
        data-failed={copyState === 'failed' ? '' : undefined}
        aria-label={
          iconOnly
            ? ariaLabel || label
            : !statusText && ariaLabel
              ? ariaLabel
              : undefined
        }
        title={statusText || (iconOnly ? ariaLabel || label : label)}
        onClick={handleClick}
      >
        {copyState === 'copied' ? <CheckIcon /> : <LinkIcon />}
        {!iconOnly && <span>{visibleLabel}</span>}
      </button>
      <span
        className={`share-link-tip${iconOnly ? ' share-link-tip-bubble' : ' visually-hidden'}`}
        role="status"
        aria-live="polite"
      >
        {announcement}
      </span>
    </span>
  );
}
