declare const __APP_COMMIT__: string | undefined;
declare const __APP_VERSION__: string | undefined;

export interface AppBuildInfo {
  version: string;
  commit: string;
  label: string;
}

const HEX_RE = /^[0-9a-f]+$/i;

function sanitizeValue(raw: string): string {
  const trimmed = raw.trim();
  if (!trimmed) {
    return '';
  }
  let out = '';
  for (let i = 0; i < trimmed.length; i += 1) {
    const code = trimmed.charCodeAt(i);
    if (code > 0x20 && code < 0x7f) {
      out += trimmed[i] ?? '';
    }
  }
  return out;
}

/**
 * Normalizes a Git commit SHA for display: trims whitespace/control characters,
 * lowercases hex SHAs, shortens 8+ char hex SHAs to 7 chars, and preserves `-dirty`.
 */
export function normalizeBuildCommit(raw: string): string {
  const cleaned = sanitizeValue(raw);
  if (!cleaned) {
    return '';
  }
  const isDirty = cleaned.endsWith('-dirty');
  const suffix = isDirty ? '-dirty' : '';
  const base = isDirty ? cleaned.slice(0, -'-dirty'.length) : cleaned;
  if (!base) {
    return '';
  }
  if (HEX_RE.test(base)) {
    const lower = base.toLowerCase();
    return `${lower.length >= 8 ? lower.slice(0, 7) : lower}${suffix}`;
  }
  return `${base}${suffix}`;
}

/**
 * Formats optional version tag and short commit ID matching Go's `buildinfo.Info.Label()`.
 */
export function formatBuildLabel(version: string, commit: string): string {
  const v = sanitizeValue(version);
  const c = normalizeBuildCommit(commit);
  if (v && c && v !== c) {
    return `${v} (${c})`;
  }
  return v || c || 'dev';
}

/**
 * Returns build metadata injected by Vite `define` (`__APP_VERSION__`, `__APP_COMMIT__`),
 * safely falling back to empty/`dev` in non-Vite runtimes such as Node unit tests.
 */
export function getAppBuildInfo(): AppBuildInfo {
  const rawVersion = typeof __APP_VERSION__ === 'string' ? __APP_VERSION__ : '';
  const rawCommit = typeof __APP_COMMIT__ === 'string' ? __APP_COMMIT__ : '';
  const version = sanitizeValue(rawVersion);
  const commit = normalizeBuildCommit(rawCommit);
  return {
    version,
    commit,
    label: formatBuildLabel(version, commit),
  };
}
