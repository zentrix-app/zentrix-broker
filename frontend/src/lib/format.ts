import type { PushResult } from '../types';

const formatters = new Map<number, Intl.NumberFormat>();

/** Formats with fixed decimals and thousands separators: 10,248.60 */
export function fmt(value: string | number | null | undefined, digits = 2): string {
  if (value === null || value === undefined || value === '') return '—';
  const n = typeof value === 'number' ? value : Number(value);
  if (!Number.isFinite(n)) return '—';
  let f = formatters.get(digits);
  if (!f) {
    f = new Intl.NumberFormat('en-US', { minimumFractionDigits: digits, maximumFractionDigits: digits });
    formatters.set(digits, f);
  }
  return f.format(n);
}

/** Same as fmt but with a leading + for positive values. */
export function fmtSigned(value: string | number | null | undefined, digits = 2): string {
  const n = Number(value);
  if (value === null || value === undefined || value === '' || !Number.isFinite(n)) return '—';
  return (n > 0 ? '+' : '') + fmt(n, digits);
}

export function fmtPct(value: string | number): string {
  const n = Number(value);
  return (n > 0 ? '+' : '') + n.toFixed(2) + '%';
}

/** true / false / null for positive / negative / zero, to pick buy, sell or neutral text. */
export function trend(value: string | number | null | undefined): boolean | null {
  const n = Number(value);
  if (!Number.isFinite(n) || n === 0) return null;
  return n > 0;
}

export const trendClass = (up: boolean | null) => (up === true ? 'text-buy' : up === false ? 'text-sell' : 'text-fg');

/** 12/12 09:41 in local time. */
export function fmtTime(iso?: string): string {
  if (!iso) return '—';
  const d = new Date(iso);
  const p = (n: number) => String(n).padStart(2, '0');
  return `${p(d.getDate())}/${p(d.getMonth() + 1)} ${p(d.getHours())}:${p(d.getMinutes())}`;
}

/** Why Zentrix did not take a webhook. */
export const pushProblem = (r: PushResult): string => r.error || `HTTP ${r.status}`;

export function initials(name: string): string {
  const parts = name.trim().split(/\s+/);
  return ((parts[0]?.[0] ?? '') + (parts.length > 1 ? parts[parts.length - 1][0] : '')).toUpperCase();
}
