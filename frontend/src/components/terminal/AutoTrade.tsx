import React, { useEffect, useState } from 'react';
import { Account, BotConfig, BotSettings } from '../../types';
import { api } from '../../lib/api';
import { fmt } from '../../lib/format';
import { INSTRUMENTS } from '../../lib/instruments';
import { IS_OPERATOR } from '../../lib/mode';
import { Switch, cn } from '../ui';

interface Draft {
  interval_sec: string;
  hold_sec: string;
  min_lots: string;
  max_lots: string;
  max_open: string;
  drop_rate: string;
  symbols: string[];
}

const toDraft = (b: BotConfig): Draft => ({
  interval_sec: String(b.interval_sec),
  hold_sec: String(b.hold_sec),
  min_lots: Number(b.min_lots).toFixed(2),
  max_lots: Number(b.max_lots).toFixed(2),
  max_open: String(b.max_open),
  drop_rate: String(b.drop_rate),
  symbols: b.symbols,
});

const BOT_ERRORS: Record<string, string> = {
  INSUFFICIENT_MARGIN: 'Lần mở gần nhất bị từ chối: không đủ margin trống.',
  ACCOUNT_ARCHIVED: 'Tài khoản đã lưu trữ, bot không mở lệnh được.',
};

// The server refuses a customer's bot that trades more often.
const MIN_INTERVAL = IS_OPERATOR ? 2 : 10;

/** Checks the draft; returns settings or a Vietnamese error. */
function parse(d: Draft, enabled: boolean): BotSettings | string {
  const int = (v: string) => (/^\d+$/.test(v.trim()) ? Number(v) : NaN);
  const interval = int(d.interval_sec);
  const hold = int(d.hold_sec);
  const maxOpen = int(d.max_open);
  const drop = int(d.drop_rate);
  const minL = Number(d.min_lots);
  const maxL = Number(d.max_lots);
  if (!(interval >= MIN_INTERVAL && interval <= 3600)) return `Mở lệnh mỗi: từ ${MIN_INTERVAL} đến 3600 giây.`;
  if (!(hold >= 5 && hold <= 86400)) return 'Giữ lệnh: từ 5 đến 86400 giây.';
  if (!(minL >= 0.01 && maxL <= 100 && minL <= maxL)) return 'Lot từ 0.01 đến 100, số đầu không lớn hơn số sau.';
  if (!(maxOpen >= 1 && maxOpen <= 20)) return 'Tối đa lệnh mở: từ 1 đến 20.';
  if (!(drop >= 0 && drop <= 100)) return 'Rớt webhook: từ 0 đến 100%.';
  if (d.symbols.length === 0) return 'Chọn ít nhất một mã.';
  return {
    enabled,
    interval_sec: interval,
    hold_sec: hold,
    min_lots: minL.toFixed(2),
    max_lots: maxL.toFixed(2),
    max_open: maxOpen,
    drop_rate: drop,
    symbols: d.symbols,
  };
}

const Field: React.FC<{ label: string; value: string; disabled: boolean; onChange: (v: string) => void }> = ({ label, value, disabled, onChange }) => (
  <label className="block min-w-0">
    <span className="mb-1.5 block truncate text-xs text-muted">{label}</span>
    <input
      value={value}
      disabled={disabled}
      inputMode="decimal"
      onChange={(e) => onChange(e.target.value.replace(',', '.'))}
      className="num h-8 w-full rounded-lg border border-line bg-bg px-2.5 text-[13px] disabled:text-muted"
    />
  </label>
);

interface Props {
  account: Account;
  bot: BotConfig | undefined;
  disabled: boolean;
  onSaved: () => void | Promise<void>;
}

