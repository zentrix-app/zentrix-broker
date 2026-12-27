import React, { useState } from 'react';
import { ChevronRight, Plus, Search, Sparkles, UserPlus, Users } from 'lucide-react';
import { Account, Client } from '../../types';
import { fmt, initials } from '../../lib/format';
import { Avatar, EmptyState, ErrorBanner, PrimaryButton, SecondaryButton } from '../ui';

interface Props {
  clients: Client[] | null;
  accounts: Account[];
  balances: Record<string, string>;
  offline: boolean;
  header: React.ReactNode;
  onPick: (client: Client, account: Account) => void;
  onSeed: () => Promise<void>;
  onCreateClient: () => void;
  onOpenAccount: (client: Client) => Promise<void>;
  onRetry: () => void;
}

const SeedAndCreate: React.FC<Pick<Props, 'onSeed' | 'onCreateClient'>> = ({ onSeed, onCreateClient }) => {
  const [busy, setBusy] = useState(false);
  return (
    <>
      <SecondaryButton
        disabled={busy}
        onClick={async () => {
          setBusy(true);
          try {
            await onSeed();
          } finally {
            setBusy(false);
          }
        }}
      >
        <Sparkles className="size-4" />
        {busy ? 'Đang seed…' : 'Seed dữ liệu mẫu'}
      </SecondaryButton>
      <PrimaryButton onClick={onCreateClient}>
        <UserPlus className="size-4" />
        Tạo client
      </PrimaryButton>
    </>
  );
};

