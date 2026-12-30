import type { GroupMemberDTO } from '../api/client.ts';

function makeMember(id: string, name: string, email: string): GroupMemberDTO {
  return {
    id,
    name,
    email,
    role: 'member',
    is_stub: false,
    joined_at: '2026-01-01T00:00:00Z',
    avatar_url: '',
    avatar_color: '',
    avatar_emoji: '',
    avatar_photo_url: '',
    venmo_handle: '',
  };
}

export const MEMBERS: GroupMemberDTO[] = [
  makeMember('u1', 'Alex', 'alex@example.com'),
  makeMember('u2', 'Jordan', 'jordan@example.com'),
  makeMember('u3', 'Sam', 'sam@example.com'),
];
