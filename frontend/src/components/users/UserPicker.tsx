import React, { useMemo, useState } from 'react';
import { ChevronRight, Plus, RotateCcw, Search, Trash2, UserPlus, Users } from 'lucide-react';
import { Account, Client } from '../../types';
import { Place } from './TierFields';
import { fmt, initials } from '../../lib/format';
import { Avatar, EmptyState, ErrorBanner, IconButton, PrimaryButton, SecondaryButton } from '../ui';
import { ConfirmErase } from './ConfirmErase';

interface Props {
  clients: Client[] | null;
  accounts: Account[];
  balances: Record<string, string>;
  offline: boolean;
  /** Zentrix did not take the last change; onResend sends everything again. */
  unsent: boolean;
  onResend: () => void;
  header: React.ReactNode;
  onPick: (client: Client, account: Account) => void;
  onCreateClient: (place: Place) => void;
  onOpenAccount: (client: Client) => Promise<void>;
  onDeleteClient: (client: Client) => Promise<void>;
  onResetAccount: (account: Account) => Promise<void>;
  onRetry: () => void;
}

const CreateButton: React.FC<{ onClick: () => void }> = ({ onClick }) => (
  <PrimaryButton onClick={onClick}>
    <UserPlus className="size-4" />
    Tạo F0
  </PrimaryButton>
);

interface Branch {
  key: string;
  title: string;
  people: Client[];
}

/** One group per F0: himself, then each F1 followed by his F2s, then his own F2s. Everybody else comes last. */
function branches(clients: Client[]): Branch[] {
  const under = (id: string, tier: string) => clients.filter((c) => c.tier === tier && c.parent_client_id === id);
  const placed = new Set<string>();
  const groups = clients
    .filter((c) => c.tier === 'F0')
    .map((f0) => {
      const f1s = under(f0.client_id, 'F1');
      const people = [f0, ...f1s.flatMap((f1) => [f1, ...under(f1.client_id, 'F2')]), ...under(f0.client_id, 'F2')];
      people.forEach((c) => placed.add(c.client_id));
      return { key: f0.client_id, title: `Nhánh ${f0.name} · ${f1s.length} F1 · ${people.length - f1s.length - 1} F2`, people };
    });
  const rest = clients.filter((c) => !placed.has(c.client_id));
  return rest.length > 0 ? [...groups, { key: '', title: 'Chưa thuộc F0 nào', people: rest }] : groups;
}

