import { readApiError, request, safeFetch } from './http.ts';
import type { ReceiptConfigDTO, ScanReceiptResponse } from './types.ts';

export const receiptsApi = {
  getReceiptConfig: (signal?: AbortSignal): Promise<ReceiptConfigDTO> =>
    request<ReceiptConfigDTO>('/api/receipts/config', { signal }),

  scanReceipt: async (
    groupId: string,
    files: File | File[],
    options?: { signal?: AbortSignal },
  ): Promise<ScanReceiptResponse> => {
    const formData = new FormData();
    const list = Array.isArray(files) ? files : [files];
    for (const f of list) {
      formData.append('file', f);
    }
    const res = await safeFetch(
      `/api/groups/${encodeURIComponent(groupId)}/receipts/scan`,
      {
        method: 'POST',
        body: formData,
        credentials: 'same-origin',
        cache: 'no-store',
        signal: options?.signal,
      },
    );
    if (!res.ok) {
      throw await readApiError(res, `Receipt scan failed (HTTP ${res.status})`);
    }
    const raw = (await res.json()) as ScanReceiptResponse;
    const safePreviewUrl =
      typeof raw.preview_url === 'string' && raw.preview_url.startsWith('/api/attachments/')
        ? raw.preview_url
        : '';
    return {
      ...raw,
      preview_url: safePreviewUrl,
      suggested_tags: raw.suggested_tags ?? [],
      items: raw.items ?? [],
      warnings: raw.warnings ?? [],
    };
  },
};
