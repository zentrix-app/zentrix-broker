import {
  SimulatorState,
  PushResult,
  AccountView,
  BotConfig,
  BotSettings,
  Candle,
  Payout,
  Position,
  Quote,
  RebateSummary,
  Side,
  SimConfig,
  Tier,
  Trade,
  VaultInfo,
  WebhooksResponse,
} from '../types';
import { getOperatorToken, reportLocked } from './operator';

const API_BASE = (import.meta.env.VITE_API_BASE_URL?.trim() ?? '').replace(/\/+$/, '');

function apiUrl(path: string): string {
  return `${API_BASE}${path}`;
}

/** Error from the simulator; code is set for refused orders (e.g. INSUFFICIENT_MARGIN). */
export class ApiError extends Error {
  constructor(message: string, public code?: string, public status?: number) {
    super(message);
  }
}

/** Every call carries the operator token; a refused one locks the page again. */
async function simFetch(path: string, init?: RequestInit): Promise<Response> {
  const headers = new Headers(init?.headers);
  const token = getOperatorToken();
  if (token) headers.set('Authorization', `Bearer ${token}`);
  const res = await fetch(apiUrl(path), { ...init, headers });
  if (res.status === 401) reportLocked();
  return res;
}

async function request<T>(path: string, init?: RequestInit): Promise<T> {
  let res: Response;
  try {
    res = await simFetch(path, init);
  } catch {
    throw new ApiError('broker-sim unreachable', 'NETWORK');
  }
  const body = await res.json().catch(() => ({}));
  if (!res.ok) throw new ApiError(body.error || res.statusText, body.code, res.status);
  return body as T;
}

const postJSON = <T>(path: string, data?: unknown) =>
  request<T>(path, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: data === undefined ? undefined : JSON.stringify(data),
  });

export const api = {
  config: () => request<SimConfig>('/sim/config'),

  quotes: () => request<Quote[]>('/sim/quotes'),

  candles: (symbol: string, tf: string, limit = 300) =>
    request<Candle[]>(`/sim/candles?symbol=${encodeURIComponent(symbol)}&tf=${tf}&limit=${limit}`),

  accountView: (accountNumber: string) => request<AccountView>(`/sim/accounts/${encodeURIComponent(accountNumber)}`),

  openPosition: (data: { account_number: string; symbol: string; side: Side; lots: string; sl?: string; tp?: string }) =>
    postJSON<{ position: Position }>('/sim/positions', data),

  closePosition: (ticket: string, dropWebhook: boolean) =>
    postJSON<{ trade: Trade; webhook?: PushResult }>(`/sim/positions/${ticket}/close`, { drop_webhook: dropWebhook }),

  setBot: (accountNumber: string, settings: BotSettings) =>
    request<{ bot: BotConfig }>(`/sim/accounts/${encodeURIComponent(accountNumber)}/bot`, {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(settings),
    }),

  webhooks: () => request<WebhooksResponse>('/sim/webhooks'),

  setWebhookURL: (url: string) =>
    request<SimConfig>('/sim/config', {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ webhook_url: url }),
    }),

  payoutInfo: () => request<VaultInfo>('/sim/payout'),

  clientRebate: (clientId: string) => request<RebateSummary>(`/sim/clients/${encodeURIComponent(clientId)}/rebate`),

  setWallet: (clientId: string, wallet: string) =>
    request<RebateSummary>(`/sim/clients/${encodeURIComponent(clientId)}/wallet`, {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ wallet }),
    }),

  createPayout: (clientId: string) => postJSON<Payout>(`/sim/clients/${encodeURIComponent(clientId)}/payouts`),

  resendTrade: (ticket: string) => postJSON<{ trade: Trade; webhook: PushResult }>(`/sim/trades/${ticket}/resend`),

  async getState(): Promise<SimulatorState> {
    const res = await simFetch('/sim/state');
    if (!res.ok) throw new Error(`Failed to load state: ${res.statusText}`);
    return res.json();
  },

  async seed(): Promise<any> {
    const res = await simFetch('/sim/seed', { method: 'POST' });
    if (!res.ok) throw new Error('Failed to seed simulator data');
    return res.json();
  },

  async createClient(data: {
    client_id?: string;
    email: string;
    name?: string;
    is_partner?: boolean;
    partner_code?: string;
    tier?: Tier | '';
    parent_client_id?: string;
    open_account?: 'USD' | 'USC' | '';
    push?: boolean;
  }): Promise<any> {
    const res = await simFetch('/sim/clients', {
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
    const res = await simFetch('/sim/accounts', {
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
    const res = await simFetch('/sim/trades', {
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
    ticket: string;
    amount: string;
    reason?: string;
    statement_date?: string;
  }): Promise<any> {
    const res = await simFetch('/sim/clawbacks', {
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

  async pushAll(): Promise<{ events: number; webhooks: PushResult[] }> {
    const res = await simFetch('/sim/push-all', { method: 'POST' });
    if (!res.ok) throw new Error('Failed to push all pending items');
    return res.json();
  },

  async getStatement(date?: string): Promise<any> {
    const d = date || new Date().toISOString().slice(0, 10);
    const res = await simFetch(`/sim/statements?date=${encodeURIComponent(d)}`);
    if (!res.ok) throw new Error(`Failed to fetch statement for ${d}`);
    return res.json();
  },
};
