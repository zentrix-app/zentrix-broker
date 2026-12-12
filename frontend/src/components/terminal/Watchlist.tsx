import React, { useState } from 'react';
import { Search } from 'lucide-react';
import { Quote } from '../../types';
import { INSTRUMENTS } from '../../lib/instruments';
import { fmt, fmtPct, trend, trendClass } from '../../lib/format';
import { cn } from '../ui';

interface Props {
  quotes: Quote[] | null;
  symbol: string;
  onSelect: (symbol: string) => void;
}

export const Watchlist: React.FC<Props> = ({ quotes, symbol, onSelect }) => {
  const [q, setQ] = useState('');
  const term = q.trim().toUpperCase();
  const rows = (quotes ?? []).filter((x) => !term || x.symbol.includes(term) || INSTRUMENTS[x.symbol]?.name.toUpperCase().includes(term));

  return (
    <aside className="hidden w-[248px] shrink-0 flex-col border-r border-line bg-surface lg:flex">
      <div className="p-3">
        <label className="relative block">
          <span className="pointer-events-none absolute left-2.5 top-1/2 -translate-y-1/2 text-muted">
            <Search className="size-4" />
          </span>
          <input
            type="search"
            value={q}
            onChange={(e) => setQ(e.target.value)}
            placeholder="Tìm mã"
            className="h-8 w-full rounded-lg border border-line bg-bg pl-8 pr-2 text-[13px] placeholder:text-muted"
          />
        </label>
      </div>
      <div className="grid grid-cols-[1fr_auto_auto] gap-x-3 px-3 pb-1.5 text-xs text-muted">
        <span>Mã</span>
        <span className="w-[68px] text-right">Bid</span>
        <span className="w-[68px] text-right">Ask</span>
      </div>
      <ul className="min-h-0 flex-1 overflow-y-auto pb-2">
        {!quotes &&
          [1, 2, 3, 4, 5, 6].map((i) => (
            <li key={i} className="flex items-center gap-3 px-3 py-2.5">
              <span className="sk h-4 flex-1" />
              <span className="sk h-4 w-14" />
              <span className="sk h-4 w-14" />
            </li>
          ))}
        {quotes && rows.length === 0 && <li className="px-3 py-6 text-center text-[13px] text-muted">Không có mã khớp “{q}”</li>}
        {rows.map((x) => {
          const current = x.symbol === symbol;
          return (
            <li key={x.symbol}>
              <button
                type="button"
                aria-current={current || undefined}
                onClick={() => onSelect(x.symbol)}
                className={cn(
                  'grid w-full grid-cols-[1fr_auto_auto] items-center gap-x-3 px-3 py-2 text-left hover:bg-hover',
                  current && 'bg-selected shadow-[inset_2px_0_0_rgb(var(--primary))]',
                )}
              >
                <span className="min-w-0">
                  <span className="block text-[13px] font-medium leading-5">{x.symbol}</span>
                  <span className="block truncate text-xs leading-4 text-muted">{INSTRUMENTS[x.symbol]?.short}</span>
                </span>
                <span className="num w-[68px] text-right text-[13px]">{fmt(x.bid, x.digits)}</span>
                <span className="num w-[68px] text-right text-[13px]">
                  {fmt(x.ask, x.digits)}
                  <span className={cn('block text-xs leading-4', trendClass(trend(x.change_pct)))}>{fmtPct(x.change_pct)}</span>
                </span>
              </button>
            </li>
          );
        })}
      </ul>
    </aside>
  );
};
