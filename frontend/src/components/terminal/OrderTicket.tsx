import React, { useState } from 'react';
import { Minus, Plus } from 'lucide-react';
import { Account, Quote, Side } from '../../types';
import { api, ApiError } from '../../lib/api';
import { INSTRUMENTS, expectedRebate, marginRequired, pipValue } from '../../lib/instruments';
import { fmt } from '../../lib/format';
import { IS_OPERATOR } from '../../lib/mode';
import { Switch, cn } from '../ui';

const ERRORS: Record<string, string> = {
  INSUFFICIENT_MARGIN: 'Không đủ margin trống cho khối lượng này.',
  INVALID_SL: 'Cắt lỗ phải thấp hơn giá khi Buy, cao hơn giá khi Sell.',
  INVALID_TP: 'Chốt lời phải cao hơn giá khi Buy, thấp hơn giá khi Sell.',
  INVALID_LOTS: 'Khối lượng từ 0.01 đến 100, tối đa 2 chữ số thập phân.',
  ACCOUNT_ARCHIVED: 'Tài khoản đã lưu trữ, không đặt lệnh được.',
  NETWORK: 'Không kết nối được máy chủ của sàn.',
};

export const orderErrorText = (e: unknown) =>
  (e instanceof ApiError && e.code && ERRORS[e.code]) || (e instanceof Error ? e.message : 'Đặt lệnh thất bại.');

/** Lot stepper: steps of 0.01, clamped to 0.01..100. */
export const LotInput: React.FC<{ value: string; onChange: (v: string) => void; className?: string }> = ({ value, onChange, className }) => {
  const step = (d: number) => onChange(Math.min(100, Math.max(0.01, (Number(value) || 0) + d)).toFixed(2));
  return (
    <div className={cn('flex h-9 items-center rounded-lg border border-line bg-bg', className)}>
      <button type="button" aria-label="Giảm" onClick={() => step(-0.01)} className="inline-flex size-9 items-center justify-center text-muted hover:text-fg">
        <Minus className="size-4" />
      </button>
      <input
        value={value}
        onChange={(e) => onChange(e.target.value.replace(',', '.'))}
        onBlur={() => onChange((Number(value) || 0.01).toFixed(2))}
        inputMode="decimal"
        aria-label="Khối lượng (lot)"
        className="num h-full min-w-0 flex-1 bg-transparent text-center text-sm font-medium"
      />
      <button type="button" aria-label="Tăng" onClick={() => step(0.01)} className="inline-flex size-9 items-center justify-center text-muted hover:text-fg">
        <Plus className="size-4" />
      </button>
    </div>
  );
};

interface Props {
  account: Account;
  symbol: string;
  quote: Quote | undefined;
  disabled: boolean;
  dropWebhook: boolean;
  onDropWebhookChange: (v: boolean) => void;
  onOpened: () => void;
}

