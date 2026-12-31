import React, { useEffect, useState } from 'react';
import { Check, Copy, Pencil, RotateCcw, Send, TriangleAlert, Clock, Webhook } from 'lucide-react';
import { Delivery, DeliveryOutcome } from '../../types';
import { api } from '../../lib/api';
import { usePolling } from '../../lib/usePolling';
import { EmptyState, IconButton, PrimaryButton, SecondaryButton, cn } from '../ui';

const SOURCES: Record<string, string> = {
  terminal: 'Terminal',
  bot: 'Bot',
  sl: 'Chạm SL',
  tp: 'Chạm TP',
  close: 'Đóng lệnh',
  resend: 'Gửi lại',
  'push-all': 'Push all',
  seed: 'Seed',
  client: 'Tạo client',
  account: 'Mở tài khoản',
  trades: 'Sinh lệnh',
};

type Filter = 'ALL' | DeliveryOutcome;
const FILTERS: [Filter, string][] = [
  ['ALL', 'Tất cả'],
  ['DELIVERED', 'Đã gửi'],
  ['FAILED', 'Lỗi'],
  ['DROPPED', 'Rớt'],
];

const badgeBase = 'inline-flex h-5 shrink-0 items-center gap-1 whitespace-nowrap rounded-full px-2 text-xs font-medium';

const OutcomeBadge: React.FC<{ d: Delivery }> = ({ d }) => {
  if (d.outcome === 'DELIVERED')
    return (
      <span className={cn(badgeBase, 'bg-ok/10 text-ok')}>
        <Check className="size-3" />
        {`Đã gửi · ${d.status}`}
      </span>
    );
  if (d.outcome === 'DROPPED')
    return (
      <span className={cn(badgeBase, 'bg-warn/10 text-warn')} title="Giả lập rớt: không gửi, sao kê ngày sẽ bù">
        <Clock className="size-3" />
        Rớt
      </span>
    );
  return (
    <span className={cn(badgeBase, 'bg-danger/10 text-danger')} title={d.error}>
      <TriangleAlert className="size-3" />
      {d.status ? `Lỗi · ${d.status}` : 'Không kết nối'}
    </span>
  );
};

