import React, { useState } from 'react';
import { RefreshCw } from 'lucide-react';
import { Account, AccountView, Clawback, Client, Quote, Side, Trade } from '../../types';
import { api } from '../../lib/api';
import { IS_OPERATOR } from '../../lib/mode';
import { useMediaQuery } from '../../lib/usePolling';
import { fmt } from '../../lib/format';
import { ErrorBanner, IconButton, LogoMark, PanelBoundary } from '../ui';
import { AccountSwitcher, BotRunningPill, Metric, metricValues } from './TerminalHeader';
import { Watchlist } from './Watchlist';
import { AutoTrade } from './AutoTrade';
import { RebatePayout } from './RebatePayout';
import { ChartPanel } from './TradingChart';
import { BottomPanel } from './BottomPanel';
import { LotInput, OrderTicket, orderErrorText } from './OrderTicket';

export interface TerminalProps {
  client: Client;
  accounts: Account[];
  account: Account;
  balances: Record<string, string>;
  quotes: Quote[] | null;
  view: AccountView | null;
  trades: Trade[] | null;
  clawbacks: Clawback[];
  offline: boolean;
  header: React.ReactNode;
  onSelectAccount: (a: Account) => void;
  onChangeUser: () => void;
  onRefresh: () => void;
  onChanged: () => void;
}

const OFFLINE_TEXT = 'Mất kết nối máy chủ của sàn. Giá đang đứng, chưa đặt được lệnh.';

