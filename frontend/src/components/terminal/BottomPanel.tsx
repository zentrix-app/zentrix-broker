import React, { useState } from 'react';
import { ChartCandlestick, ListOrdered, Receipt, Send, X } from 'lucide-react';
import { Clawback, PositionView, Quote, Trade, WebhookStatus } from '../../types';
import { fmt, fmtSigned, fmtTime, trend, trendClass } from '../../lib/format';
import { BotBadge, EmptyState, IconButton, SideBadge, WebhookBadge, cn } from '../ui';
import { INSTRUMENTS } from '../../lib/instruments';
import { IS_OPERATOR } from '../../lib/mode';

type Tab = 'pos' | 'pending' | 'hist';

/** A pending trade can be sent by hand once a try has failed. */
const canResend = (t: Trade) => {
  const status = webhookStatusOf(t);
  return IS_OPERATOR && status !== 'DELIVERED' && (status !== 'PENDING' || Boolean(t.webhook_error));
};

export const webhookStatusOf = (t: Trade): WebhookStatus => t.webhook_status ?? (t.webhook_delivered ? 'DELIVERED' : 'DROPPED');

interface Props {
  positions: PositionView[] | null;
  history: Trade[] | null;
  clawbacks: Clawback[];
  quotes: Quote[] | null;
  currency: string;
  mobile?: boolean;
  className?: string;
  onClose: (ticket: string) => Promise<void>;
  onResend: (ticket: string) => Promise<void>;
}

const th = 'whitespace-nowrap px-3 py-2 text-left text-xs font-medium text-muted';
const td = 'num whitespace-nowrap px-3 py-2 text-[13px]';