const time = (iso: string) => new Date(iso).toLocaleTimeString('vi-VN', { hour12: false });
const pretty = (v: unknown) => (v === undefined || v === null ? '' : JSON.stringify(v, null, 2));
const shellQuote = (s: string) => `'${s.replace(/'/g, `'\\''`)}'`;

/** curl that replays the exact signed request (signature is valid for 5 minutes). */
export function toCurl(d: Delivery): string {
  return [
    `curl -X POST ${shellQuote(d.url)}`,
    `  -H 'Content-Type: application/json'`,
    `  -H ${shellQuote(`X-Zentrix-Timestamp: ${d.timestamp}`)}`,
    `  -H ${shellQuote(`X-Zentrix-Signature: ${d.signature}`)}`,
    `  --data-binary ${shellQuote(d.request_raw)}`,
  ].join(' \\\n');
}

/** Copies text and flashes "Đã chép" on the button for a moment. */
function useCopy() {
  const [copied, setCopied] = useState<string | null>(null);
  const copy = async (key: string, text: string) => {
    await navigator.clipboard.writeText(text);
    setCopied(key);
    setTimeout(() => setCopied((c) => (c === key ? null : c)), 1500);
  };
  return { copied, copy };
}

const JsonBlock: React.FC<{ label: string; meta?: React.ReactNode; text: string; copyKey: string; copy: ReturnType<typeof useCopy> }> = ({
  label,
  meta,
  text,
  copyKey,
  copy,
}) => (
  <div className="min-w-0">
    <div className="mb-1.5 flex items-center justify-between gap-2">
      <p className="text-xs font-medium text-muted">
        {label}
        {meta}
      </p>
      {text && (
        <button
          type="button"
          onClick={() => copy.copy(copyKey, text)}
          className="inline-flex h-7 items-center gap-1.5 rounded-md px-2 text-xs text-muted hover:bg-hover hover:text-fg"
        >
          {copy.copied === copyKey ? <Check className="size-3.5" /> : <Copy className="size-3.5" />}
          {copy.copied === copyKey ? 'Đã chép' : 'Chép'}
        </button>
      )}
    </div>
    <pre className="max-h-72 overflow-auto rounded-lg border border-line bg-bg p-3 font-mono text-xs leading-5 text-fg">{text || '—'}</pre>
  </div>
);

export const WebhookInspector: React.FC = () => {
  const log = usePolling(api.webhooks, 2000);
  const [filter, setFilter] = useState<Filter>('ALL');
  const [selectedId, setSelectedId] = useState<string | null>(null);
  const [editing, setEditing] = useState(false);
  const [urlDraft, setUrlDraft] = useState('');
  const [urlError, setUrlError] = useState('');
  const [saving, setSaving] = useState(false);
  const copy = useCopy();

  const data = log.data;
  const all = data?.deliveries ?? [];
  const rows = filter === 'ALL' ? all : all.filter((d) => d.outcome === filter);
  const count = (f: Filter) => (f === 'ALL' ? all.length : all.filter((d) => d.outcome === f).length);
  const selected = all.find((d) => d.id === selectedId) ?? null;
  const isDefault = data ? data.webhook_url === data.default_webhook_url : true;

  useEffect(() => {
    if (!selectedId && rows.length) setSelectedId(rows[0].id);
  }, [rows, selectedId]);

  const saveUrl = async (url: string) => {
    setSaving(true);
    setUrlError('');
    try {
      await api.setWebhookURL(url);
      await log.reload();
      setEditing(false);
    } catch (e) {
      setUrlError(e instanceof Error && /http/.test(e.message) ? 'URL phải bắt đầu bằng http:// hoặc https://' : 'Không lưu được URL.');
    } finally {
      setSaving(false);
    }
  };

  return (
    <section className="rounded-xl border border-line bg-surface text-fg">
      <div className="flex flex-wrap items-baseline justify-between gap-2 border-b border-line px-4 py-3">
        <h2 className="text-base font-semibold">Webhook gửi sang Zentrix</h2>
        <p className="text-xs text-muted">Ký HMAC-SHA256 · giữ 200 lần gửi gần nhất, mất khi khởi động lại broker-sim</p>
      </div>

      {/* Webhook URL */}
      <div className="border-b border-line px-4 py-3">
        <p className="mb-1.5 text-xs text-muted">Webhook URL</p>
        {editing ? (
          <form
            className="flex flex-col gap-2 sm:flex-row sm:items-center"
            onSubmit={(e) => {
              e.preventDefault();
              saveUrl(urlDraft.trim());
            }}
          >
            <input
              autoFocus
              value={urlDraft}
              onChange={(e) => setUrlDraft(e.target.value)}
              aria-label="Webhook URL"
              className="h-9 min-w-0 flex-1 rounded-lg border border-line bg-bg px-2.5 font-mono text-[13px]"
            />
            <div className="flex gap-2">
              <PrimaryButton type="submit" disabled={saving}>
                {saving ? 'Đang lưu…' : 'Lưu'}
              </PrimaryButton>
              <SecondaryButton onClick={() => setEditing(false)}>Huỷ</SecondaryButton>
            </div>
          </form>
        ) : (
          <div className="flex min-w-0 items-center gap-2">
            <code className="min-w-0 truncate font-mono text-[13px]" title={data?.webhook_url}>
              {data?.webhook_url ?? '—'}
            </code>
            {data && (
              <span className={cn(badgeBase, isDefault ? 'bg-surface-2 text-muted' : 'bg-primary/15 text-primary-text')}>
                {isDefault ? 'Mặc định' : 'Đã đổi'}
              </span>
            )}
            <div className="ml-auto flex shrink-0 items-center gap-1">
              <IconButton
                icon={copy.copied === 'url' ? Check : Copy}
                label="Sao chép URL"
                disabled={!data}
                onClick={() => data && copy.copy('url', data.webhook_url)}
              />
              {!isDefault && (
                <IconButton icon={RotateCcw} label="Về URL mặc định (SIM_WEBHOOK_URL)" disabled={saving} onClick={() => saveUrl('')} />
              )}
              <SecondaryButton
                className="h-8"
                disabled={!data}
                onClick={() => {
                  setUrlDraft(data?.webhook_url ?? '');
                  setUrlError('');
                  setEditing(true);
                }}
              >
                <Pencil className="size-4" />
                Đổi URL
              </SecondaryButton>
            </div>
          </div>
        )}
        {urlError && (
          <p role="alert" className="mt-2 text-xs text-danger">
            {urlError}
          </p>
        )}
        {!isDefault && !editing && data && <p className="mt-1.5 truncate text-xs text-muted">{`Mặc định: ${data.default_webhook_url}`}</p>}
      </div>

      {/* Filters */}
      <div className="scrollbar-clean flex h-10 items-center gap-1 overflow-x-auto border-b border-line px-2" role="tablist">
        {FILTERS.map(([key, label]) => (
          <button
            key={key}
            type="button"
            role="tab"
            aria-selected={key === filter}
            onClick={() => {
              setFilter(key);
              setSelectedId(null);
            }}
            className={cn(
              'relative inline-flex h-10 shrink-0 items-center gap-1.5 whitespace-nowrap px-3 text-[13px]',
              key === filter
                ? 'font-medium text-fg after:absolute after:inset-x-3 after:bottom-0 after:h-0.5 after:rounded-full after:bg-primary'
                : 'text-muted hover:text-fg',
            )}
          >
            {label}
            <span className="num rounded-full bg-surface-2 px-1.5 text-xs leading-4 text-muted">{count(key)}</span>
          </button>
        ))}
        <span className="ml-auto hidden shrink-0 items-center gap-1.5 pr-3 text-xs text-muted sm:inline-flex">
          <span className={cn('size-1.5 rounded-full', log.error ? 'bg-danger' : 'bg-ok')} />
          {log.error ? 'Mất kết nối broker-sim' : 'Tự cập nhật mỗi 2 giây'}
        </span>
      </div>

      {/* List + detail */}
      {log.loading && !data ? (
        <div className="grid gap-2 p-4">
          {[1, 2, 3, 4].map((i) => (
            <span key={i} className="sk h-6" />
          ))}
        </div>
      ) : rows.length === 0 ? (
        <EmptyState
          icon={Webhook}
          title={all.length ? 'Không có lần gửi nào khớp bộ lọc' : 'Chưa gửi webhook nào'}
          body={all.length ? 'Chọn bộ lọc khác để xem các lần gửi còn lại.' : 'Đặt và đóng một lệnh ở Terminal, bật Auto trade hoặc bấm Push all, các lần gửi sẽ hiện ở đây.'}
        />
      ) : (
        <div className="grid lg:grid-cols-[minmax(0,1fr)_minmax(0,1fr)]">
          <div className="max-h-[560px] min-w-0 overflow-auto border-line lg:border-r">
            <table className="w-full min-w-[520px]">
              <thead className="sticky top-0 bg-surface">
                <tr className="border-b border-line text-left text-xs text-muted">
                  <th className="px-3 py-2 font-medium">Thời gian</th>
                  <th className="px-3 py-2 font-medium">Nguồn</th>
                  <th className="px-3 py-2 font-medium">Sự kiện</th>
                  <th className="px-3 py-2 font-medium">Ticket</th>
                  <th className="px-3 py-2 font-medium">Kết quả</th>
                  <th className="px-3 py-2 text-right font-medium">ms</th>
                </tr>
              </thead>
              <tbody>
                {rows.map((d) => {
                  const current = d.id === selected?.id;
                  const tickets = d.tickets ?? [];
                  return (
                    <tr
                      key={d.id}
                      onClick={() => setSelectedId(d.id)}
                      aria-selected={current}
                      className={cn(
                        'cursor-pointer border-b border-line/60 text-[13px] hover:bg-hover',
                        current && 'bg-selected shadow-[inset_2px_0_0_rgb(var(--primary))]',
                      )}
                    >
                      <td className="num whitespace-nowrap px-3 py-2 text-muted">{time(d.time)}</td>
                      <td className="whitespace-nowrap px-3 py-2">{SOURCES[d.source] ?? d.source}</td>
                      <td className="whitespace-nowrap px-3 py-2 font-mono text-xs">{d.event_types.join(', ')}</td>
                      <td className="num whitespace-nowrap px-3 py-2 text-muted">
                        {tickets.length ? `${tickets[0]}${tickets.length > 1 ? ` +${tickets.length - 1}` : ''}` : '—'}
                      </td>
                      <td className="px-3 py-2">
                        <OutcomeBadge d={d} />
                      </td>
                      <td className="num whitespace-nowrap px-3 py-2 text-right text-muted">{d.outcome === 'DROPPED' ? '—' : d.duration_ms}</td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>

          <div className="min-w-0 border-t border-line p-4 lg:border-t-0">
            {selected ? (
              <div className="space-y-4">
                <div className="flex flex-wrap items-center gap-2">
                  <OutcomeBadge d={selected} />
                  <span className="text-[13px] font-medium">{SOURCES[selected.source] ?? selected.source}</span>
                  <span className="num text-xs text-muted">{`${time(selected.time)} · ${selected.id}`}</span>
                  <SecondaryButton
                    className="ml-auto h-8"
                    disabled={selected.outcome === 'DROPPED'}
                    title={selected.outcome === 'DROPPED' ? 'Webhook này không được gửi nên không có chữ ký' : 'Chữ ký chỉ hợp lệ 5 phút sau lúc gửi'}
                    onClick={() => copy.copy('curl', toCurl(selected))}
                  >
                    {copy.copied === 'curl' ? <Check className="size-4" /> : <Send className="size-4" />}
                    {copy.copied === 'curl' ? 'Đã chép' : 'Sao chép lệnh curl'}
                  </SecondaryButton>
                </div>

                <div className="rounded-lg border border-line bg-bg p-3 font-mono text-xs leading-5">
                  <p className="truncate">
                    <span className="text-primary-text">POST</span> {selected.url}
                  </p>
                  <p className="text-muted">Content-Type: application/json</p>
                  <p className="truncate text-muted">{`X-Zentrix-Timestamp: ${selected.timestamp ?? '— (không gửi)'}`}</p>
                  <p className="truncate text-muted" title={selected.signature}>{`X-Zentrix-Signature: ${selected.signature ?? '— (không gửi)'}`}</p>
                </div>

                <JsonBlock label="Request body" text={pretty(selected.request)} copyKey="req" copy={copy} />
                <JsonBlock
                  label="Response"
                  meta={selected.status ? <span className="num ml-1.5 text-fg">{`HTTP ${selected.status}`}</span> : null}
                  text={selected.response !== undefined ? pretty(selected.response) : selected.error ?? (selected.outcome === 'DROPPED' ? 'Không gửi (giả lập rớt webhook).' : '')}
                  copyKey="res"
                  copy={copy}
                />
              </div>
            ) : (
              <p className="py-10 text-center text-[13px] text-muted">Chọn một dòng để xem request và response.</p>
            )}
          </div>
        </div>
      )}
    </section>
  );
};