export const OrderTicket: React.FC<Props> = ({ account, symbol, quote, disabled, dropWebhook, onDropWebhookChange, onOpened }) => {
  const [lots, setLots] = useState('1.00');
  const [sl, setSl] = useState('');
  const [tp, setTp] = useState('');
  const [busy, setBusy] = useState<Side | null>(null);
  const [error, setError] = useState('');
  const digits = quote?.digits ?? INSTRUMENTS[symbol]?.digits ?? 2;
  const lotNum = Number(lots) || 0;
  const ask = Number(quote?.ask ?? 0);
  const spread = quote ? Number(quote.ask) - Number(quote.bid) : 0;
  const cur = account.currency;
  const archived = account.status !== 'ACTIVE';

  const place = async (side: Side) => {
    setBusy(side);
    setError('');
    try {
      await api.openPosition({
        account_number: account.account_number,
        symbol,
        side,
        lots: lotNum.toFixed(2),
        sl: sl.trim() || undefined,
        tp: tp.trim() || undefined,
      });
      setSl('');
      setTp('');
      onOpened();
    } catch (e) {
      setError(orderErrorText(e));
    } finally {
      setBusy(null);
    }
  };

  const blocked = disabled || archived || !quote || busy !== null;

  return (
    <div className="p-4">
      <div className="mb-3 flex items-center justify-between">
        <h2 className="text-sm font-semibold">Đặt lệnh</h2>
        <span className="text-xs text-muted">{symbol}</span>
      </div>
      <div className="grid grid-cols-2 gap-2">
        <button
          type="button"
          disabled={blocked}
          onClick={() => place('SELL')}
          className="flex flex-col items-start rounded-lg bg-sell-btn px-3 py-2 text-white hover:brightness-110 disabled:opacity-40"
        >
          <span className="text-xs leading-4 opacity-90">{busy === 'SELL' ? 'Đang đặt…' : 'Sell'}</span>
          <span className="num text-base font-semibold leading-6">{fmt(quote?.bid, digits)}</span>
        </button>
        <button
          type="button"
          disabled={blocked}
          onClick={() => place('BUY')}
          className="flex flex-col items-end rounded-lg bg-buy-btn px-3 py-2 text-white hover:brightness-110 disabled:opacity-40"
        >
          <span className="text-xs leading-4 opacity-90">{busy === 'BUY' ? 'Đang đặt…' : 'Buy'}</span>
          <span className="num text-base font-semibold leading-6">{fmt(quote?.ask, digits)}</span>
        </button>
      </div>
      <p className="num mt-1.5 text-center text-xs text-muted">Spread {quote ? fmt(spread, digits) : '—'}</p>
      {(error || archived) && (
        <p role="alert" className="mt-2 rounded-lg bg-danger/10 px-2.5 py-1.5 text-xs text-danger">
          {archived ? ERRORS.ACCOUNT_ARCHIVED : error}
        </p>
      )}

      <label className="mt-3 block">
        <span className="mb-1.5 block text-xs text-muted">Khối lượng (lot)</span>
        <LotInput value={lots} onChange={setLots} />
      </label>
      <div className="mt-3 grid grid-cols-2 gap-2">
        <label className="block">
          <span className="mb-1.5 block text-xs text-muted">Cắt lỗ (SL)</span>
          <input
            value={sl}
            onChange={(e) => setSl(e.target.value.replace(',', '.'))}
            placeholder="Không đặt"
            inputMode="decimal"
            className="num h-9 w-full rounded-lg border border-line bg-bg px-2.5 text-sm placeholder:text-muted"
          />
        </label>
        <label className="block">
          <span className="mb-1.5 block text-xs text-muted">Chốt lời (TP)</span>
          <input
            value={tp}
            onChange={(e) => setTp(e.target.value.replace(',', '.'))}
            placeholder="Không đặt"
            inputMode="decimal"
            className="num h-9 w-full rounded-lg border border-line bg-bg px-2.5 text-sm placeholder:text-muted"
          />
        </label>
      </div>
      <dl className="mt-4 grid gap-1.5 text-[13px]">
        <div className="flex justify-between gap-3">
          <dt className="text-muted">Margin cần</dt>
          <dd className="num">
            {quote ? `${fmt(marginRequired(symbol, lotNum, ask, cur))} ${cur}` : '—'}
          </dd>
        </div>
        <div className="flex justify-between gap-3">
          <dt className="text-muted">Giá trị pip</dt>
          <dd className="num">
            {quote ? `${fmt(pipValue(symbol, lotNum, ask, cur))} ${cur}` : '—'}
          </dd>
        </div>
        {IS_OPERATOR && (
          <div className="flex justify-between gap-3">
            <dt className="text-muted">Rebate dự kiến</dt>
            <dd className="num font-medium">
              {`${fmt(expectedRebate(lotNum, cur))} ${cur}`}
            </dd>
          </div>
        )}
      </dl>
      {IS_OPERATOR && (
        <label className="mt-4 flex cursor-pointer items-start gap-2.5 border-t border-line pt-3">
          <Switch checked={dropWebhook} onChange={onDropWebhookChange} />
          <span className="min-w-0">
            <span className="block text-[13px]">Giả lập rớt webhook</span>
            <span className="block text-xs text-muted">Lệnh đóng không gửi webhook, sao kê ngày sẽ bù</span>
          </span>
        </label>
      )}
    </div>
  );
};
