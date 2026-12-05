import { SimulatorState, PushResult } from '../types';

const DEFAULT_WORKERS_API_BASE = 'https://sim.zentrix.cash';

function resolveApiBase(): string {
  const configured = import.meta.env.VITE_API_BASE_URL?.trim();
  if (configured) {
    return configured.replace(/\/+$/, '');
  }
  if (typeof window !== 'undefined' && window.location.hostname.endsWith('.workers.dev')) {
    return DEFAULT_WORKERS_API_BASE;
  }
  return '';
}

const API_BASE = resolveApiBase();

function apiUrl(path: string): string {
  return `${API_BASE}${path}`;
}

export const api = {
  async getState(): Promise<SimulatorState> {
    const res = await fetch(apiUrl('/sim/state'));
    if (!res.ok) throw new Error(`Failed to load state: ${res.statusText}`);
    return res.json();
  },

  async seed(): Promise<any> {
    const res = await fetch(apiUrl('/sim/seed'), { method: 'POST' });
    if (!res.ok) throw new Error('Failed to seed simulator data');
    return res.json();
  },

  async createClient(data: {
    client_id?: string;
    email: string;
    name?: string;
    is_partner?: boolean;
    partner_code?: string;
    open_account?: 'USD' | 'USC' | '';
    push?: boolean;
  }): Promise<any> {
    const res = await fetch(apiUrl('/sim/clients'), {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(data),
    });
    if (!res.ok) {
      const err = await res.json().catch(() => ({}));
      throw new Error(err.error || 'Failed to create client');
    }
    return res.json();
  },

  async createAccount(data: {
    client_id: string;
    platform?: string;
    currency?: string;
    push?: boolean;
  }): Promise<any> {
    const res = await fetch(apiUrl('/sim/accounts'), {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(data),
    });
    if (!res.ok) {
      const err = await res.json().catch(() => ({}));
      throw new Error(err.error || 'Failed to create account');
    }
    return res.json();
  },

  async createTrades(data: {
    account_number: string;
    count: number;
    lots?: string;
    rebate_per_lot?: string;
    close_time?: string;
    symbol?: string;
    drop_webhook?: boolean;
  }): Promise<{ trades: any[]; webhook?: PushResult }> {
    const res = await fetch(apiUrl('/sim/trades'), {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(data),
    });
    if (!res.ok) {
      const err = await res.json().catch(() => ({}));
      throw new Error(err.error || 'Failed to create trades');
    }
    return res.json();
  },

  async createClawback(data: {
    original_ticket: string;
    amount: string;
    currency?: string;
    reason?: string;
    statement_date?: string;
  }): Promise<any> {
    const res = await fetch(apiUrl('/sim/clawbacks'), {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(data),
    });
    if (!res.ok) {
      const err = await res.json().catch(() => ({}));
      throw new Error(err.error || 'Failed to create clawback');
    }
    return res.json();
  },

  async pushAll(): Promise<{ webhook: PushResult }> {
    const res = await fetch(apiUrl('/sim/push-all'), { method: 'POST' });
    if (!res.ok) throw new Error('Failed to push all pending items');
    return res.json();
  },

  async getStatement(date?: string): Promise<any> {
    const d = date || new Date().toISOString().slice(0, 10);
    const res = await fetch(apiUrl(`/statements?date=${d}`));
    if (!res.ok) throw new Error(`Failed to fetch statement for ${d}`);
    return res.json();
  },
};
