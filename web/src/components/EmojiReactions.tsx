import { useState } from 'react';
import type { ReactionGroupDTO } from '../api/client';

const QUICK_EMOJIS = ['👍', '❤️', '🎉', '🔥', '😂', '🛒', '🍣', '📦'];

interface EmojiReactionsProps {
  reactions: ReactionGroupDTO[];
  onToggle: (emoji: string, currentlyReacted: boolean) => void;
  compact?: boolean;
  allowAdd?: boolean;
}

export function EmojiReactions({
  reactions,
  onToggle,
  compact = false,
  allowAdd = false,
}: EmojiReactionsProps) {
  const [pickerOpen, setPickerOpen] = useState(false);
  const [customEmoji, setCustomEmoji] = useState('');

  const handleAddCustom = () => {
    const trimmed = customEmoji.trim();
    if (!trimmed) {
      return;
    }
    const existing = reactions.find((r) => r.emoji === trimmed);
    onToggle(trimmed, Boolean(existing?.reacted_by_me));
    setCustomEmoji('');
    setPickerOpen(false);
  };

  return (
    <div
      className="reactions-bar"
      onClick={(e) => {
        if (compact) {
          e.stopPropagation();
        }
      }}
    >
      {reactions.map((r) => (
        <button
          key={r.emoji}
          type="button"
          className="reaction-pill"
          aria-pressed={r.reacted_by_me}
          title={`${r.emoji} by ${r.user_names.join(', ')}`}
          onClick={(e) => {
            e.stopPropagation();
            onToggle(r.emoji, r.reacted_by_me);
          }}
        >
          <span>{r.emoji}</span>
          <span className="tabular muted">{r.count}</span>
        </button>
      ))}
      {allowAdd && (
        <button
          type="button"
          className="reaction-pill reaction-add-btn"
          aria-expanded={pickerOpen}
          aria-label="Add emoji reaction"
          onClick={(e) => {
            e.stopPropagation();
            setPickerOpen((v) => !v);
          }}
        >
          + 😀
        </button>
      )}
      {allowAdd && pickerOpen && (
        <div
          className="emoji-popover-row"
          onClick={(e) => e.stopPropagation()}
        >
          {QUICK_EMOJIS.map((em) => {
            const existing = reactions.find((r) => r.emoji === em);
            return (
              <button
                key={em}
                type="button"
                className="reaction-pill"
                aria-pressed={Boolean(existing?.reacted_by_me)}
                onClick={() => {
                  onToggle(em, Boolean(existing?.reacted_by_me));
                  setPickerOpen(false);
                }}
              >
                {em}
              </button>
            );
          })}
          <input
            type="text"
            className="input input-compact emoji-input"
            aria-label="Custom emoji"
            placeholder="Any…"
            value={customEmoji}
            maxLength={16}
            onChange={(e) => setCustomEmoji(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === 'Enter') {
                e.preventDefault();
                handleAddCustom();
              }
            }}
          />
          <button
            type="button"
            className="btn btn-sm"
            onClick={handleAddCustom}
            disabled={!customEmoji.trim()}
          >
            Add
          </button>
        </div>
      )}
    </div>
  );
}
