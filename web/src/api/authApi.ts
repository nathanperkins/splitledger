import { readApiError, request, safeFetch } from './http.ts';
import type { components } from './schema';
import type {
  MaintenanceStatusDTO,
  MarkNotificationsReadDTO,
  OAuthAppDTO,
  PushConfigDTO,
  PushSubscriptionDTO,
  PushTestResultDTO,
  SubscribePushInput,
  UnreadNotificationsDTO,
  UserDTO,
} from './types.ts';

export const authApi = {
  getSession: (signal?: AbortSignal) =>
    request<components['schemas']['AuthSessionOutputBody']>('/api/auth/session', {
      signal,
    }),

  getMe: (signal?: AbortSignal) => request<UserDTO>('/api/auth/me', { signal }),

  updateMe: (body: {
    name?: string;
    venmo_handle?: string;
    avatar_emoji?: string;
    avatar_color?: string;
    clear_avatar_photo?: boolean;
  }) => request<UserDTO>('/api/auth/me', { method: 'PATCH', body }),

  uploadAvatar: async (file: File, signal?: AbortSignal): Promise<UserDTO> => {
    const formData = new FormData();
    formData.append('file', file);
    const res = await safeFetch('/api/auth/me/avatar', {
      method: 'POST',
      body: formData,
      credentials: 'same-origin',
      cache: 'no-store',
      signal,
    });
    if (!res.ok) {
      throw await readApiError(res, `Profile photo upload failed (HTTP ${res.status})`);
    }
    return (await res.json()) as UserDTO;
  },

  listDevUsers: async (signal?: AbortSignal) => {
    const res = await request<{ users: UserDTO[] | null }>('/api/auth/dev-users', {
      signal,
    });
    return { users: res.users ?? [] };
  },

  devSwitch: (userId: string) =>
    request<UserDTO>('/api/auth/dev-switch', {
      method: 'POST',
      body: { user_id: userId },
    }),

  logout: () => request<{ ok: boolean }>('/api/auth/logout', { method: 'POST' }),

  listOAuthApps: async (signal?: AbortSignal) => {
    const res = await request<{ apps: OAuthAppDTO[] | null }>('/api/auth/oauth-apps', {
      signal,
    });
    return { apps: res.apps ?? [] };
  },

  revokeOAuthApp: (grantId: string) =>
    request<{ ok: boolean }>(`/api/auth/oauth-apps/${encodeURIComponent(grantId)}`, {
      method: 'DELETE',
    }),

  getMaintenanceStatus: (signal?: AbortSignal) =>
    request<MaintenanceStatusDTO>('/api/maintenance', { signal }),

  updateMaintenanceStatus: (body: {
    enabled?: boolean;
    message?: string;
    expected_duration_minutes?: number;
  }) =>
    request<MaintenanceStatusDTO>('/api/admin/maintenance', {
      method: 'PUT',
      body,
    }),

  getPushConfig: (signal?: AbortSignal) => request<PushConfigDTO>('/api/push/config', { signal }),

  subscribePush: (body: SubscribePushInput) =>
    request<PushSubscriptionDTO>('/api/push/subscribe', {
      method: 'POST',
      body,
    }),

  unsubscribePush: (endpoint: string) => {
    const body: components['schemas']['UnsubscribePushInputBody'] = { endpoint };
    return request<components['schemas']['OkOutputBody']>('/api/push/subscribe', {
      method: 'DELETE',
      body,
    });
  },

  testPush: () =>
    request<PushTestResultDTO>('/api/push/test', {
      method: 'POST',
    }),

  getUnreadNotifications: async (signal?: AbortSignal): Promise<UnreadNotificationsDTO> => {
    const res = await request<UnreadNotificationsDTO>('/api/notifications/unread', { signal });
    return {
      total_unread: res.total_unread ?? 0,
      by_group: res.by_group ?? {},
      ...(res.seen_at ? { seen_at: res.seen_at } : {}),
    };
  },

  markNotificationsRead: async (): Promise<MarkNotificationsReadDTO> => {
    const res = await request<MarkNotificationsReadDTO>('/api/notifications/read', {
      method: 'POST',
    });
    return {
      total_unread: res.total_unread ?? 0,
      by_group: res.by_group ?? {},
      cleared_total: res.cleared_total ?? 0,
      cleared_by_group: res.cleared_by_group ?? {},
      seen_at: res.seen_at ?? '',
    };
  },
};
