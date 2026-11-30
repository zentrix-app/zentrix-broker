export interface Client {
  client_id: string;
  email: string;
  name: string;
  is_partner: boolean;
  partner_code?: string;
  email_verified: boolean;
}

export interface Account {
  client_id: string;
  account_number: string;
  platform: 'MT4' | 'MT5';
  account_type: 'STANDARD' | 'CENT';
  currency: 'USD' | 'USC';
  status: 'ACTIVE' | 'ARCHIVED';
  opened_at?: string;
  balance?: number;
}

export interface Trade {
  ticket: string;
  account_number: string;
  symbol: string;
  lots: string;
  open_time?: string;
  close_time?: string;
  rebate_amount: string;
  rebate_currency: string;
  webhook_delivered: boolean;
  side?: 'BUY' | 'SELL';
  open_price?: number;
  close_price?: number;
  floating_pnl?: number;
}

export interface Clawback {
  clawback_id: string;
  original_ticket: string;
  account_number: string;
  amount: string;
  currency: string;
  reason: 'SCALPING' | 'FRAUD' | 'CHARGEBACK' | 'OTHER';
  statement_date: string;
}

export interface SimulatorState {
  clients: Record<string, Client>;
  accounts: Record<string, Account>;
  trades: Trade[];
  clawbacks: Clawback[];
  next_ticket: number;
  next_account: number;
}

export interface PushResult {
  status: number;
  response?: any;
  error?: string;
}

export interface WebhookLogItem {
  id: string;
  timestamp: string;
  type: string;
  payload: any;
  status: number;
  response?: any;
  error?: string;
}
