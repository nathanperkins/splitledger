export const APP_UPDATE_CHECK_MIN_INTERVAL_MS = 60_000;
export const APP_UPDATE_POLL_INTERVAL_MS = 20 * 60_000;
export const APP_UPDATE_RELOAD_FALLBACK_MS = 4_000;

const HTML_COMMENT_RE = /<!--[\s\S]*?-->/g;
const SCRIPT_TAG_RE = /<script\b([^>]*)>/gi;
const TYPE_MODULE_RE = /(?:^|\s)type\s*=\s*(?:"module"|'module'|module(?:\s|$))/i;
const SRC_ATTR_RE = /(?:^|\s)src\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s>]+))/i;
const ASSET_SCRIPT_SRC_RE = /^\/assets\/[A-Za-z0-9._-]+(?:\/[A-Za-z0-9._-]+)*\.m?js$/;

function isValidAssetScriptSrc(src: string | null | undefined): src is string {
  if (typeof src !== 'string') {
    return false;
  }
  const trimmed = src.trim();
  if (!ASSET_SCRIPT_SRC_RE.test(trimmed)) {
    return false;
  }
  return !trimmed.split('/').includes('..');
}

/**
 * Selects the preferred production Vite module entry script path from candidate `src` values.
 * Ignores non-asset, dev server, external, and traversal paths; prefers `/assets/index-*`.
 */
export function pickPreferredEntryScriptSrc(
  candidates: ReadonlyArray<string | null | undefined>,
): string | null {
  let firstMatch: string | null = null;
  for (const rawSrc of candidates) {
    const trimmedSrc = typeof rawSrc === 'string' ? rawSrc.trim() : null;
    if (!isValidAssetScriptSrc(trimmedSrc)) {
      continue;
    }
    const lastSlash = trimmedSrc.lastIndexOf('/');
    const basename = lastSlash >= 0 ? trimmedSrc.slice(lastSlash + 1) : trimmedSrc;
    if (basename.startsWith('index-')) {
      return trimmedSrc;
    }
    if (firstMatch === null) {
      firstMatch = trimmedSrc;
    }
  }
  return firstMatch;
}

/**
 * Extracts the production Vite module entry script path under `/assets/` from HTML.
 * Ignores dev server scripts (e.g. `/@vite/client`, `/src/main.tsx`), HTML comments,
 * non-module scripts, and external or malformed URLs.
 */
export function extractEntryScriptSrc(html: string): string | null {
  if (!html) {
    return null;
  }
  const sanitized = html.replace(HTML_COMMENT_RE, '');
  const candidates: Array<string | null> = [];

  SCRIPT_TAG_RE.lastIndex = 0;
  let match: RegExpExecArray | null = SCRIPT_TAG_RE.exec(sanitized);
  while (match !== null) {
    const attrs = match[1] ?? '';
    if (TYPE_MODULE_RE.test(attrs)) {
      const srcMatch = SRC_ATTR_RE.exec(attrs);
      candidates.push(srcMatch?.[1] ?? srcMatch?.[2] ?? srcMatch?.[3] ?? null);
    }
    match = SCRIPT_TAG_RE.exec(sanitized);
  }

  return pickPreferredEntryScriptSrc(candidates);
}

export type BuildComparison = 'same' | 'newer' | 'unknown';

/**
 * Compares the current page entry script against fetched HTML:
 * - `'unknown'` when either side is missing or not a valid `/assets/*.m?js` path
 * - `'same'` when both match
 * - `'newer'` when both are valid and differ
 */
export function classifyBuildComparison(
  currentEntrySrc: string | null,
  fetchedHtml: string,
): BuildComparison {
  if (!isValidAssetScriptSrc(currentEntrySrc)) {
    return 'unknown';
  }
  const fetchedEntrySrc = extractEntryScriptSrc(fetchedHtml);
  if (!fetchedEntrySrc) {
    return 'unknown';
  }
  return fetchedEntrySrc === currentEntrySrc ? 'same' : 'newer';
}

/**
 * Returns true only when both the current page entry script and the fetched HTML
 * entry script are valid `/assets/*.js` (or `.mjs`) paths and differ.
 */
export function isNewerBuild(currentEntrySrc: string | null, fetchedHtml: string): boolean {
  return classifyBuildComparison(currentEntrySrc, fetchedHtml) === 'newer';
}
