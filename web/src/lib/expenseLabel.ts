/**
 * Helpers for displaying separate payee and description fields cleanly
 * without repeating text when only one is set.
 */

export function formatExpenseTitle(payee?: string | null, description?: string | null): string {
  const p = (payee ?? '').trim();
  const d = (description ?? '').trim();
  if (p && d) {
    if (p.toLowerCase() === d.toLowerCase()) {
      return d;
    }
    return `${p} — ${d}`;
  }
  return d || p;
}

export function splitExpenseDisplay(
  payee?: string | null,
  description?: string | null,
): { primary: string; secondary: string } {
  const p = (payee ?? '').trim();
  const d = (description ?? '').trim();
  if (p && d) {
    if (p.toLowerCase() === d.toLowerCase()) {
      return { primary: d, secondary: '' };
    }
    return { primary: d, secondary: p };
  }
  return { primary: d || p, secondary: '' };
}

export function formatRefundTitle(
  description?: string | null,
  parentTitle?: string | null,
): string {
  const d = (description ?? '').trim();
  if (d && d !== 'Refund:') {
    return d;
  }
  const p = (parentTitle ?? '').trim();
  return p ? `Refund: ${p}` : 'Refund';
}