export const UserPicker: React.FC<Props> = (p) => {
  const [q, setQ] = useState('');
  const [opening, setOpening] = useState<string | null>(null);
  const term = q.trim().toLowerCase();
  const list = (p.clients ?? []).filter(
    (c) => !term || [c.name, c.client_id, c.email].some((v) => v.toLowerCase().includes(term)),
  );

  let grid: React.ReactNode;
  if (p.clients === null) {
    grid = (
      <div className="grid grid-cols-1 gap-4 md:grid-cols-2 xl:grid-cols-3">
        {[1, 2, 3].map((i) => (
          <div key={i} className="rounded-xl border border-line bg-surface p-4">
            <div className="flex gap-3">
              <span className="sk size-10 rounded-full" />
              <span className="flex-1 space-y-2">
                <span className="sk block h-4 w-2/3" />
                <span className="sk block h-3 w-1/2" />
              </span>
            </div>
            <span className="sk mt-4 block h-12" />
          </div>
        ))}
      </div>
    );
  } else if (p.clients.length === 0) {
    grid = (
      <div className="rounded-xl border border-line bg-surface">
        <EmptyState icon={Users} title="Chưa có client nào" body="Seed bộ dữ liệu mẫu (Minh, Lan, Hùng) hoặc tạo client mới để bắt đầu giao dịch.">
          <div className="mt-2 flex gap-2">
            <SeedAndCreate onSeed={p.onSeed} onCreateClient={p.onCreateClient} />
          </div>
        </EmptyState>
      </div>
    );
  } else if (list.length === 0) {
    grid = (
      <div className="rounded-xl border border-line bg-surface">
        <EmptyState icon={Search} title="Không tìm thấy client" body={`Không có client nào khớp “${q}”. Thử tên, client_id hoặc email khác.`} />
      </div>
    );
  } else {
    grid = (
      <div className="grid grid-cols-1 gap-4 md:grid-cols-2 xl:grid-cols-3">
        {list.map((c) => {
          const accs = p.accounts.filter((a) => a.client_id === c.client_id);
          return (
            <article key={c.client_id} className="flex flex-col rounded-xl border border-line bg-surface">
              <div className="flex items-start gap-3 p-4 pb-3">
                <Avatar text={initials(c.name)} className="size-10 text-sm" />
                <div className="min-w-0 flex-1">
                  <h2 className="truncate text-sm font-semibold" title={c.name}>
                    {c.name}
                  </h2>
                  <p className="truncate text-xs text-muted">
                    {`${c.client_id} · ${c.email}`}
                  </p>
                  {(c.tier || c.is_partner || !c.email_verified) && (
                    <div className="mt-1.5 flex flex-wrap gap-1.5">
                      {c.tier && (
                        <span className="inline-flex h-5 items-center rounded-full bg-surface-2 px-2 text-xs font-medium">
                          {c.parent_client_id ? `${c.tier} · dưới ${c.parent_client_id}` : c.tier}
                        </span>
                      )}
                      {c.is_partner && (
                        <span className="inline-flex h-5 items-center rounded-full bg-primary/15 px-2 text-xs font-medium text-primary-text">
                          {c.partner_code ? `Partner · ${c.partner_code}` : 'Partner'}
                        </span>
                      )}
                      {!c.email_verified && (
                        <span className="inline-flex h-5 items-center rounded-full bg-warn/10 px-2 text-xs font-medium text-warn">Email chưa xác minh</span>
                      )}
                    </div>
                  )}
                </div>
              </div>
              <div className="flex-1 border-t border-line p-1.5">
                {accs.length === 0 ? (
                  <div className="flex items-center justify-between gap-3 px-3 py-2.5">
                    <span className="text-[13px] text-muted">Chưa có tài khoản</span>
                    <SecondaryButton
                      className="h-8"
                      disabled={opening === c.client_id}
                      onClick={async () => {
                        setOpening(c.client_id);
                        try {
                          await p.onOpenAccount(c);
                        } finally {
                          setOpening(null);
                        }
                      }}
                    >
                      <Plus className="size-4" />
                      Mở tài khoản
                    </SecondaryButton>
                  </div>
                ) : (
                  accs.map((a) => (
                    <button
                      key={a.account_number}
                      type="button"
                      onClick={() => p.onPick(c, a)}
                      className="group flex w-full items-center gap-3 rounded-lg px-3 py-2.5 text-left hover:bg-hover"
                    >
                      <span className="min-w-0 flex-1">
                        <span className="flex items-center gap-2">
                          <span className="num text-[13px] font-medium">{`#${a.account_number}`}</span>
                          {a.status === 'ARCHIVED' && (
                            <span className="rounded-full bg-surface-2 px-1.5 text-xs leading-4 text-muted">Đã lưu trữ</span>
                          )}
                        </span>
                        <span className="block text-xs text-muted">
                          {`${a.platform} · ${a.account_type === 'CENT' ? 'Cent' : 'Standard'} · ${a.currency}`}
                        </span>
                      </span>
                      <span className="num text-right text-[13px] font-medium">
                        {fmt(p.balances[a.account_number])}
                        <span className="block text-xs font-normal text-muted">{a.currency}</span>
                      </span>
                      <ChevronRight className="size-4 text-muted group-hover:text-fg" />
                    </button>
                  ))
                )}
              </div>
            </article>
          );
        })}
      </div>
    );
  }

  return (
    <div className="min-h-dvh bg-bg">
      {p.header}
      {p.offline && <ErrorBanner text="Không kết nối được broker-sim (127.0.0.1:9100). Kiểm tra `make run-sim` rồi thử lại." onRetry={p.onRetry} />}
      <div className="mx-auto max-w-6xl space-y-5 px-4 py-6 sm:px-6">
        <div>
          <h1 className="text-xl font-semibold">Chọn người giao dịch</h1>
          <p className="mt-1 text-pretty text-[13px] text-muted">Vào vai một client của sàn. Chọn tài khoản để mở terminal.</p>
        </div>
        <div className="flex flex-col gap-3 md:flex-row md:items-center">
          <label className="relative block md:w-72">
            <span className="pointer-events-none absolute left-2.5 top-1/2 -translate-y-1/2 text-muted">
              <Search className="size-4" />
            </span>
            <input
              type="search"
              value={q}
              onChange={(e) => setQ(e.target.value)}
              placeholder="Tìm theo tên, client_id, email"
              className="h-9 w-full rounded-lg border border-line bg-surface pl-8 pr-2 text-sm placeholder:text-muted"
            />
          </label>
          <div className="flex flex-wrap gap-2 md:ml-auto">
            <SeedAndCreate onSeed={p.onSeed} onCreateClient={p.onCreateClient} />
          </div>
        </div>
        {!(p.offline && p.clients === null) && grid}
      </div>
    </div>
  );
};
