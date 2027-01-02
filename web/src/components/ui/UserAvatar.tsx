import { memo, useEffect, useState } from 'react';
import {
  deterministicAvatarColor,
  safeGooglePhotoUrl,
  safeLocalAvatarPhotoUrl,
  sanitizeAvatarColor,
  userInitials,
} from '../../lib/avatars';

export type AvatarSubject = {
  id: string;
  name: string;
  avatar_emoji?: string | null;
  avatar_color?: string | null;
  avatar_photo_url?: string | null;
  avatar_url?: string | null;
};

export type AvatarSize = 'sm' | 'md' | 'lg';

/**
 * Renders a circular user avatar with strict priority:
 * 1. Custom uploaded photo (`avatar_photo_url`, with onError fallback)
 * 2. Custom emoji (`avatar_emoji`) on allowlisted background color
 * 3. Google OAuth HTTPS photo (`avatar_url`, referrerPolicy="no-referrer", onError fallback)
 * 4. Deterministic initials on allowlisted tint
 *
 * When rendered inline beside a user's visible name, leave `decorative` true (default)
 * so assistive tech does not announce the name twice. When standalone, pass `decorative={false}`.
 */
export const UserAvatar = memo(function UserAvatar({
  user,
  size = 'md',
  decorative = true,
  className = '',
}: {
  user: AvatarSubject;
  size?: AvatarSize;
  decorative?: boolean;
  className?: string;
}) {
  const localPhoto = safeLocalAvatarPhotoUrl(user.avatar_photo_url);
  const googlePhoto = safeGooglePhotoUrl(user.avatar_url);
  const emoji = (user.avatar_emoji ?? '').trim();

  const [failedLocalUrl, setFailedLocalUrl] = useState<string | null>(null);
  const [failedGoogleUrl, setFailedGoogleUrl] = useState<string | null>(null);

  useEffect(() => {
    setFailedLocalUrl(null);
  }, [localPhoto]);

  useEffect(() => {
    setFailedGoogleUrl(null);
  }, [googlePhoto]);

  const showLocalPhoto = localPhoto !== null && failedLocalUrl !== localPhoto;
  const showEmoji = !showLocalPhoto && emoji !== '';
  const showGooglePhoto =
    !showLocalPhoto && !showEmoji && googlePhoto !== null && failedGoogleUrl !== googlePhoto;

  const allowedColor = sanitizeAvatarColor(user.avatar_color);
  const bgColor = allowedColor ?? deterministicAvatarColor(user.id || user.name);
  const colorClass = `user-avatar-bg-${bgColor.slice(1)}`;
  const classes = `user-avatar user-avatar-${size} ${showLocalPhoto || showGooglePhoto ? 'user-avatar-photo' : colorClass}${className ? ` ${className}` : ''}`;

  const decorativeA11y = decorative ? { 'aria-hidden': true as const } : {};
  const nonPhotoA11y = decorative
    ? { 'aria-hidden': true as const }
    : { role: 'img' as const, 'aria-label': user.name || 'User avatar' };

  if (showLocalPhoto) {
    return (
      <span className={classes} {...decorativeA11y}>
        <img
          src={localPhoto}
          alt={decorative ? '' : user.name || 'User avatar'}
          className="user-avatar-img"
          decoding="async"
          onError={() => setFailedLocalUrl(localPhoto)}
        />
      </span>
    );
  }

  if (showEmoji) {
    return (
      <span className={classes} {...nonPhotoA11y}>
        <span className="user-avatar-emoji">{emoji}</span>
      </span>
    );
  }

  if (showGooglePhoto) {
    return (
      <span className={classes} {...decorativeA11y}>
        <img
          src={googlePhoto}
          alt={decorative ? '' : user.name || 'User avatar'}
          className="user-avatar-img"
          referrerPolicy="no-referrer"
          decoding="async"
          onError={() => setFailedGoogleUrl(googlePhoto)}
        />
      </span>
    );
  }

  return (
    <span className={classes} {...nonPhotoA11y}>
      <span className="user-avatar-initials">{userInitials(user.name)}</span>
    </span>
  );
});