export const UserPicker: React.FC<Props> = (p) => {
  const [q, setQ] = useState('');
  const [opening, setOpening] = useState<string | null>(null);
  const [erasing, setErasing] = useState<{ client: Client; account?: Account } | null>(null);
  const term = q.trim().toLowerCase();
  const tree = useMemo(() => branches(p.clients ?? []), [p.clients]);
  const groups = tree
    .map((g) => ({ ...g, people: g.people.filter((c) => !term || [c.name, c.client_id, c.email].some((v) => v.toLowerCase().includes(term))) }))
    .filter((g) => g.people.length > 0);
  const createF0 = () => p.onCreateClient({ tier: 'F0', parent: '' });

  const nameOf = (id: string) => p.clients?.find((c) => c.client_id === id)?.name ?? id;

  const card = (c: Client) => {
    const accs = p.accounts.filter((a) => a.client_id === c.client_id);
    return (
      <article key={c.client_id} className="flex flex-col rounded-xl border border-line bg-surface">
        <div className="flex items-start gap-3 p-4 pb-3">
          <Avatar text={initials(c.name)} className="size-10 text-sm" />
          <div className="min-w-0 flex-1">
            <h3 className="truncate text-sm font-semibold" title={c.name}>
              {c.name}
            </h3>
            <p className="truncate text-xs text-muted">
              {`${c.client_id} · ${c.email}`}
            </p>
            {(c.tier || c.is_partner || !c.email_verified) && (
              <div className="mt-1.5 flex flex-wrap gap-1.5">
                {c.tier && (
                  <span className="inline-flex h-5 items-center rounded-full bg-surface-2 px-2 text-xs font-medium" title={c.parent_client_id}>
                    {c.parent_client_id ? `${c.tier} · dưới ${nameOf(c.parent_client_id)}` : c.tier}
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
          <IconButton icon={Trash2} label={`Xoá ${c.name}`} className="hover:text-danger" onClick={() => setErasing({ client: c })} />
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
              <div key={a.account_number} className="flex items-center gap-1">
                <button
                  type="button"
                  onClick={() => p.onPick(c, a)}
                  className="group flex min-w-0 flex-1 items-center gap-3 rounded-lg px-3 py-2.5 text-left hover:bg-hover"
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
                <IconButton icon={RotateCcw} label={`Reset tài khoản #${a.account_number}`} onClick={() => setErasing({ client: c, account: a })} />
              </div>
            ))
          )}
        </div>
        {(c.tier === 'F0' || c.tier === 'F1') && (
          <div className="flex gap-2 border-t border-line p-3">
            {(c.tier === 'F0' ? (['F1', 'F2'] as const) : (['F2'] as const)).map((tier) => (
              <SecondaryButton
                key={tier}
                className="h-8"
                aria-label={`Tạo ${tier} dưới ${c.name}`}
                onClick={() => p.onCreateClient({ tier, parent: c.client_id })}
              >
                <Plus className="size-4" />
                {`Tạo ${tier}`}
              </SecondaryButton>
            ))}
          </div>
        )}
      </article>
    );
  };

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
        <EmptyState icon={Users} title="Chưa có client nào" body="Khách tự đăng ký bằng email ở trang của sàn, hoặc bạn tạo giúp họ ở đây.">
          <div className="mt-2">
            <CreateButton onClick={createF0} />
          </div>
        </EmptyState>
      </div>
    );
  } else if (groups.length === 0) {
    grid = (
      <div className="rounded-xl border border-line bg-surface">
        <EmptyState icon={Search} title="Không tìm thấy client" body={`Không có client nào khớp “${q}”. Thử tên, client_id hoặc email khác.`} />
      </div>
    );
  } else {
    grid = (
      <div className="space-y-8">
        {groups.map((g) => (
          <section key={g.key} aria-label={g.title}>
            <h2 className="mb-3 text-sm font-semibold">{g.title}</h2>
            <div className="grid grid-cols-1 gap-4 md:grid-cols-2 xl:grid-cols-3">
              {g.people.map(card)}
            </div>
          </section>
        ))}
      </div>
    );
  }

  return (
    <div className="min-h-dvh bg-bg">
      {p.header}
      {p.offline && <ErrorBanner text="Không kết nối được máy chủ của sàn." onRetry={p.onRetry} />}
      {p.unsent && !p.offline && <ErrorBanner text="Đã lưu ở sàn nhưng Zentrix chưa nhận được. Bấm Thử lại để gửi lại toàn bộ." onRetry={p.onResend} />}
      <div className="mx-auto max-w-6xl space-y-5 px-4 py-6 sm:px-6">
        <div>
          <h1 className="text-xl font-semibold">Khách của sàn</h1>
          <p className="mt-1 text-pretty text-[13px] text-muted">Chọn tài khoản của một khách để xem và thao tác thay họ.</p>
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
            <CreateButton onClick={createF0} />
          </div>
        </div>
        {!(p.offline && p.clients === null) && grid}
      </div>
      {erasing?.account && (
        <ConfirmErase
          title={`Reset tài khoản #${erasing.account.account_number}?`}
          body={`Lệnh đang mở, lịch sử lệnh và bot của tài khoản sẽ mất, số dư về như lúc mới mở. Bên Zentrix, các lệnh này và phần hoa hồng F0, F1, F2 nhận từ chúng cũng bị xoá. Không khôi phục được.`}
          action="Reset tài khoản"
          onConfirm={() => p.onResetAccount(erasing.account!)}
          onClose={() => setErasing(null)}
        />
      )}
      {erasing && !erasing.account && (
        <ConfirmErase
          title={`Xoá ${erasing.client.name}?`}
          body={`Khách, mọi tài khoản, lệnh và phiên đăng nhập sẽ mất. Bên Zentrix, hồ sơ, ví, các lệnh này và phần hoa hồng F0, F1, F2 nhận từ chúng cũng bị xoá. Không khôi phục được.`}
          action="Xoá khách"
          onConfirm={() => p.onDeleteClient(erasing.client)}
          onClose={() => setErasing(null)}
        />
      )}
    </div>
  );
};
