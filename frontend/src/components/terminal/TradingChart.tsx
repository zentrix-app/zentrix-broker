import React, { useEffect, useRef, useState } from 'react';
import { createChart, CandlestickData, IChartApi, ISeriesApi, UTCTimestamp } from 'lightweight-charts';
import { ChevronDown } from 'lucide-react';
import { Quote } from '../../types';
import { api } from '../../lib/api';
import { INSTRUMENTS } from '../../lib/instruments';
import { fmt, fmtPct, trend, trendClass } from '../../lib/format';
import { cn, useDropdown } from '../ui';

export const TIMEFRAMES: [string, number][] = [
  ['M1', 60],
  ['M5', 300],
  ['M15', 900],
  ['H1', 3600],
  ['H4', 14400],
  ['D1', 86400],
];

// lightweight-charts only parses comma-separated rgb().
const cssColor = (name: string) =>
  `rgb(${getComputedStyle(document.documentElement).getPropertyValue(`--${name}`).trim().split(/\s+/).join(', ')})`;

interface Props {
  symbol: string;
  quote: Quote | undefined;
  quotes: Quote[] | null;
  symbolPicker?: boolean;
  onSelectSymbol: (s: string) => void;
}

/** Chart header (symbol, change, timeframe) plus a live candlestick chart. */
export const ChartPanel: React.FC<Props> = ({ symbol, quote, quotes, symbolPicker, onSelectSymbol }) => {
  const [tf, setTf] = useState('M15');
  const [failed, setFailed] = useState(false);
  const boxRef = useRef<HTMLDivElement>(null);
  const chartRef = useRef<IChartApi | null>(null);
  const seriesRef = useRef<ISeriesApi<'Candlestick'> | null>(null);
  const lastRef = useRef<CandlestickData | null>(null);
  const picker = useDropdown();
  const digits = quote?.digits ?? 2;

  useEffect(() => {
    if (!boxRef.current) return;
    const chart = createChart(boxRef.current, {
      autoSize: true,
      layout: { background: { color: 'transparent' }, textColor: cssColor('muted'), fontSize: 11 },
      grid: { vertLines: { color: 'rgba(255,255,255,0.04)' }, horzLines: { color: 'rgba(255,255,255,0.04)' } },
      rightPriceScale: { borderColor: cssColor('border') },
      timeScale: { borderColor: cssColor('border'), timeVisible: true, secondsVisible: false },
      crosshair: { mode: 1 },
    });
    const up = cssColor('buy-text');
    const down = cssColor('sell-text');
    seriesRef.current = chart.addCandlestickSeries({
      upColor: up,
      downColor: down,
      wickUpColor: up,
      wickDownColor: down,
      borderVisible: false,
    });
    chartRef.current = chart;
    return () => {
      chart.remove();
      chartRef.current = null;
      seriesRef.current = null;
    };
  }, []);

  // History for the symbol and timeframe.
  useEffect(() => {
    let cancelled = false;
    setFailed(false);
    lastRef.current = null;
    api
      .candles(symbol, tf)
      .then((bars) => {
        if (cancelled || !seriesRef.current) return;
        const data = bars.map((b) => ({ ...b, time: b.time as UTCTimestamp }));
        seriesRef.current.applyOptions({ priceFormat: { type: 'price', precision: digits, minMove: 1 / 10 ** digits } });
        seriesRef.current.setData(data);
        lastRef.current = data[data.length - 1] ?? null;
        chartRef.current?.timeScale().scrollToRealTime();
      })
      .catch(() => !cancelled && setFailed(true));
    return () => {
      cancelled = true;
    };
  }, [symbol, tf, digits]);

  // Live bid moves the last bar, or opens a new one when the bucket rolls over.
  useEffect(() => {
    const last = lastRef.current;
    if (!quote || !last || !seriesRef.current) return;
    const secs = TIMEFRAMES.find(([k]) => k === tf)?.[1] ?? 900;
    const price = Number(quote.bid);
    const bucket = (Math.floor(Date.now() / 1000 / secs) * secs) as UTCTimestamp;
    const bar: CandlestickData =
      bucket > (last.time as number)
        ? { time: bucket, open: last.close, high: Math.max(last.close, price), low: Math.min(last.close, price), close: price }
        : { ...last, high: Math.max(last.high, price), low: Math.min(last.low, price), close: price };
    seriesRef.current.update(bar);
    lastRef.current = bar;
  }, [quote, tf]);

  return (
    <section className="flex min-h-0 min-w-0 flex-1 flex-col bg-bg">
      <div className="flex h-11 min-w-0 shrink-0 items-center gap-3 border-b border-line px-3">
        {symbolPicker ? (
          <div className="relative" ref={picker.ref}>
            <button
              type="button"
              aria-expanded={picker.open}
              onClick={() => picker.setOpen(!picker.open)}
              className="flex h-8 items-center gap-1.5 rounded-lg px-2 text-sm font-semibold hover:bg-hover"
            >
              {symbol}
              <ChevronDown className="size-4 text-muted" />
            </button>
            <div
              role="menu"
              data-open={picker.open || undefined}
              className="pop absolute left-0 top-10 z-40 w-[300px] max-w-[calc(100vw-24px)] rounded-xl border border-line bg-surface-2 p-1 shadow-2xl shadow-black/50"
            >
              {(quotes ?? []).map((x) => (
                <button
                  key={x.symbol}
                  type="button"
                  role="menuitem"
                  aria-current={x.symbol === symbol || undefined}
                  onClick={() => {
                    onSelectSymbol(x.symbol);
                    picker.setOpen(false);
                  }}
                  className={cn(
                    'grid w-full grid-cols-[1fr_auto_auto] items-center gap-x-3 rounded-lg px-2.5 py-2 text-left hover:bg-hover',
                    x.symbol === symbol && 'bg-selected',
                  )}
                >
                  <span className="text-[13px] font-medium">{x.symbol}</span>
                  <span className="num text-right text-[13px]">{fmt(x.bid, x.digits)}</span>
                  <span className={cn('num w-14 text-right text-xs', trendClass(trend(x.change_pct)))}>{fmtPct(x.change_pct)}</span>
                </button>
              ))}
            </div>
          </div>
        ) : (
          <span className="text-sm font-semibold">{symbol}</span>
        )}
        <span className="hidden text-[13px] text-muted md:inline">{INSTRUMENTS[symbol]?.name}</span>
        {quote && <span className={cn('num shrink-0 text-[13px]', trendClass(trend(quote.change_pct)))}>{fmtPct(quote.change_pct)}</span>}
        <div
          className="scrollbar-clean ml-auto flex min-w-0 items-center gap-0.5 overflow-x-auto rounded-lg bg-surface p-0.5"
          role="group"
          aria-label="Khung thời gian"
        >
          {TIMEFRAMES.map(([k]) => (
            <button
              key={k}
              type="button"
              aria-pressed={k === tf}
              onClick={() => setTf(k)}
              className={cn(
                'h-7 shrink-0 rounded-md px-2 text-xs',
                (k === 'M1' || k === 'D1') && 'hidden sm:inline-flex sm:items-center',
                k === tf ? 'bg-selected font-medium text-fg' : 'text-muted hover:text-fg',
              )}
            >
              {k}
            </button>
          ))}
        </div>
      </div>
      <div className="relative min-h-[240px] flex-1 overflow-hidden">
        <div ref={boxRef} className="absolute inset-0" />
        {failed && (
          <p className="absolute inset-0 grid place-items-center text-[13px] text-muted">Không tải được lịch sử giá.</p>
        )}
      </div>
    </section>
  );
};
