import { useRef, useState } from 'react';
import type { ActivityLogDTO } from '../api/client';
import { formatEventDate } from '../lib/dates';

interface ActivityViewProps {
  activities: ActivityLogDTO[];
  loading: boolean;
  error: string;
  onRestore: (activity: ActivityLogDTO) => Promise<void>;
  onOpenExpense: (expenseId: string) => void;
}

function actionBadgeClass(action: string): string {
  switch (action) {
    case 'deleted':
    case 'refund_deleted':
      return 'badge-danger';
    case 'settled':
    case 'refund_confirmed':
    case 'refund_restored':
    case 'restored':
      return 'badge-ok';
    case 'edited':
    case 'refund_created':
    case 'refund_updated':
      return 'badge-warn';
    default:
      return '';
  }
}

export function ActivityView({
  activities,
  loading,
  error,
  onRestore,
  onOpenExpense,
}: ActivityViewProps) {
  const [restoringIds, setRestoringIds] = useState<Set<string>>(() => new Set());
  const restoringIdsRef = useRef<Set<string>>(new Set());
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

  const handleRestoreClick = async (activity: ActivityLogDTO) => {
    if (restoringIdsRef.current.has(activity.id)) {
      return;
    }
    restoringIdsRef.current.add(activity.id);
    setRestoringIds(new Set(restoringIdsRef.current));
    setRestoreError('');
    try {
      await onRestore(activity);
    } catch (err) {
      setRestoreError(
        err instanceof Error ? err.message : 'Failed to restore item.',
      );
    } finally {
      restoringIdsRef.current.delete(activity.id);
      setRestoringIds(new Set(restoringIdsRef.current));
    }
  };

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
        const badgeClass = actionBadgeClass(a.action);
        const isRestoring = restoringIds.has(a.id);
        return (
          <article key={a.id} className="activity-row">
            <div className="activity-main">
              <div className="flex-wrap">
                <span className={`badge ${badgeClass}`}>
                  {a.action.replaceAll('_', ' ')}
                </span>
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
                  disabled={isRestoring}
                  onClick={() => void handleRestoreClick(a)}
                >
                  {isRestoring ? 'Restoring…' : 'Undo'}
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