export const BottomPanel: React.FC<Props> = ({ positions, history, clawbacks, quotes, currency, mobile, className, onClose, onResend }) => {
  const [tab, setTab] = useState<Tab>('pos');
  const [busy, setBusy] = useState<string | null>(null);
  const digitsOf = (s: string) => quotes?.find((q) => q.symbol === s)?.digits ?? INSTRUMENTS[s]?.digits ?? 2;
  const clawbackOf = (ticket: string) =>
    clawbacks.filter((c) => c.original_ticket === ticket).reduce((sum, c) => sum + Number(c.amount), 0);
  const totalPL = (positions ?? []).reduce((s, p) => s + Number(p.profit), 0);

  const run = async (ticket: string, fn: (t: string) => Promise<void>) => {
    setBusy(ticket);
    try {
      await fn(ticket);
    } finally {
      setBusy(null);
    }
  };

  const tabs: [Tab, string, number][] = [
    ['pos', 'Vị thế mở', positions?.length ?? 0],
    ['pending', 'Lệnh chờ', 0],
    ['hist', IS_OPERATOR ? 'Lịch sử & rebate' : 'Lịch sử', history?.length ?? 0],
  ];

  const loading = tab === 'hist' ? history === null : positions === null;
  let body: React.ReactNode;
  if (tab === 'pending') {
    body = <EmptyState icon={ListOrdered} title="Chưa có lệnh chờ" body="Lệnh chờ (limit, stop) chưa được hỗ trợ ở bản này. Hiện chỉ đặt được lệnh thị trường." />;
  } else if (loading) {
    body = (
      <div className="grid gap-2 p-3">
        {[1, 2, 3].map((i) => (
          <div key={i} className="flex gap-4">
            <span className="sk h-5 w-20" />
            <span className="sk h-5 w-12" />
            <span className="sk h-5 flex-1" />
            <span className="sk h-5 w-20" />
          </div>
        ))}
      </div>
    );
  } else if (tab === 'pos' && positions!.length === 0) {
    body = <EmptyState icon={ChartCandlestick} title="Chưa có vị thế nào" body="Chọn khối lượng rồi bấm Buy hoặc Sell để mở lệnh đầu tiên trên tài khoản này." />;
  } else if (tab === 'hist' && history!.length === 0) {
    body = <EmptyState icon={Receipt} title="Chưa có lệnh đóng" body={IS_OPERATOR ? 'Lệnh đóng sẽ hiện ở đây cùng rebate và trạng thái webhook gửi sang Zentrix.' : 'Lệnh đóng sẽ hiện ở đây cùng lãi lỗ của từng lệnh.'} />;
  } else if (tab === 'pos' && mobile) {
    body = (
      <ul className="divide-y divide-line/60">
        {positions!.map((p) => (
          <li key={p.ticket} className="flex items-center gap-3 px-3 py-2.5">
            <span className="min-w-0 flex-1">
              <span className="flex items-center gap-2">
                <span className="text-[13px] font-medium">
                  {p.symbol}
                  {p.bot && <BotBadge />}
                </span>
                <SideBadge side={p.side} />
                <span className="num text-[13px]">{fmt(p.lots)}</span>
              </span>
              <span className="num mt-0.5 block truncate text-xs text-muted">
                {fmt(p.open_price, digitsOf(p.symbol))} → {fmt(p.current_price, digitsOf(p.symbol))}
              </span>
            </span>
            <span className={cn('num text-right text-[13px] font-medium', trendClass(trend(p.profit)))}>{fmtSigned(p.profit)}</span>
            <IconButton icon={X} label={`Đóng lệnh ${p.ticket}`} disabled={busy === p.ticket} onClick={() => run(p.ticket, onClose)} />
          </li>
        ))}
      </ul>
    );
  } else if (tab === 'hist' && mobile) {
    body = (
      <ul className="divide-y divide-line/60">
        {history!.map((h) => {
          const cb = clawbackOf(h.ticket);
          const status = webhookStatusOf(h);
          return (
            <li key={h.ticket} className="flex items-start gap-3 px-3 py-2.5">
              <span className="min-w-0 flex-1">
                <span className="flex items-center gap-2">
                  <span className="text-[13px] font-medium">
                    {h.symbol}
                    {h.bot && <BotBadge />}
                  </span>
                  <SideBadge side={h.side} />
                  <span className="num text-[13px]">{fmt(h.lots)}</span>
                </span>
                <span className="num mt-0.5 block text-xs text-muted">
                  {`#${h.ticket} · ${fmtTime(h.close_time)}`}
                </span>
                {IS_OPERATOR && (
                  <span className="mt-1 flex items-center gap-2">
                    <WebhookBadge status={status} error={h.webhook_error} />
                    {cb > 0 && <span className="num text-xs text-sell">Clawback −{fmt(cb)}</span>}
                  </span>
                )}
              </span>
              <span className="num text-right text-[13px]">
                {IS_OPERATOR && (
                  <span className="block font-medium">
                    <span className="text-xs font-normal text-muted">Rebate </span>
                    {fmt(h.rebate_amount)}
                  </span>
                )}
                <span className="block text-xs">
                  <span className="text-muted">P/L </span>
                  <span className={trendClass(trend(h.profit))}>{fmtSigned(h.profit)}</span>
                </span>
              </span>
              {canResend(h) && (
                <IconButton icon={Send} label={`Gửi lại webhook ${h.ticket}`} disabled={busy === h.ticket} onClick={() => run(h.ticket, onResend)} />
              )}
            </li>
          );
        })}
      </ul>
    );
  } else if (tab === 'pos') {
    body = (
      <table className="w-full min-w-[720px]">
        <thead className="sticky top-0 bg-surface">
          <tr className="border-b border-line">
            <th className={th}>Mã</th>
            <th className={th}>Chiều</th>
            <th className={cn(th, 'text-right')}>Lot</th>
            <th className={cn(th, 'text-right')}>Giá mở</th>
            <th className={cn(th, 'text-right')}>Giá hiện tại</th>
            <th className={cn(th, 'text-right')}>P/L ({currency})</th>
            <th className={cn(th, 'text-right')}>SL</th>
            <th className={cn(th, 'text-right')}>TP</th>
            <th className={th}>Mở lúc</th>
            <th className={cn(th, 'sticky right-0 w-10 bg-surface')}>
              <span className="sr-only">Đóng</span>
            </th>
          </tr>
        </thead>
        <tbody>
          {positions!.map((p) => {
            const d = digitsOf(p.symbol);
            return (
              <tr key={p.ticket} className="group border-b border-line/60 hover:bg-hover">
                <td className={cn(td, 'font-medium')}>
                  {p.symbol}
                  <span className="ml-1.5 text-xs font-normal text-muted">{`#${p.ticket}`}</span>
                  {p.bot && <BotBadge />}
                </td>
                <td className={td}>
                  <SideBadge side={p.side} />
                </td>
                <td className={cn(td, 'text-right')}>{fmt(p.lots)}</td>
                <td className={cn(td, 'text-right')}>{fmt(p.open_price, d)}</td>
                <td className={cn(td, 'text-right')}>{fmt(p.current_price, d)}</td>
                <td className={cn(td, 'text-right font-medium', trendClass(trend(p.profit)))}>{fmtSigned(p.profit)}</td>
                <td className={cn(td, 'text-right text-muted')}>{p.sl ? fmt(p.sl, d) : '—'}</td>
                <td className={cn(td, 'text-right text-muted')}>{p.tp ? fmt(p.tp, d) : '—'}</td>
                <td className={cn(td, 'text-muted')}>{fmtTime(p.open_time)}</td>
                <td className="sticky right-0 bg-surface px-2 py-1 group-hover:bg-[#21252d]">
                  <IconButton icon={X} label={`Đóng lệnh ${p.ticket}`} disabled={busy === p.ticket} onClick={() => run(p.ticket, onClose)} />
                </td>
              </tr>
            );
          })}
        </tbody>
      </table>
    );
  } else {
    body = (
      <table className="w-full min-w-[820px]">
        <thead className="sticky top-0 bg-surface">
          <tr className="border-b border-line">
            <th className={th}>Ticket</th>
            <th className={th}>Mã</th>
            <th className={th}>Chiều</th>
            <th className={cn(th, 'text-right')}>Lot</th>
            <th className={cn(th, 'text-right')}>P/L ({currency})</th>
            {IS_OPERATOR && <th className={cn(th, 'text-right')}>Rebate ({currency})</th>}
            {IS_OPERATOR && <th className={th}>Webhook</th>}
            <th className={cn(th, 'text-right')}>Mở → Đóng</th>
            <th className={th}>Đóng lúc</th>
            <th className={cn(th, 'sticky right-0 w-10 bg-surface')}>
              <span className="sr-only">Thao tác</span>
            </th>
          </tr>
        </thead>
        <tbody>
          {history!.map((h) => {
            const d = digitsOf(h.symbol);
            const cb = clawbackOf(h.ticket);
            const status = webhookStatusOf(h);
            return (
              <tr key={h.ticket} className="group border-b border-line/60 hover:bg-hover">
                <td className={cn(td, 'text-muted')}>{h.ticket}</td>
                <td className={cn(td, 'font-medium')}>
                  {h.symbol}
                  {h.bot && <BotBadge />}
                </td>
                <td className={td}>
                  <SideBadge side={h.side} />
                </td>
                <td className={cn(td, 'text-right')}>{fmt(h.lots)}</td>
                <td className={cn(td, 'text-right', trendClass(trend(h.profit)))}>{fmtSigned(h.profit)}</td>
                {IS_OPERATOR && (
                  <td className={cn(td, 'text-right font-medium')}>
                    {fmt(h.rebate_amount)}
                    {cb > 0 && <span className="block text-xs font-normal text-sell">Clawback −{fmt(cb)}</span>}
                  </td>
                )}
                {IS_OPERATOR && (
                  <td className={td}>
                    <WebhookBadge status={status} error={h.webhook_error} />
                  </td>
                )}
                <td className={cn(td, 'text-right text-muted')}>
                  {h.open_price ? `${fmt(h.open_price, d)} → ${fmt(h.close_price, d)}` : '—'}
                </td>
                <td className={cn(td, 'text-muted')}>{fmtTime(h.close_time)}</td>
                <td className="sticky right-0 bg-surface px-2 py-1 group-hover:bg-[#21252d]">
                  {canResend(h) && (
                    <IconButton icon={Send} label={`Gửi lại webhook ${h.ticket}`} disabled={busy === h.ticket} onClick={() => run(h.ticket, onResend)} />
                  )}
                </td>
              </tr>
            );
          })}
        </tbody>
      </table>
    );
  }

  return (
    <section className={cn('flex shrink-0 flex-col border-t border-line bg-surface', className ?? 'h-[264px]')}>
      <div className="scrollbar-clean flex h-10 shrink-0 items-center gap-1 overflow-x-auto border-b border-line px-2" role="tablist">
        {tabs.map(([key, label, n]) => (
          <button
            key={key}
            type="button"
            role="tab"
            aria-selected={key === tab}
            onClick={() => setTab(key)}
            className={cn(
              'relative inline-flex h-10 shrink-0 items-center gap-1.5 whitespace-nowrap px-2.5 text-[13px] sm:px-3',
              key === tab
                ? 'font-medium text-fg after:absolute after:inset-x-3 after:bottom-0 after:h-0.5 after:rounded-full after:bg-primary'
                : 'text-muted hover:text-fg',
            )}
          >
            {label}
            <span className="num rounded-full bg-surface-2 px-1.5 text-xs leading-4 text-muted">{n}</span>
          </button>
        ))}
        {tab === 'pos' && positions && positions.length > 0 && (
          <span className="ml-auto hidden shrink-0 whitespace-nowrap pr-3 text-xs text-muted xl:inline">
            Tổng P/L <b className={cn('num font-medium', trendClass(trend(totalPL)))}>{fmtSigned(totalPL)}</b>
          </span>
        )}
      </div>
      <div className="min-h-0 flex-1 overflow-auto">{body}</div>
    </section>
  );
};