export const AutoTrade: React.FC<Props> = ({ account, bot, disabled, onSaved }) => {
  const [draft, setDraft] = useState<Draft | null>(null);
  const [busy, setBusy] = useState(false);
  // Shown on the switch while the save is in flight, so the click answers at once.
  const [pending, setPending] = useState<boolean | null>(null);
  const [error, setError] = useState('');
  const running = Boolean(bot?.enabled);

  // Take the server settings once they load, and again whenever the bot is running (fields are locked then).
  useEffect(() => {
    if (bot && (!draft || running)) setDraft(toDraft(bot));
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [bot, running]);

  const set = (k: keyof Draft) => (v: string) => setDraft((d) => (d ? { ...d, [k]: v } : d));
  const toggleSymbol = (sym: string) =>
    setDraft((d) => (d ? { ...d, symbols: d.symbols.includes(sym) ? d.symbols.filter((x) => x !== sym) : [...d.symbols, sym] } : d));

  const toggle = async (on: boolean) => {
    if (!draft) return;
    const settings = parse(draft, on);
    if (typeof settings === 'string') {
      setError(settings);
      return;
    }
    setBusy(true);
    setPending(on);
    setError('');
    try {
      await api.setBot(account.account_number, settings);
      await onSaved();
    } catch (e) {
      setError(e instanceof Error ? e.message : 'Không lưu được cấu hình bot.');
    } finally {
      setBusy(false);
      setPending(null);
    }
  };

  const locked = running || busy || disabled;
  const lastError = bot?.last_error ? BOT_ERRORS[bot.last_error] ?? `Lần mở gần nhất bị từ chối: ${bot.last_error}` : '';

  return (
    <section className="border-t border-line p-4">
      <label className="flex cursor-pointer items-start justify-between gap-3">
        <span className="min-w-0">
          <span className="block text-sm font-semibold">Auto trade</span>
          {running && bot ? (
            <span className="num mt-0.5 flex items-center gap-1.5 whitespace-nowrap text-xs text-ok" title="Đang chạy">
              <span className="size-1.5 shrink-0 animate-pulse rounded-full bg-ok" />
              {IS_OPERATOR ? `${bot.trades} lệnh · rebate ${fmt(bot.rebate)} ${account.currency}` : `Đang chạy · ${bot.trades} lệnh`}
            </span>
          ) : (
            <span className="mt-0.5 block text-xs text-muted">Bot tự mở lệnh ngẫu nhiên, giữ một lúc rồi đóng</span>
          )}
        </span>
        <Switch checked={pending ?? running} disabled={!draft || busy || (disabled && !running)} label="Bật auto trade" onChange={toggle} />
      </label>

      {lastError && running && <p className="mt-2 rounded-lg bg-warn/10 px-2.5 py-1.5 text-xs text-warn">{lastError}</p>}
      {error && (
        <p role="alert" className="mt-2 rounded-lg bg-danger/10 px-2.5 py-1.5 text-xs text-danger">
          {error}
        </p>
      )}

      {draft ? (
        <>
          <div className="mt-3 grid grid-cols-2 gap-2">
            <Field label="Mở lệnh mỗi (giây)" value={draft.interval_sec} disabled={locked} onChange={set('interval_sec')} />
            <Field label="Giữ lệnh (giây)" value={draft.hold_sec} disabled={locked} onChange={set('hold_sec')} />
            <Field label="Lot từ" value={draft.min_lots} disabled={locked} onChange={set('min_lots')} />
            <Field label="Lot đến" value={draft.max_lots} disabled={locked} onChange={set('max_lots')} />
            <Field label="Tối đa lệnh mở" value={draft.max_open} disabled={locked} onChange={set('max_open')} />
            {IS_OPERATOR && <Field label="Rớt webhook (%)" value={draft.drop_rate} disabled={locked} onChange={set('drop_rate')} />}
          </div>
          <p className="mb-1.5 mt-3 text-xs text-muted">Mã giao dịch</p>
          <div className="flex flex-wrap gap-1.5" role="group" aria-label="Mã giao dịch của bot">
            {Object.keys(INSTRUMENTS).map((sym) => {
              const on = draft.symbols.includes(sym);
              return (
                <button
                  key={sym}
                  type="button"
                  aria-pressed={on}
                  disabled={locked}
                  onClick={() => toggleSymbol(sym)}
                  className={cn(
                    'inline-flex h-7 items-center rounded-md border px-2 text-xs font-medium disabled:cursor-not-allowed',
                    on ? 'border-primary/50 bg-primary/15 text-primary-text' : 'border-line text-muted enabled:hover:text-fg',
                    locked && 'opacity-60',
                  )}
                >
                  {sym}
                </button>
              );
            })}
          </div>
          <p className="mt-3 text-pretty text-xs text-muted">
            {running
              ? 'Tắt bot để chỉnh thông số. Lệnh bot đang mở vẫn tự đóng đúng giờ.'
              : 'Thời gian giữ mỗi lệnh dao động 50–150% số giây đã đặt. Bot chạy trên máy chủ, đóng tab vẫn chạy.'}
          </p>
        </>
      ) : (
        <div className="mt-3 grid grid-cols-2 gap-2">
          {[1, 2, 3, 4].map((i) => (
            <span key={i} className="sk h-8" />
          ))}
        </div>
      )}
    </section>
  );
};
