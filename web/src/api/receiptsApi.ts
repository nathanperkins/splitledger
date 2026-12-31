import { readApiError, request, safeFetch } from './http.ts';
import type {
  RawScanReceiptResponse,
  RawScanRefundReceiptResponse,
  ReceiptAttachmentDTO,
  ReceiptConfigDTO,
  ScanReceiptResponse,
  ScanRefundReceiptResponse,
} from './types.ts';

function sanitizePreviewUrl(raw: unknown): string {
  return typeof raw === 'string' && raw.startsWith('/api/attachments/') ? raw : '';
}

function sanitizeAttachments(
  raw: ReceiptAttachmentDTO[] | null | undefined,
): ReceiptAttachmentDTO[] {
  return (raw ?? []).map((att) => ({
    ...att,
    preview_url: sanitizePreviewUrl(att.preview_url),
  }));
}

function buildReceiptFormData(files: File | File[], allowGemini?: boolean): FormData {
  const formData = new FormData();
  const list = Array.isArray(files) ? files : [files];
  for (const f of list) {
    formData.append('file', f);
  }
  if (allowGemini === false) {
    formData.append('allow_gemini', 'false');
  }
  return formData;
}

export const receiptsApi = {
  getReceiptConfig: (signal?: AbortSignal): Promise<ReceiptConfigDTO> =>
    request<ReceiptConfigDTO>('/api/receipts/config', { signal }),

  scanReceipt: async (
    groupId: string,
    files: File | File[],
    options?: { signal?: AbortSignal; allowGemini?: boolean },
  ): Promise<ScanReceiptResponse> => {
    const res = await safeFetch(`/api/groups/${encodeURIComponent(groupId)}/receipts/scan`, {
      method: 'POST',
      body: buildReceiptFormData(files, options?.allowGemini),
      credentials: 'same-origin',
      cache: 'no-store',
      signal: options?.signal,
    });
    if (!res.ok) {
      throw await readApiError(res, `Receipt scan failed (HTTP ${res.status})`);
    }
    const raw = (await res.json()) as RawScanReceiptResponse;
    return {
      ...raw,
      preview_url: sanitizePreviewUrl(raw.preview_url),
      attachments: sanitizeAttachments(raw.attachments),
      suggested_tags: raw.suggested_tags ?? [],
      items: raw.items ?? [],
      warnings: raw.warnings ?? [],
    };
  },

  attachReceipts: (
    groupId: string,
    files: File | File[],
    options?: { signal?: AbortSignal },
  ): Promise<ScanReceiptResponse> =>
    receiptsApi.scanReceipt(groupId, files, { ...options, allowGemini: false }),

  scanRefundReceipt: async (
    groupId: string,
    expenseId: string,
    files: File | File[],
    options?: { signal?: AbortSignal; allowGemini?: boolean },
  ): Promise<ScanRefundReceiptResponse> => {
    const res = await safeFetch(
      `/api/groups/${encodeURIComponent(groupId)}/expenses/${encodeURIComponent(expenseId)}/refunds/scan`,
      {
        method: 'POST',
        body: buildReceiptFormData(files, options?.allowGemini),
        credentials: 'same-origin',
        cache: 'no-store',
        signal: options?.signal,
      },
    );
    if (!res.ok) {
      throw await readApiError(res, `Refund receipt scan failed (HTTP ${res.status})`);
    }
    const raw = (await res.json()) as RawScanRefundReceiptResponse;
    return {
      ...raw,
      preview_url: sanitizePreviewUrl(raw.preview_url),
      attachments: sanitizeAttachments(raw.attachments),
      matched_items: raw.matched_items ?? [],
      warnings: raw.warnings ?? [],
    };
  },
};
