import { useId, useRef, useState } from 'react';
import type { ReactionGroupDTO } from '../../api/client';
import { EmojiPickerPopover } from './EmojiPicker';
import { normalizeEmojiKey } from './emojiPresets';

interface EmojiReactionsProps {
  reactions: ReactionGroupDTO[];
  onToggle: (emoji: string, currentlyReacted: boolean) => void;
  compact?: boolean;
  allowAdd?: boolean;
  disabled?: boolean;
}

export function EmojiReactions({
  reactions,
  onToggle,
  compact = false,
  allowAdd = false,
  disabled = false,
}: EmojiReactionsProps) {
  const [pickerOpen, setPickerOpen] = useState(false);
  const addBtnRef = useRef<HTMLButtonElement>(null);
  const popoverId = useId();

  const handleSelectEmoji = (emoji: string) => {
    if (disabled) {
      return;
    }
    const trimmed = emoji.trim();
    if (!trimmed) {
      return;
    }
    const key = normalizeEmojiKey(trimmed);
    const existing = reactions.find((r) => normalizeEmojiKey(r.emoji) === key);
    onToggle(existing ? existing.emoji : trimmed, Boolean(existing?.reacted_by_me));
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
          disabled={disabled}
          title={
            disabled
              ? 'Requires an internet connection'
              : `${r.emoji} by ${r.user_names.join(', ')}`
          }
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
        <>
          <button
            ref={addBtnRef}
            type="button"
            className="reaction-pill reaction-add-btn"
            aria-expanded={pickerOpen}
            aria-controls={pickerOpen ? popoverId : undefined}
            aria-label="Add emoji reaction"
            disabled={disabled}
            title={disabled ? 'Requires an internet connection' : undefined}
            onClick={(e) => {
              e.stopPropagation();
              setPickerOpen((v) => !v);
            }}
          >
            + 😀
          </button>
          <EmojiPickerPopover
            open={pickerOpen}
            mode="reaction"
            popoverId={popoverId}
            anchorRef={addBtnRef}
            reactedEmojis={reactions
              .filter((r) => r.reacted_by_me)
              .map((r) => r.emoji)}
            dialogLabel="Add emoji reaction"
            onSelect={handleSelectEmoji}
            onClose={() => setPickerOpen(false)}
          />
        </>
      )}
    </div>
  );
}
