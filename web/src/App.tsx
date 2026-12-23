import { useCallback, useEffect, useState } from 'react';
import type { components } from './api/schema';

type HealthResponse = components['schemas']['HealthResponse'];

type ConnectionState =
  | { kind: 'loading' }
  | { kind: 'connected'; data: HealthResponse }
  | { kind: 'offline'; reason: string };

export function App() {
  const [state, setState] = useState<ConnectionState>({ kind: 'loading' });
  const [checkCount, setCheckCount] = useState(0);

  const checkHealth = useCallback(async (signal?: AbortSignal) => {
    setState({ kind: 'loading' });
    try {
      const response = await fetch('/api/health', {
        headers: { Accept: 'application/json' },
        signal,
      });

      if (!response.ok) {
        throw new Error(`API responded with HTTP ${response.status}`);
      }

      const payload: unknown = await response.json();
      if (!isHealthResponse(payload)) {
        throw new Error('Unexpected response format from /api/health');
      }

      if (signal?.aborted) {
        return;
      }
      setState({ kind: 'connected', data: payload });
    } catch (err) {
      if (signal?.aborted) {
        return;
      }
      const message =
        err instanceof Error ? err.message : 'Unable to reach backend server';
      setState({ kind: 'offline', reason: message });
    }
  }, []);

  useEffect(() => {
    const controller = new AbortController();
    void checkHealth(controller.signal);
    return () => controller.abort();
  }, [checkHealth, checkCount]);

  return (
    <main className="app-shell">
      <article className="hero-card">
        <header className="brand-header">
          <img
            className="brand-mark"
            src="/icon.svg"
            alt=""
            width={40}
            height={40}
          />
          <div>
            <h1>SplitLedger</h1>
            <p className="subtitle">
              Couple-first shared expense ledger with per-user settlement lines,
              linked refunds, and receipt scanning.
            </p>
          </div>
        </header>

        <section
          className="status-panel"
          aria-labelledby="backend-status-heading"
          aria-live="polite"
        >
          <div className="status-header">
            <h2 id="backend-status-heading">Backend Connection</h2>
            <span className="status-badge" data-state={state.kind}>
              <StatusIcon kind={state.kind} />
              <span>{statusLabel(state.kind)}</span>
            </span>
          </div>

          {state.kind === 'loading' && (
            <p className="status-message">
              Checking Go API health at <code>/api/health</code>…
            </p>
          )}

          {state.kind === 'connected' && (
            <>
              <p className="status-message">{state.data.message}</p>
              <dl className="meta-list">
                <div className="meta-item">
                  <dt>Service</dt>
                  <dd>{state.data.service}</dd>
                </div>
                <div className="meta-item">
                  <dt>Status</dt>
                  <dd>{state.data.status}</dd>
                </div>
              </dl>
            </>
          )}

          {state.kind === 'offline' && (
            <p className="status-message">
              Running in offline preview mode — backend API is currently
              unreachable ({state.reason}).
            </p>
          )}
        </section>

        <div className="actions">
          <button
            type="button"
            className="refresh-button"
            disabled={state.kind === 'loading'}
            onClick={() => setCheckCount((count) => count + 1)}
          >
            {state.kind === 'loading' ? 'Checking…' : 'Check API Health'}
          </button>
        </div>
      </article>
    </main>
  );
}

function statusLabel(kind: ConnectionState['kind']): string {
  switch (kind) {
    case 'loading':
      return 'Checking';
    case 'connected':
      return 'Connected';
    case 'offline':
      return 'Offline';
  }
}

function StatusIcon({ kind }: { kind: ConnectionState['kind'] }) {
  if (kind === 'connected') {
    return (
      <svg
        width="14"
        height="14"
        viewBox="0 0 16 16"
        fill="none"
        aria-hidden="true"
      >
        <path
          d="M3.5 8.5L6.5 11.5L12.5 4.5"
          stroke="currentColor"
          strokeWidth="2"
          strokeLinecap="round"
          strokeLinejoin="round"
        />
      </svg>
    );
  }
  if (kind === 'offline') {
    return (
      <svg
        width="14"
        height="14"
        viewBox="0 0 16 16"
        fill="none"
        aria-hidden="true"
      >
        <path
          d="M8 4.5V8.5M8 11.5H8.01"
          stroke="currentColor"
          strokeWidth="2"
          strokeLinecap="round"
        />
      </svg>
    );
  }
  return (
    <svg
      width="14"
      height="14"
      viewBox="0 0 16 16"
      fill="none"
      aria-hidden="true"
    >
      <circle
        cx="8"
        cy="8"
        r="5.5"
        stroke="currentColor"
        strokeWidth="2"
        strokeDasharray="20 12"
      />
    </svg>
  );
}

function isHealthResponse(value: unknown): value is HealthResponse {
  if (typeof value !== 'object' || value === null) {
    return false;
  }
  const record = value as Record<string, unknown>;
  return (
    typeof record.status === 'string' &&
    typeof record.service === 'string' &&
    typeof record.message === 'string'
  );
}
