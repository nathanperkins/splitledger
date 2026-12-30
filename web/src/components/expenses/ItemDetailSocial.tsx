import { type FormEvent } from 'react';
import { type ExpenseDetailDTO, type GroupMemberDTO } from '../../api/client';
import { formatEventDateTime } from '../../lib/dates';
import { buildExpenseDiffLines } from '../../lib/expenseDiff';
import { type SupportedCurrency } from '../../lib/money';
import { EmojiReactions } from '../ui/EmojiReactions';
import { UserAvatar } from '../ui/UserAvatar';

interface ItemDetailSocialProps {
  detail: ExpenseDetailDTO;
  members: GroupMemberDTO[];
  memberNameById: Record<string, string>;
  groupCurrency: SupportedCurrency;
  currentUserName: string;
  offline: boolean;
  commentText: string;
  onCommentTextChange: (v: string) => void;
  postingComment: boolean;
  onPostComment: (e: FormEvent) => void;
  onToggleReaction: (
    entityType: 'expense' | 'comment',
    entityId: string,
    emoji: string,
    currentlyReacted: boolean,
  ) => void;
}

export function ItemDetailSocial({
  detail,
  members,
  memberNameById,
  groupCurrency,
  currentUserName,
  offline,
  commentText,
  onCommentTextChange,
  postingComment,
  onPostComment,
  onToggleReaction,
}: ItemDetailSocialProps) {
  return (
    <>
      <div className="flex-wrap">
        <span className="hint" style={{ fontWeight: 650 }}>
          Reactions:
        </span>
        <EmojiReactions
          reactions={detail.reactions}
          allowAdd
          disabled={offline}
          onToggle={(emoji, reacted) =>
            onToggleReaction('expense', detail.id, emoji, reacted)
          }
        />
      </div>

      {/* Comment composer directly above Complete Item History */}
      <form className="comment-composer" onSubmit={onPostComment}>
        <label htmlFor="detail-comment-input" className="visually-hidden">
          Write a comment
        </label>
        <input
          id="detail-comment-input"
          type="text"
          className="input"
          placeholder={`Write a comment as ${currentUserName}…`}
          value={commentText}
          maxLength={2000}
          aria-invalid="false"
          onChange={(e) => onCommentTextChange(e.target.value)}
        />
        <button
          type="submit"
          className="btn btn-primary"
          disabled={offline || postingComment || !commentText.trim()}
          title={offline ? 'Requires an internet connection' : undefined}
        >
          {postingComment ? 'Posting…' : 'Post'}
        </button>
      </form>
      {offline && (
        <p className="hint" role="status" style={{ margin: '-0.5rem 0 0' }}>
          Offline — reconnect to post your comment.
        </p>
      )}

      <section className="stack-sm" aria-labelledby="item-history-heading">
        <h3 id="item-history-heading" className="history-heading">
          Complete Item History
        </h3>
        <ol className="history-list">
          {detail.history.map((h) => {
            const matchingComment =
              h.event === 'comment'
                ? detail.comments.find(
                    (c) =>
                      c.id === h.id ||
                      (c.body === h.detail && c.created_at === h.created_at),
                  )
                : undefined;
            const toneClass =
              h.event === 'settled' ||
              h.event === 'refund_confirmed' ||
              h.event === 'refund_restored' ||
              h.event === 'refund_converted'
                ? 'tone-pos'
                : h.event === 'edited' ||
                    h.event === 'refund_created' ||
                    h.event === 'refund_updated'
                  ? 'tone-warn'
                  : h.event === 'deleted' || h.event === 'refund_deleted'
                    ? 'tone-neg'
                    : '';
            const cpSuffix =
              h.checkpoint_label && !h.summary.includes(h.checkpoint_label)
                ? ` (${h.checkpoint_label})`
                : '';
            const heading =
              h.event === 'comment'
                ? `Comment by ${h.actor_name || 'Member'}`
                : `${h.summary}${cpSuffix}`;
            const editDiffLines =
              h.event === 'edited'
                ? buildExpenseDiffLines(h.before_json, h.after_json, {
                    members: memberNameById,
                    groupCurrency,
                    headline: h.summary,
                  })
                : [];
            const isRedundantEditDetail =
              editDiffLines.length > 0 &&
              (h.detail === 'Updated metadata' ||
                (/^Edited from .+ to .+$/.test(h.detail) && !h.detail.includes('adjustment')));
            const showDetail =
              Boolean(h.detail) &&
              !isRedundantEditDetail &&
              (h.event === 'comment' || h.detail !== h.summary);
            return (
              <li key={`${h.event}-${h.id}`} className="history-item">
                <div className={`history-item-head ${toneClass}`}>
                  <span className="avatar-inline-meta">
                    <UserAvatar
                      size="sm"
                      user={
                        members.find((m) => m.id === h.actor_user_id) ?? {
                          id: h.actor_user_id || h.actor_name || 'member',
                          name: h.actor_name || 'Member',
                        }
                      }
                    />
                    <span>
                      <time dateTime={h.created_at}>
                        {formatEventDateTime(h.created_at)}
                      </time>{' '}
                      · {heading}
                    </span>
                  </span>
                </div>
                {editDiffLines.length > 0 && (
                  <ul className="edit-diff-list">
                    {editDiffLines.map((line) => {
                      const showPrefix = line.text.startsWith(`${line.label}: `);
                      return (
                        <li
                          key={line.key}
                          className={`edit-diff-item${line.financial ? ' edit-diff-item-financial' : ''}`}
                        >
                          {showPrefix ? (
                            <>
                              <span className="edit-diff-label">{line.label}:</span>{' '}
                              <span>{line.value}</span>
                            </>
                          ) : (
                            <span>{line.text}</span>
                          )}
                        </li>
                      );
                    })}
                  </ul>
                )}
                {showDetail && (
                  <div className="history-item-detail">{h.detail}</div>
                )}
                {matchingComment && (
                  <div style={{ marginTop: '0.25rem' }}>
                    <EmojiReactions
                      reactions={matchingComment.reactions}
                      allowAdd
                      disabled={offline}
                      onToggle={(emoji, reacted) =>
                        onToggleReaction(
                          'comment',
                          matchingComment.id,
                          emoji,
                          reacted,
                        )
                      }
                    />
                  </div>
                )}
              </li>
            );
          })}
        </ol>
      </section>
    </>
  );
}
