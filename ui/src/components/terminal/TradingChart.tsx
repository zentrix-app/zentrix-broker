import React, { useEffect, useRef } from 'react';
import { createChart, IChartApi, ISeriesApi, CandlestickData, Time } from 'lightweight-charts';

interface TradingChartProps {
  symbol: string;
  currentPrice: number;
  onPriceTick: (price: number) => void;
}

export const TradingChart: React.FC<TradingChartProps> = ({
  symbol,
  currentPrice,
  onPriceTick,
}) => {
  const chartContainerRef = useRef<HTMLDivElement>(null);
  const chartRef = useRef<IChartApi | null>(null);
  const seriesRef = useRef<ISeriesApi<'Candlestick'> | null>(null);
  const lastBarRef = useRef<CandlestickData<Time> | null>(null);

  // Initialize chart
  useEffect(() => {
    if (!chartContainerRef.current) return;

    const chart = createChart(chartContainerRef.current, {
      layout: {
        background: { color: '#131722' },
        textColor: '#848E9C',
      },
      grid: {
        vertLines: { color: 'rgba(42, 46, 57, 0.5)' },
        horzLines: { color: 'rgba(42, 46, 57, 0.5)' },
      },
      crosshair: {
        mode: 1,
      },
      rightPriceScale: {
        borderColor: '#2B313F',
      },
      timeScale: {
        borderColor: '#2B313F',
        timeVisible: true,
        secondsVisible: false,
      },
    });

    const series = chart.addCandlestickSeries({
      upColor: '#089981',
      downColor: '#F23645',
      borderVisible: false,
      wickUpColor: '#089981',
      wickDownColor: '#F23645',
    });

    chartRef.current = chart;
    seriesRef.current = series;

    // Generate historical 30 bars
    const now = Math.floor(Date.now() / 1000);
    const initialBars: CandlestickData<Time>[] = [];
    let p = currentPrice;

    for (let i = 30; i >= 0; i--) {
      const time = (now - i * 60) as Time;
      const volatility = symbol === 'BTCUSD' ? 40 : symbol === 'XAUUSD' ? 1.5 : 0.0004;
      const open = p;
      const change = (Math.random() - 0.49) * volatility;
      const close = open + change;
      const high = Math.max(open, close) + Math.random() * (volatility * 0.5);
      const low = Math.min(open, close) - Math.random() * (volatility * 0.5);
      p = close;

      const bar: CandlestickData<Time> = {
        time,
        open,
        high,
        low,
        close,
      };
      initialBars.push(bar);
    }

    series.setData(initialBars);
    lastBarRef.current = initialBars[initialBars.length - 1];

    const handleResize = () => {
      if (chartContainerRef.current && chartRef.current) {
        chartRef.current.applyOptions({
          width: chartContainerRef.current.clientWidth,
          height: chartContainerRef.current.clientHeight,
        });
      }
    };

    window.addEventListener('resize', handleResize);
    handleResize();

    return () => {
      window.removeEventListener('resize', handleResize);
      chart.remove();
    };
  }, [symbol]);

  // Live price tick generator
  useEffect(() => {
    const interval = setInterval(() => {
      if (!seriesRef.current || !lastBarRef.current) return;

      const volatility = symbol === 'BTCUSD' ? 8 : symbol === 'XAUUSD' ? 0.35 : 0.0001;
      const delta = (Math.random() - 0.49) * volatility;
      const newClose = +(lastBarRef.current.close + delta).toFixed(symbol === 'EURUSD' ? 5 : 2);

      const updatedBar: CandlestickData<Time> = {
        ...lastBarRef.current,
        close: newClose,
        high: Math.max(lastBarRef.current.high, newClose),
        low: Math.min(lastBarRef.current.low, newClose),
      };

      lastBarRef.current = updatedBar;
      seriesRef.current.update(updatedBar);
      onPriceTick(newClose);
    }, 1200);

    return () => clearInterval(interval);
  }, [symbol, onPriceTick]);

  return (
    <div className="relative w-full h-full flex flex-col bg-[#131722] overflow-hidden">
      <div className="flex items-center justify-between px-4 py-2 border-b border-[#282F3D] bg-[#181C24]">
        <div className="flex items-center gap-3">
          <span className="font-bold text-white text-base tracking-wider">{symbol}</span>
          <span className="text-xs bg-[#242A36] text-exness-yellow px-2 py-0.5 rounded font-mono font-semibold">
            1M
          </span>
          <span className="text-sm font-mono font-medium text-emerald-400">
            Bid: {currentPrice.toFixed(symbol === 'EURUSD' ? 5 : 2)}
          </span>
          <span className="text-sm font-mono font-medium text-rose-400">
            Ask: {(currentPrice + (symbol === 'EURUSD' ? 0.0002 : symbol === 'XAUUSD' ? 0.3 : 3)).toFixed(
              symbol === 'EURUSD' ? 5 : 2
            )}
          </span>
        </div>
        <div className="flex items-center gap-2 text-xs text-[#848E9C]">
          <span className="w-2 h-2 rounded-full bg-emerald-500 animate-pulse"></span>
          <span>Exness Realtime Feed</span>
        </div>
      </div>
      <div ref={chartContainerRef} className="flex-1 w-full h-full" />
    </div>
  );
};
