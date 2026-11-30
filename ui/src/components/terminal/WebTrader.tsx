import React, { useState } from 'react';
import { Account, Trade, WebhookLogItem } from '../../types';
import { TradingChart } from './TradingChart';
import { api } from '../../lib/api';
import { TrendingUp, TrendingDown, ArrowUpRight, ArrowDownRight } from 'lucide-react';

interface WebTraderProps {
  activeAccount: Account | null;
  onTradeExecuted: () => void;
  onWebhookLogged: (log: WebhookLogItem) => void;
  closedTrades: Trade[];
}

interface OpenPosition {
  id: string;
  symbol: string;
  side: 'BUY' | 'SELL';
  lots: number;
  openPrice: number;
  openTime: string;
}

export const WebTrader: React.FC<WebTraderProps> = ({
  activeAccount,
  onTradeExecuted,
  onWebhookLogged,
  closedTrades,
}) => {
  const [symbol, setSymbol] = useState<string>('XAUUSD');
  const [lots, setLots] = useState<string>('1.00');
  const [currentPrice, setCurrentPrice] = useState<number>(2650.50);
  const [openPositions, setOpenPositions] = useState<OpenPosition[]>([
    {
      id: 'pos-1',
      symbol: 'XAUUSD',
      side: 'BUY',
      lots: 1.0,
      openPrice: 2648.20,
      openTime: new Date(Date.now() - 15 * 60000).toISOString(),
    },
  ]);
  const [loading, setLoading] = useState<boolean>(false);
  const [dropWebhook, setDropWebhook] = useState<boolean>(false);

  const handlePriceTick = (price: number) => {
    setCurrentPrice(price);
  };

  const handleSymbolChange = (newSymbol: string) => {
    setSymbol(newSymbol);
    if (newSymbol === 'XAUUSD') setCurrentPrice(2650.50);
    else if (newSymbol === 'EURUSD') setCurrentPrice(1.0542);
    else if (newSymbol === 'BTCUSD') setCurrentPrice(96420.00);
  };

  const handleOpenPosition = (side: 'BUY' | 'SELL') => {
    if (!activeAccount) {
      alert('Vui lòng chọn hoặc tạo một tài khoản giao dịch trước!');
      return;
    }
    const lotNum = parseFloat(lots) || 1.0;
    const newPos: OpenPosition = {
      id: 'pos-' + Math.random().toString(36).substring(2, 8),
      symbol,
      side,
      lots: lotNum,
      openPrice: currentPrice,
      openTime: new Date().toISOString(),
    };
    setOpenPositions((prev) => [newPos, ...prev]);
  };

  const handleClosePosition = async (pos: OpenPosition) => {
    if (!activeAccount) return;
    setLoading(true);
    try {
      const rebatePerLot = activeAccount.currency === 'USC' ? '800' : '8';

      const res = await api.createTrades({
        account_number: activeAccount.account_number,
        count: 1,
        lots: pos.lots.toFixed(2),
        symbol: pos.symbol,
        rebate_per_lot: rebatePerLot,
        close_time: new Date().toISOString(),
        drop_webhook: dropWebhook,
      });

      // Remove from open positions
      setOpenPositions((prev) => prev.filter((p) => p.id !== pos.id));
      onTradeExecuted();

      if (res.webhook) {
        onWebhookLogged({
          id: 'wh-' + Math.random().toString(36).substring(2, 8),
          timestamp: new Date().toLocaleTimeString(),
          type: 'TRADE_CLOSED',
          payload: res.trades?.[0] || { symbol: pos.symbol, lots: pos.lots },
          status: res.webhook.status,
          response: res.webhook.response,
          error: res.webhook.error,
        });
      }
    } catch (err: any) {
      alert('Lỗi đóng lệnh: ' + err.message);
    } finally {
      setLoading(false);
    }
  };

  const handleCloseAll = async () => {
    for (const pos of [...openPositions]) {
      await handleClosePosition(pos);
    }
  };

  return (
    <div className="flex-1 flex flex-col h-full overflow-hidden bg-[#0F1218]">
      {/* Top Symbol & Quick Action Bar */}
      <div className="flex items-center justify-between px-4 py-2 bg-[#181C24] border-b border-[#282F3D]">
        <div className="flex items-center gap-2">
          {['XAUUSD', 'EURUSD', 'BTCUSD'].map((s) => (
            <button
              key={s}
              onClick={() => handleSymbolChange(s)}
              className={`px-3 py-1.5 rounded text-xs font-semibold tracking-wider transition ${
                symbol === s
                  ? 'bg-exness-yellow text-black font-bold shadow'
                  : 'bg-[#222834] text-[#848E9C] hover:text-white hover:bg-[#2A3140]'
              }`}
            >
              {s}
            </button>
          ))}
        </div>

        <div className="flex items-center gap-4">
          <label className="flex items-center gap-2 text-xs cursor-pointer select-none">
            <input
              type="checkbox"
              checked={dropWebhook}
              onChange={(e) => setDropWebhook(e.target.checked)}
              className="rounded bg-[#222834] border-[#3B4455] text-exness-yellow focus:ring-0"
            />
            <span className={dropWebhook ? 'text-amber-400 font-medium' : 'text-[#848E9C]'}>
              Chaos: Drop Webhook (Giả lập rớt mạng để test đối soát)
            </span>
          </label>

          {activeAccount ? (
            <div className="flex items-center gap-2 text-xs px-3 py-1 bg-[#222834] rounded border border-[#282F3D]">
              <span className="text-[#848E9C]">Tài khoản:</span>
              <span className="font-mono font-bold text-white">#{activeAccount.account_number}</span>
              <span className="text-xs bg-amber-500/20 text-amber-300 px-1.5 py-0.2 rounded font-semibold">
                {activeAccount.platform} {activeAccount.currency}
              </span>
            </div>
          ) : (
            <div className="text-xs text-rose-400 bg-rose-500/10 px-3 py-1 rounded border border-rose-500/30">
              ⚠️ Chưa chọn tài khoản
            </div>
          )}
        </div>
      </div>

      {/* Main Trading Workspace */}
      <div className="flex-1 flex overflow-hidden">
        {/* Left: Trading Chart */}
        <div className="flex-1 flex flex-col border-r border-[#282F3D]">
          <div className="flex-1 min-h-[360px]">
            <TradingChart
              symbol={symbol}
              currentPrice={currentPrice}
              onPriceTick={handlePriceTick}
            />
          </div>

          {/* Bottom Table: Open Positions & Closed History */}
          <div className="h-56 bg-[#131722] border-t border-[#282F3D] flex flex-col">
            <div className="flex items-center justify-between px-4 py-2 bg-[#181C24] border-b border-[#282F3D]">
              <div className="flex items-center gap-4 text-xs font-semibold">
                <span className="text-white border-b-2 border-exness-yellow pb-2">
                  Vị thế đang mở ({openPositions.length})
                </span>
                <span className="text-[#848E9C]">
                  Lịch sử lệnh đã chốt ({closedTrades.length})
                </span>
              </div>
              {openPositions.length > 0 && (
                <button
                  onClick={handleCloseAll}
                  disabled={loading}
                  className="text-xs px-2.5 py-1 bg-[#2A3140] hover:bg-rose-500 hover:text-white text-rose-400 rounded transition font-medium"
                >
                  Đóng tất cả ({openPositions.length})
                </button>
              )}
            </div>

            <div className="flex-1 overflow-y-auto">
              <table className="w-full text-left text-xs font-mono">
                <thead className="bg-[#181C24] text-[#848E9C] sticky top-0 border-b border-[#282F3D]">
                  <tr>
                    <th className="py-2 px-3">Cặp tiền</th>
                    <th className="py-2 px-3">Loại</th>
                    <th className="py-2 px-3">Khối lượng</th>
                    <th className="py-2 px-3">Giá vào</th>
                    <th className="py-2 px-3">Giá hiện tại</th>
                    <th className="py-2 px-3">Floating PnL</th>
                    <th className="py-2 px-3">Hoa hồng Zentrix</th>
                    <th className="py-2 px-3 text-right">Thao tác</th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-[#222834]">
                  {openPositions.map((pos) => {
                    const diff =
                      pos.side === 'BUY'
                        ? currentPrice - pos.openPrice
                        : pos.openPrice - currentPrice;
                    const multiplier = pos.symbol === 'BTCUSD' ? 1 : pos.symbol === 'XAUUSD' ? 100 : 100000;
                    const pnl = +(diff * pos.lots * multiplier).toFixed(2);
                    const rebate = (pos.lots * 8).toFixed(2);

                    return (
                      <tr key={pos.id} className="hover:bg-[#1C212B] transition">
                        <td className="py-2.5 px-3 font-bold text-white">{pos.symbol}</td>
                        <td className="py-2.5 px-3">
                          <span
                            className={`inline-flex items-center gap-1 font-semibold px-1.5 py-0.5 rounded text-[10px] ${
                              pos.side === 'BUY'
                                ? 'bg-emerald-500/20 text-emerald-400'
                                : 'bg-rose-500/20 text-rose-400'
                            }`}
                          >
                            {pos.side === 'BUY' ? (
                              <ArrowUpRight className="w-3 h-3" />
                            ) : (
                              <ArrowDownRight className="w-3 h-3" />
                            )}
                            {pos.side}
                          </span>
                        </td>
                        <td className="py-2.5 px-3 text-white">{pos.lots.toFixed(2)} Lots</td>
                        <td className="py-2.5 px-3 text-[#A0AEC0]">{pos.openPrice.toFixed(symbol === 'EURUSD' ? 5 : 2)}</td>
                        <td className="py-2.5 px-3 text-white">{currentPrice.toFixed(symbol === 'EURUSD' ? 5 : 2)}</td>
                        <td className={`py-2.5 px-3 font-semibold ${pnl >= 0 ? 'text-emerald-400' : 'text-rose-400'}`}>
                          {pnl >= 0 ? `+${pnl}` : pnl} USD
                        </td>
                        <td className="py-2.5 px-3 text-amber-300 font-medium">
                          +${rebate} USD (ước tính)
                        </td>
                        <td className="py-2.5 px-3 text-right">
                          <button
                            onClick={() => handleClosePosition(pos)}
                            disabled={loading}
                            className="px-3 py-1 bg-rose-500 hover:bg-rose-600 text-white rounded font-sans font-semibold transition text-xs shadow-sm"
                          >
                            Đóng lệnh & Bắn Webhook
                          </button>
                        </td>
                      </tr>
                    );
                  })}
                  {openPositions.length === 0 && (
                    <tr>
                      <td colSpan={8} className="py-6 text-center text-[#848E9C] font-sans">
                        Chưa có lệnh nào đang mở. Bấm Mua/Bán ở cột bên phải để thử nghiệm vào lệnh!
                      </td>
                    </tr>
                  )}
                </tbody>
              </table>
            </div>
          </div>
        </div>

        {/* Right: Order Placement Form (Exness Style) */}
        <div className="w-72 bg-[#181C24] p-4 flex flex-col justify-between border-l border-[#282F3D]">
          <div className="space-y-4">
            <div className="border-b border-[#282F3D] pb-3">
              <h3 className="font-bold text-white text-sm">Đặt Lệnh Trực Tiếp (Market Order)</h3>
              <p className="text-xs text-[#848E9C]">Mô phỏng khớp lệnh tại sàn Exness</p>
            </div>

            <div>
              <label className="text-xs font-semibold text-[#848E9C] block mb-1">
                Khối lượng (Lots):
              </label>
              <div className="flex items-center gap-2">
                {['0.1', '0.5', '1.0', '5.0'].map((l) => (
                  <button
                    key={l}
                    onClick={() => setLots(l)}
                    className={`flex-1 py-1 rounded text-xs font-mono font-medium border ${
                      lots === l
                        ? 'bg-[#2A3140] border-exness-yellow text-exness-yellow font-bold'
                        : 'bg-[#222834] border-[#323B4C] text-[#848E9C] hover:text-white'
                    }`}
                  >
                    {l}
                  </button>
                ))}
              </div>
              <input
                type="number"
                step="0.01"
                min="0.01"
                max="100.00"
                value={lots}
                onChange={(e) => setLots(e.target.value)}
                className="w-full mt-2 bg-[#131722] border border-[#282F3D] rounded px-3 py-2 text-sm font-mono text-white focus:outline-none focus:border-exness-yellow"
              />
            </div>

            {/* Rebate Estimate Box */}
            <div className="bg-[#131722] p-3 rounded border border-[#282F3D] space-y-1.5 text-xs">
              <div className="flex justify-between text-[#848E9C]">
                <span>Tỷ lệ Rebate cơ bản:</span>
                <span className="text-white font-mono">$8.00 / lot</span>
              </div>
              <div className="flex justify-between text-[#848E9C]">
                <span>Hoa hồng Zentrix khi đóng:</span>
                <span className="text-emerald-400 font-mono font-bold">
                  +${((parseFloat(lots) || 0) * 8).toFixed(2)} USD
                </span>
              </div>
              <div className="flex justify-between text-[#848E9C]">
                <span>Định dạng sự kiện:</span>
                <span className="text-exness-yellow font-mono">TRADE_CLOSED</span>
              </div>
            </div>

            {/* Buy / Sell Buttons */}
            <div className="grid grid-cols-2 gap-3 pt-2">
              <button
                onClick={() => handleOpenPosition('SELL')}
                disabled={loading}
                className="bg-rose-500 hover:bg-rose-600 text-white p-3 rounded font-bold text-center transition flex flex-col items-center justify-center shadow-lg active:scale-95"
              >
                <div className="flex items-center gap-1 text-xs uppercase tracking-wider mb-0.5">
                  <TrendingDown className="w-3.5 h-3.5" /> BÁN / SELL
                </div>
                <div className="font-mono text-sm">
                  {currentPrice.toFixed(symbol === 'EURUSD' ? 5 : 2)}
                </div>
              </button>

              <button
                onClick={() => handleOpenPosition('BUY')}
                disabled={loading}
                className="bg-emerald-500 hover:bg-emerald-600 text-white p-3 rounded font-bold text-center transition flex flex-col items-center justify-center shadow-lg active:scale-95"
              >
                <div className="flex items-center gap-1 text-xs uppercase tracking-wider mb-0.5">
                  <TrendingUp className="w-3.5 h-3.5" /> MUA / BUY
                </div>
                <div className="font-mono text-sm">
                  {(currentPrice + (symbol === 'EURUSD' ? 0.0002 : symbol === 'XAUUSD' ? 0.3 : 3)).toFixed(
                    symbol === 'EURUSD' ? 5 : 2
                  )}
                </div>
              </button>
            </div>
          </div>

          <div className="text-[11px] text-[#848E9C] border-t border-[#282F3D] pt-3 leading-relaxed">
            💡 Mỗi khi bạn đóng một lệnh, một Webhook chuẩn HMAC SHA-256 sẽ được gửi sang Zentrix Ingestion Service ngay tức thì.
          </div>
        </div>
      </div>
    </div>
  );
};
