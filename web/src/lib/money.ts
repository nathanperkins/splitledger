/**
 * Exact integer-cent money helpers (zero IEEE-754 float drift).
 */

export function formatCents(cents: number): string {
  const neg = cents < 0;
  const abs = Math.abs(Math.trunc(cents));
  const dollars = Math.floor(abs / 100);
  const rem = abs % 100;
  return `${neg ? '-' : ''}$${dollars.toLocaleString('en-US')}.${String(rem).padStart(2, '0')}`;
}

export function formatSignedCents(cents: number): string {
  if (cents > 0) {
    return `+${formatCents(cents)}`;
  }
  return formatCents(cents);
}

export function centsToInputValue(cents: number): string {
  const abs = Math.abs(Math.trunc(cents));
  const dollars = Math.floor(abs / 100);
  const rem = abs % 100;
  return `${dollars}.${String(rem).padStart(2, '0')}`;
}

/**
 * Parses a decimal dollar string (e.g. "12", "12.", ".50", "12.5", "1,234.56", "$12.34")
 * strictly into integer cents without floating-point rounding drift.
 * Returns null if invalid or negative.
 */
export function parseDollarsToCents(raw: string): number | null {
  const trimmed = raw.trim();
  if (!trimmed) {
    return null;
  }
  const match = /^\$?(?:(\d{1,3}(?:,\d{3})+|\d+)(?:\.(\d{0,2}))?|\.(\d{1,2}))$/.exec(
    trimmed,
  );
  if (!match) {
    return null;
  }
  const dollarStr = match[1] ? match[1].replace(/,/g, '') : '0';
  const fracRaw = match[2] ?? match[3] ?? '';
  const dollars = Number.parseInt(dollarStr, 10);
  const centsPart =
    fracRaw.length === 0
      ? 0
      : fracRaw.length === 1
        ? Number.parseInt(fracRaw, 10) * 10
        : Number.parseInt(fracRaw, 10);
  const total = dollars * 100 + centsPart;
  if (!Number.isSafeInteger(total) || total < 0) {
    return null;
  }
  return total;
}

/**
 * Deterministic largest-remainder cent allocation matching the Go ledger engine.
 * Tie-breaks remainder cents to sorted user IDs ascending.
 */
export function allocateByWeights(totalCents: number, weights: Record<string, number>): Record<string, number> {
  const entries = Object.entries(weights)
    .filter(([, w]) => Number.isFinite(w) && w > 0)
    .sort(([a], [b]) => (a < b ? -1 : a > b ? 1 : 0));
  const sum = entries.reduce((acc, [, w]) => acc + w, 0);
  const out: Record<string, number> = {};
  if (entries.length === 0 || sum <= 0 || totalCents <= 0) {
    for (const [id] of Object.entries(weights)) {
      out[id] = 0;
    }
    return out;
  }

  let allocated = 0;
  const remainders: Array<{ id: string; frac: number }> = [];
  for (const [id, w] of entries) {
    const exact = (totalCents * w) / sum;
    const floored = Math.floor(exact);
    out[id] = floored;
    allocated += floored;
    remainders.push({ id, frac: exact - floored });
  }
  let left = totalCents - allocated;
  remainders.sort((a, b) => {
    if (Math.abs(b.frac - a.frac) > 1e-12) {
      return b.frac - a.frac;
    }
    return a.id < b.id ? -1 : a.id > b.id ? 1 : 0;
  });
  for (let i = 0; i < remainders.length && left > 0; i += 1) {
    out[remainders[i].id] += 1;
    left -= 1;
  }
  for (const [id] of Object.entries(weights)) {
    if (!(id in out)) {
      out[id] = 0;
    }
  }
  return out;
}

export function formatNum(n: number): string {
  return Number.isInteger(n) ? String(n) : String(Number(n.toFixed(2)));
}