export const Terminal: React.FC<TerminalProps> = (p) => {
  const desktop = useMediaQuery('(min-width: 1024px)');
  const [symbol, setSymbol] = useState('XAUUSD');
  const [dropWebhook, setDropWebhook] = useState(false);
  const [mobileLots, setMobileLots] = useState('1.00');
  const [mobileError, setMobileError] = useState('');
  const quote = p.quotes?.find((q) => q.symbol === symbol);
  const history = p.trades
    ? p.trades
        .filter((t) => t.account_number === p.account.account_number)
        .slice()
        .reverse()
    : null;
  const positions = p.view && p.view.account.account_number === p.account.account_number ? p.view.positions : null;
  const m = metricValues(p.view);

  const closePosition = async (ticket: string) => {
    await api.closePosition(ticket, dropWebhook);
    p.onChanged();
  };
  const resend = async (ticket: string) => {
    await api.resendTrade(ticket);
    p.onChanged();
  };
  const quickOrder = async (side: Side) => {
    setMobileError('');
    try {
      await api.openPosition({
        account_number: p.account.account_number,
        symbol,
        side,
        lots: (Number(mobileLots) || 0.01).toFixed(2),
      });
      p.onChanged();
    } catch (e) {
      setMobileError(orderErrorText(e));
    }
  };

  const panelProps = {
    positions,
    history,
    clawbacks: p.clawbacks,
    quotes: p.quotes,
    currency: p.account.currency,
    onClose: closePosition,
    onResend: resend,
  };

  // Only one layout is mounted so there is a single chart instance.
  if (desktop) {
    return (
      <div className="flex h-dvh min-h-[640px] flex-col">
        {p.header}
        {p.offline && <ErrorBanner text={OFFLINE_TEXT} onRetry={p.onRefresh} />}
        <div className="flex min-h-0 flex-1">
          <Watchlist quotes={p.quotes} symbol={symbol} onSelect={setSymbol} />
          <div className="flex min-w-0 flex-1 flex-col">
            <PanelBoundary fallback="Không hiển thị được biểu đồ.">
              <ChartPanel symbol={symbol} quote={quote} quotes={p.quotes} onSelectSymbol={setSymbol} />
            </PanelBoundary>
            <BottomPanel {...panelProps} />
          </div>
          <aside className="w-[296px] shrink-0 overflow-y-auto border-l border-line bg-surface">
            <OrderTicket
              account={p.account}
              symbol={symbol}
              quote={quote}
              disabled={p.offline}
              dropWebhook={dropWebhook}
              onDropWebhookChange={setDropWebhook}
              onOpened={p.onChanged}
            />
            <AutoTrade
              key={p.account.account_number}
              account={p.account}
              bot={p.view?.account.account_number === p.account.account_number ? p.view.bot : undefined}
              disabled={p.offline}
              onSaved={p.onChanged}
            />
            {IS_OPERATOR && <RebatePayout client={p.client} disabled={p.offline} />}
          </aside>
        </div>
      </div>
    );
  }

  // Mobile: metrics strip, chart, positions, sticky Sell / Lot / Buy.
  return (
    <div className="flex min-h-dvh flex-col bg-bg">
      <header className="sticky top-0 z-30 flex h-14 items-center gap-2 border-b border-line bg-surface px-3">
        <LogoMark />
        <div className="min-w-0 flex-1">
          <AccountSwitcher
            client={p.client}
            accounts={p.accounts}
            active={p.account}
            balances={p.balances}
            compact
            onSelect={p.onSelectAccount}
            onChangeUser={p.onChangeUser}
          />
        </div>
        {p.view?.bot.enabled && <BotRunningPill compact />}
        <IconButton icon={RefreshCw} label="Tải lại dữ liệu" onClick={p.onRefresh} />
      </header>
      {p.offline && <ErrorBanner text="Mất kết nối. Giá đang đứng." onRetry={p.onRefresh} />}
      <div className="scrollbar-clean flex gap-4 overflow-x-auto border-b border-line bg-surface px-3 py-2.5">
        <Metric label="Equity" value={m.equity} className="shrink-0" />
        <Metric label="Margin trống" value={m.free} className="shrink-0" />
        <Metric label="Mức margin" value={m.level} className="shrink-0" />
        <Metric label="Số dư" value={m.balance} className="shrink-0" />
      </div>
      <div className="flex min-h-[300px] flex-col">
        <PanelBoundary fallback="Không hiển thị được biểu đồ.">
          <ChartPanel symbol={symbol} quote={quote} quotes={p.quotes} symbolPicker onSelectSymbol={setSymbol} />
        </PanelBoundary>
      </div>
      <div className="flex-1">
        <BottomPanel {...panelProps} mobile className="min-h-[240px]" />
      </div>
      {IS_OPERATOR && (
        <div className="bg-surface">
          <RebatePayout client={p.client} disabled={p.offline} />
        </div>
      )}
      <div className="sticky bottom-0 z-30 border-t border-line bg-surface p-2.5">
        {mobileError && (
          <p role="alert" className="mb-2 rounded-lg bg-danger/10 px-2.5 py-1.5 text-xs text-danger">
            {mobileError}
          </p>
        )}
        <div className="grid grid-cols-[1fr_112px_1fr] items-center gap-2">
          <button
            type="button"
            disabled={p.offline || !quote}
            onClick={() => quickOrder('SELL')}
            className="flex flex-col items-start rounded-lg bg-sell-btn px-3 py-1.5 text-white disabled:opacity-40"
          >
            <span className="text-xs leading-4 opacity-90">Sell</span>
            <span className="num text-sm font-semibold leading-5">{fmt(quote?.bid, quote?.digits)}</span>
          </button>
          <LotInput value={mobileLots} onChange={setMobileLots} className="h-11 [&_button]:w-8" />
          <button
            type="button"
            disabled={p.offline || !quote}
            onClick={() => quickOrder('BUY')}
            className="flex flex-col items-end rounded-lg bg-buy-btn px-3 py-1.5 text-white disabled:opacity-40"
          >
            <span className="text-xs leading-4 opacity-90">Buy</span>
            <span className="num text-sm font-semibold leading-5">{fmt(quote?.ask, quote?.digits)}</span>
          </button>
        </div>
      </div>
    </div>
  );
};
