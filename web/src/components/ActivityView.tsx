import { useState } from 'react';
import type { ActivityLogDTO } from '../api/client';
import { formatEventDate } from '../lib/dates';

interface ActivityViewProps {
  activities: ActivityLogDTO[];
  loading: boolean;
  error: string;
  onRestore: (expenseId: string) => Promise<void>;
  onOpenExpense: (expenseId: string) => void;
}

export function ActivityView({
  activities,
  loading,
  error,
  onRestore,
  onOpenExpense,
}: ActivityViewProps) {
  const [restoringId, setRestoringId] = useState<string | null>(null);
  const [restoreError, setRestoreError] = useState('');

  if (loading) {
    return (
      <section className="card">
        <p className="muted" style={{ margin: 0 }}>
          Loading activity log…
        </p>
      </section>
    );
  }

  if (error) {
    return (
      <div className="alert alert-danger" role="alert">
        {error}
      </div>
    );
  }

  if (activities.length === 0) {
    return (
      <div className="empty-cycle">
        No activity recorded yet in this group.
      </div>
    );
  }

  return (
    <section className="stack-sm" aria-label="Group activity log">
      <div className="section-label">
        <span>Recent Activity</span>
      </div>
      {restoreError && (
        <div className="alert alert-danger" role="alert">
          {restoreError}
        </div>
      )}
      {activities.map((a) => {
        const badgeClass =
          a.action === 'deleted'
            ? 'badge-danger'
            : a.action === 'settled'
              ? 'badge-ok'
              : a.action === 'edited'
                ? 'badge-warn'
                : 'badge';
        return (
          <article key={a.id} className="activity-row">
            <div className="activity-main">
              <div className="flex-wrap">
                <span className={`badge ${badgeClass}`}>{a.action}</span>
                <span className="activity-summary">{a.summary}</span>
              </div>
              <div className="activity-meta">
                {formatEventDate(a.created_at)} · by {a.actor_name || 'Member'}
              </div>
            </div>
            <div className="flex-wrap">
              {a.can_restore && (
                <button
                  type="button"
                  className="btn btn-primary btn-sm"
                  disabled={restoringId === a.entity_id}
                  onClick={async () => {
                    setRestoreError('');
                    setRestoringId(a.entity_id);
                    try {
                      await onRestore(a.entity_id);
                    } catch (err) {
                      setRestoreError(
                        err instanceof Error
                          ? err.message
                          : 'Failed to restore expense.',
                      );
                    } finally {
                      setRestoringId(null);
                    }
                  }}
                >
                  {restoringId === a.entity_id ? 'Restoring…' : 'Undo'}
                </button>
              )}
              {a.entity_type === 'expense' && (
                <button
                  type="button"
                  className="btn btn-sm"
                  onClick={() => onOpenExpense(a.entity_id)}
                >
                  View
                </button>
              )}
            </div>
          </article>
        );
      })}
    </section>
  );
}
