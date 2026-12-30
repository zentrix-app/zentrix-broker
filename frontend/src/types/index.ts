export type Tier = 'F0' | 'F1' | 'F2';

export interface Client {
  client_id: string;
  email: string;
  name: string;
  is_partner: boolean;
  partner_code?: string;
  email_verified: boolean;
  wallet?: string;
  tier?: Tier;
  parent_client_id?: string;
  tier_since?: string;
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

export type Side = 'BUY' | 'SELL';
export type WebhookStatus = 'DELIVERED' | 'PENDING' | 'DROPPED' | 'FAILED';

export interface Trade {
  ticket: string;
  account_number: string;
  symbol: string;
  lots: string;
  open_time?: string;
  close_time?: string;
  // Rebate and webhook fields are the operator's only; a customer's API leaves them out.
  rebate_amount?: string;
  rebate_currency?: string;
  webhook_delivered?: boolean;
  webhook_status?: WebhookStatus;
  webhook_error?: string;
  // Present on trades closed from the terminal.
  side?: Side;
  open_price?: string;
  close_price?: string;
  profit?: string;
  close_reason?: 'MANUAL' | 'SL' | 'TP' | 'BOT';
  bot?: boolean;
}

export interface Position {
  ticket: string;
  account_number: string;
  symbol: string;
  side: Side;
  lots: string;
  open_price: string;
  open_time: string;
  sl?: string;
  tp?: string;
  bot?: boolean;
  close_at?: string;
}

/** User-editable auto-trade settings. */
export interface BotSettings {
  enabled: boolean;
  interval_sec: number;
  hold_sec: number;
  min_lots: string;
  max_lots: string;
  symbols: string[];
  max_open: number;
  drop_rate: number;
}

export interface BotConfig extends BotSettings {
  trades: number;
  /** Operator only. */
  rebate?: string;
  last_error?: string;
  started_at?: string;
  next_open_at: string;
}

export interface PositionView extends Position {
  current_price: string;
  profit: string;
}

export interface AccountView {
  account: Account;
  balance: string;
  equity: string;
  margin: string;
  free_margin: string;
  margin_level: string | null;
  positions: PositionView[];
  bot: BotConfig;
}

export interface Quote {
  symbol: string;
  bid: string;
  ask: string;
  digits: number;
  change_pct: string;
  time: string;
}

export interface Candle {
  time: number;
  open: number;
  high: number;
  low: number;
  close: number;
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
  /** Operator only. */
  clawbacks?: Clawback[];
  positions?: Position[];
  balances?: Record<string, string>;
  next_ticket: number;
  next_account: number;
}

export interface PushResult {
  status: number;
  /** Zentrix took every event sent; status 200 alone does not say so. */
  delivered: boolean;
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

export type DeliveryOutcome = 'DELIVERED' | 'FAILED' | 'DROPPED';

/** One webhook attempt from broker-sim's log. */
export interface Delivery {
  id: string;
  time: string;
  source: string;
  url: string;
  event_types: string[];
  tickets?: string[];
  outcome: DeliveryOutcome;
  timestamp?: string;
  signature?: string;
  request: unknown;
  request_raw: string;
  status?: number;
  response?: unknown;
  error?: string;
  duration_ms: number;
}

export interface SimConfig {
  webhook_url: string;
  default_webhook_url: string;
}

export interface WebhooksResponse extends SimConfig {
  deliveries: Delivery[];
}

/** Testnet vault the simulator pays rebates from; enabled is false when SIM_PAYOUT_* is unset. */
export interface VaultInfo {
  enabled: boolean;
  chain_id?: number;
  vault?: string;
  token?: string;
  relayer?: string;
  explorer?: string;
  fee: string;
  max_payout: string;
  available: string;
  remaining_daily: string;
  relayer_gas: string;
  paused: boolean;
  error?: string;
}

export type PayoutStatus = 'PENDING' | 'CONFIRMED' | 'FAILED';

/** One on-chain rebate payment, amounts in USD. */
export interface Payout {
  id: string;
  client_id: string;
  wallet: string;
  payout_id: string;
  gross: string;
  fee: string;
  net: string;
  status: PayoutStatus;
  tx_hash?: string;
  block?: number;
  error?: string;
  deadline: string;
  created_at: string;
  updated_at: string;
}

/** A client's rebate ledger in USD across all of its accounts. */
export interface RebateSummary {
  client_id: string;
  wallet: string;
  earned: string;
  recalled: string;
  paid: string;
  pending: string;
  unpaid: string;
  payouts: Payout[];
}
