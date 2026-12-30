export const AVATAR_COLOR_PRESETS = [
  { hex: '#0f766e', label: 'Teal' },
  { hex: '#1d4ed8', label: 'Blue' },
  { hex: '#b45309', label: 'Amber' },
  { hex: '#be123c', label: 'Rose' },
  { hex: '#15803d', label: 'Green' },
  { hex: '#4338ca', label: 'Indigo' },
  { hex: '#0e7490', label: 'Cyan' },
  { hex: '#a16207', label: 'Ochre' },
] as const;

export const ALLOWED_AVATAR_COLOR_SET: ReadonlySet<string> = new Set(
  AVATAR_COLOR_PRESETS.map((c) => c.hex),
);

export const AVATAR_EMOJI_PRESETS = [
  '🦊',
  '🦦',
  '🐻',
  '🐱',
  '🐶',
  '🐼',
  '🦉',
  '🐸',
  '🐙',
  '🌻',
  '☕',
  '🧭',
] as const;

export const MAX_AVATAR_UPLOAD_BYTES = 2 * 1024 * 1024; // 2 MiB
export const ALLOWED_AVATAR_MIME_TYPES = new Set(['image/jpeg', 'image/png', 'image/webp']);

export function sanitizeAvatarColor(raw?: string | null): string | null {
  if (!raw) {
    return null;
  }
  const normalized = raw.trim().toLowerCase();
  return ALLOWED_AVATAR_COLOR_SET.has(normalized) ? normalized : null;
}

export function deterministicAvatarColor(seed: string): string {
  let hash = 0;
  for (let i = 0; i < seed.length; i += 1) {
    hash = (hash * 31 + seed.charCodeAt(i)) >>> 0;
  }
  const preset = AVATAR_COLOR_PRESETS[hash % AVATAR_COLOR_PRESETS.length];
  return preset ? preset.hex : '#0f766e';
}

export function safeGooglePhotoUrl(raw?: string | null): string | null {
  if (!raw) {
    return null;
  }
  const trimmed = raw.trim();
  if (!trimmed) {
    return null;
  }
  try {
    const parsed = new URL(trimmed);
    if (parsed.protocol !== 'https:' || !parsed.hostname || parsed.username || parsed.password) {
      return null;
    }
    return parsed.href;
  } catch {
    return null;
  }
}

export function safeLocalAvatarPhotoUrl(raw?: string | null): string | null {
  if (!raw) {
    return null;
  }
  const trimmed = raw.trim();
  if (!trimmed.startsWith('/api/users/')) {
    return null;
  }
  return trimmed;
}

export function userInitials(name: string): string {
  const parts = name.trim().split(/\s+/).filter(Boolean);
  const firstPart = parts[0];
  if (!firstPart) {
    return '?';
  }
  if (parts.length === 1) {
    return Array.from(firstPart).slice(0, 2).join('').toUpperCase();
  }
  const first = Array.from(firstPart)[0] ?? '';
  const last = Array.from(parts[parts.length - 1] ?? firstPart)[0] ?? '';
  return (first + last).toUpperCase();
}
