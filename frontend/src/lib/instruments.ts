// Mirrors backend/cmd/broker-sim/market.go for display-only estimates (margin, pip value).
export interface InstrumentSpec {
  name: string;
  short: string; // fits the 248px watchlist
  digits: number;
  contractSize: number;
  pipSize: number;
  quoteJPY?: boolean;
}

export const INSTRUMENTS: Record<string, InstrumentSpec> = {
  XAUUSD: { name: 'Vàng / Đô la Mỹ', short: 'Vàng', digits: 2, contractSize: 100, pipSize: 0.01 },
  EURUSD: { name: 'Euro / Đô la Mỹ', short: 'Euro', digits: 5, contractSize: 100000, pipSize: 0.0001 },
  GBPUSD: { name: 'Bảng Anh / Đô la Mỹ', short: 'Bảng Anh', digits: 5, contractSize: 100000, pipSize: 0.0001 },
  USDJPY: { name: 'Đô la Mỹ / Yên Nhật', short: 'Yên Nhật', digits: 3, contractSize: 100000, pipSize: 0.01, quoteJPY: true },
  BTCUSD: { name: 'Bitcoin / Đô la Mỹ', short: 'Bitcoin', digits: 2, contractSize: 1, pipSize: 1 },
  US30: { name: 'Chỉ số Dow Jones 30', short: 'Dow Jones', digits: 1, contractSize: 1, pipSize: 1 },
};

export const LEVERAGE = 100;
export const REBATE_PER_LOT_USD = 8;

const toAccount = (usd: number, currency: string) => (currency === 'USC' ? usd * 100 : usd);

export function marginRequired(symbol: string, lots: number, price: number, currency: string): number {
  const spec = INSTRUMENTS[symbol];
  if (!spec || !lots) return 0;
  const notional = lots * spec.contractSize * (spec.quoteJPY ? 1 : price);
  return toAccount(notional / LEVERAGE, currency);
}

export function pipValue(symbol: string, lots: number, price: number, currency: string): number {
  const spec = INSTRUMENTS[symbol];
  if (!spec || !lots) return 0;
  const v = spec.pipSize * spec.contractSize * lots;
  return toAccount(spec.quoteJPY && price ? v / price : v, currency);
}

export const expectedRebate = (lots: number, currency: string) => toAccount(lots * REBATE_PER_LOT_USD, currency);
