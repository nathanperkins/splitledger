import { buildRoutePath, type AppRoute } from './router.ts';

/**
 * Builds an absolute canonical URL from an AppRoute or root-relative path.
 */
export function buildShareUrl(pathOrRoute: AppRoute | string, origin?: string): string {
  const path = typeof pathOrRoute === 'string' ? pathOrRoute : buildRoutePath(pathOrRoute);
  const resolvedOrigin = origin ?? (typeof window !== 'undefined' ? window.location.origin : '');
  if (!resolvedOrigin) {
    return path;
  }
  const base = resolvedOrigin.replace(/\/+$/, '');
  const normalizedPath = path.startsWith('/') ? path : `/${path}`;
  return `${base}${normalizedPath}`;
}

function legacyCopy(text: string): boolean {
  if (typeof document === 'undefined') {
    return false;
  }
  const previousFocus = document.activeElement as HTMLElement | null;
  const openDialogs = document.querySelectorAll?.('dialog[open]');
  const topOpenDialog =
    openDialogs && openDialogs.length > 0 ? openDialogs[openDialogs.length - 1] : null;
  const host = previousFocus?.closest?.('dialog') ?? topOpenDialog ?? document.body;
  const field = document.createElement('textarea');
  field.value = text;
  field.setAttribute('readonly', '');
  field.style.cssText = 'position:fixed;inset-block-start:0;opacity:0';
  host.append(field);
  field.select();
  try {
    return document.execCommand('copy');
  } catch {
    return false;
  } finally {
    field.remove();
    previousFocus?.focus?.({ preventScroll: true });
  }
}

/**
 * Copies text to the clipboard using the Async Clipboard API with a synchronous
 * execCommand fallback for insecure contexts or denied clipboard permissions.
 */
export async function copyTextToClipboard(text: string): Promise<boolean> {
  if (!text) {
    return false;
  }
  try {
    if (
      typeof navigator !== 'undefined' &&
      navigator.clipboard &&
      typeof window !== 'undefined' &&
      window.isSecureContext
    ) {
      await navigator.clipboard.writeText(text);
      return true;
    }
    return legacyCopy(text);
  } catch {
    return legacyCopy(text);
  }
}
