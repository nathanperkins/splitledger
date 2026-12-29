import type { ErrorModel, MaintenanceState } from './types.ts';

type MaintenanceListener = (state: MaintenanceState) => void;
const maintenanceListeners = new Set<MaintenanceListener>();

export function onMaintenanceBlocked(listener: MaintenanceListener): () => void {
  maintenanceListeners.add(listener);
  return () => {
    maintenanceListeners.delete(listener);
  };
}

function notifyMaintenanceBlocked(state: MaintenanceState): void {
  for (const listener of maintenanceListeners) {
    listener(state);
  }
}

type UnauthorizedListener = () => void;
const unauthorizedListeners = new Set<UnauthorizedListener>();

export function onUnauthorized(listener: UnauthorizedListener): () => void {
  unauthorizedListeners.add(listener);
  return () => {
    unauthorizedListeners.delete(listener);
  };
}

function notifyUnauthorized(): void {
  for (const listener of unauthorizedListeners) {
    listener();
  }
}

export class ApiError extends Error {
  readonly status: number;
  readonly details: string[];
  readonly code?: string;
  readonly allowGeminiRetry?: boolean;
  readonly maintenance?: MaintenanceState;

  constructor(
    status: number,
    message: string,
    details: string[] = [],
    meta: { code?: string; allowGeminiRetry?: boolean; maintenance?: MaintenanceState } = {},
  ) {
    super(message);
    this.name = 'ApiError';
    this.status = status;
    this.details = details;
    this.code = meta.code;
    this.allowGeminiRetry = meta.allowGeminiRetry;
    this.maintenance = meta.maintenance;
  }
}

export async function safeFetch(input: RequestInfo | URL, init?: RequestInit): Promise<Response> {
  try {
    return await fetch(input, init);
  } catch (err) {
    if (
      (err instanceof DOMException && err.name === 'AbortError') ||
      (err instanceof Error && err.name === 'AbortError') ||
      init?.signal?.aborted
    ) {
      throw err;
    }
    throw new TypeError(
      typeof navigator !== 'undefined' && navigator.onLine === false
        ? "You're offline — reconnect to continue."
        : 'Network error — check your connection and try again.',
    );
  }
}

export async function request<T>(
  path: string,
  options: {
    method?: string;
    body?: unknown;
    headers?: Record<string, string>;
    signal?: AbortSignal;
  } = {},
): Promise<T> {
  const headers: Record<string, string> = {
    Accept: 'application/json',
    ...options.headers,
  };
  let body: string | undefined;
  if (options.body !== undefined) {
    headers['Content-Type'] = 'application/json';
    body = JSON.stringify(options.body);
  }

  const res = await safeFetch(path, {
    method: options.method ?? 'GET',
    headers,
    body,
    credentials: 'same-origin',
    cache: 'no-store',
    signal: options.signal,
  });

  if (!res.ok) {
    throw await readApiError(res, `Request failed (HTTP ${res.status})`);
  }

  if (res.status === 204) {
    return undefined as T;
  }
  return (await res.json()) as T;
}

export async function readApiError(res: Response, fallback: string): Promise<ApiError> {
  if (res.status === 401) {
    notifyUnauthorized();
  }
  let message = fallback;
  const details: string[] = [];
  let code: string | undefined;
  let allowGeminiRetry: boolean | undefined;
  let maintenance: MaintenanceState | undefined;
  const contentType = (res.headers.get('content-type') ?? '').toLowerCase();
  if (contentType.includes('json')) {
    try {
      const parsed = (await res.json()) as Partial<ErrorModel> & {
        error?: unknown;
        message?: unknown;
        code?: unknown;
        allow_gemini_retry?: unknown;
        maintenance?: unknown;
      };
      if (typeof parsed.code === 'string' && parsed.code.trim()) {
        code = parsed.code.trim();
      }
      if (parsed.allow_gemini_retry === true) {
        allowGeminiRetry = true;
      }
      if (
        res.status === 503 &&
        parsed.maintenance &&
        typeof parsed.maintenance === 'object'
      ) {
        const m = parsed.maintenance as Record<string, unknown>;
        if (m.enabled === true) {
          maintenance = {
            enabled: true,
            message: typeof m.message === 'string' ? m.message : '',
            started_at: typeof m.started_at === 'string' ? m.started_at : null,
            expected_duration_minutes:
              typeof m.expected_duration_minutes === 'number'
                ? m.expected_duration_minutes
                : null,
            eta: typeof m.eta === 'string' ? m.eta : null,
            updated_at: typeof m.updated_at === 'string' ? m.updated_at : undefined,
          };
        }
      }
      if (typeof parsed.detail === 'string' && parsed.detail.trim()) {
        message = parsed.detail.trim();
      } else if (typeof parsed.title === 'string' && parsed.title.trim()) {
        message = parsed.title.trim();
      } else if (typeof parsed.error === 'string' && parsed.error.trim()) {
        message = parsed.error.trim();
      } else if (typeof parsed.message === 'string' && parsed.message.trim()) {
        message = parsed.message.trim();
      }
      if (Array.isArray(parsed.errors)) {
        for (const e of parsed.errors) {
          if (typeof e?.message === 'string' && e.message) {
            const loc = typeof e.location === 'string' && e.location ? `${e.location}: ` : '';
            details.push(`${loc}${e.message}`);
          }
        }
        if (details.length > 0 && !(typeof parsed.detail === 'string' && parsed.detail.trim())) {
          message = details[0];
        }
      }
    } catch {
      // Keep HTTP fallback message
    }
  } else if (contentType.startsWith('text/plain')) {
    try {
      const text = (await res.text()).trim();
      if (text) {
        message = text.length > 200 ? `${text.slice(0, 200)}…` : text;
      }
    } catch {
      // Keep HTTP fallback message
    }
  }
  if (maintenance) {
    notifyMaintenanceBlocked(maintenance);
  }
  return new ApiError(res.status, message, details, { code, allowGeminiRetry, maintenance });
}

export async function fetchAndDownload(
  url: string,
  fallbackName: string,
): Promise<{ filename: string }> {
  const res = await safeFetch(url, {
    method: 'GET',
    credentials: 'same-origin',
    cache: 'no-store',
  });
  if (!res.ok) {
    throw await readApiError(res, `Export failed (HTTP ${res.status})`);
  }

  const filename = parseContentDispositionFilename(
    res.headers.get('content-disposition'),
    fallbackName,
  );

  const blob = await res.blob();
  const blobUrl = URL.createObjectURL(blob);
  let anchor: HTMLAnchorElement | null = null;
  try {
    anchor = document.createElement('a');
    anchor.href = blobUrl;
    anchor.download = filename;
    anchor.rel = 'noopener';
    anchor.style.display = 'none';
    document.body.append(anchor);
    anchor.click();
  } catch (err) {
    URL.revokeObjectURL(blobUrl);
    throw err;
  } finally {
    anchor?.remove();
  }
  window.setTimeout(() => URL.revokeObjectURL(blobUrl), 1000);
  return { filename };
}

function parseContentDispositionFilename(
  header: string | null,
  fallback: string,
): string {
  if (!header) {
    return fallback;
  }
  const match =
    /filename\s*=\s*"([^"]+)"/i.exec(header) ??
    /filename\s*=\s*([^;\s]+)/i.exec(header);
  if (!match?.[1]) {
    return fallback;
  }
  // Strip any path separators, quotes, or control characters for safety.
  const cleaned = match[1]
    .replace(/[/\\"\r\n\0]/g, '')
    .trim();
  return cleaned || fallback;
}
