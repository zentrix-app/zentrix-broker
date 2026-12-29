import React from 'react';
import { Check, ChevronsUpDown, LogOut, RefreshCw, Users } from 'lucide-react';
import { Account, AccountView, Client } from '../../types';
import { fmt, initials } from '../../lib/format';
import { IS_OPERATOR } from '../../lib/mode';
import { Avatar, Brand, IconButton, cn, useDropdown } from '../ui';

export type AppView = 'terminal' | 'personal' | 'chaos';

const accountLine = (a: Account) => `${a.platform} · ${a.account_type === 'CENT' ? 'Cent' : 'Standard'}`;

interface SwitcherProps {
  client: Client;
  accounts: Account[];
  active: Account;
  balances: Record<string, string>;
  compact?: boolean;
  onSelect: (a: Account) => void;
  onChangeUser: () => void;
}

export const AccountSwitcher: React.FC<SwitcherProps> = ({ client, accounts, active, balances, compact, onSelect, onChangeUser }) => {
  const { open, setOpen, ref } = useDropdown();
  return (
    <div className="relative min-w-0" ref={ref}>
      <button
        type="button"
        aria-haspopup="menu"
        aria-expanded={open}
        onClick={() => setOpen(!open)}
        className="flex h-9 min-w-0 items-center gap-2 rounded-lg border border-line bg-surface px-2 text-left hover:bg-surface-2"
      >
        <Avatar text={initials(client.name)} className="size-6 text-xs" />
        <span className="min-w-0">
          <span className="block truncate text-[13px] font-medium leading-4">{compact ? `#${active.account_number}` : client.name}</span>
          {!compact && (
            <span className="num block truncate text-xs leading-4 text-muted">
              {`#${active.account_number} · ${accountLine(active)}`}
            </span>
          )}
        </span>
        <ChevronsUpDown className="size-4 shrink-0 text-muted" />
      </button>
      <div
        role="menu"
        data-open={open || undefined}
        className="pop absolute left-0 top-11 z-40 w-[300px] max-w-[calc(100vw-24px)] rounded-xl border border-line bg-surface-2 p-1 shadow-2xl shadow-black/50"
      >
        <p className="px-2.5 pb-1 pt-2 text-xs font-medium text-muted">Tài khoản của {client.name}</p>
        {accounts.map((a) => {
          const current = a.account_number === active.account_number;
          return (
            <button
              key={a.account_number}
              type="button"
              role="menuitem"
              aria-current={current || undefined}
              onClick={() => {
                onSelect(a);
                setOpen(false);
              }}
              className={cn('flex w-full items-center gap-2.5 rounded-lg px-2.5 py-2 text-left hover:bg-hover', current && 'bg-selected')}
            >
              <span className="min-w-0 flex-1">
                <span className="num block text-[13px] font-medium">{`#${a.account_number}`}</span>
                <span className="block text-xs text-muted">
                  {`${accountLine(a)} · ${a.currency}`}
                </span>
              </span>
              <span className="num text-[13px]">{fmt(balances[a.account_number])}</span>
              {current ? <Check className="size-4 text-primary" /> : <span className="size-4" />}
            </button>
          );
        })}
        <div className="my-1 h-px bg-line" />
        <button
          type="button"
          role="menuitem"
          onClick={onChangeUser}
          className="flex w-full items-center gap-2.5 rounded-lg px-2.5 py-2 text-left text-[13px] hover:bg-hover"
        >
          {IS_OPERATOR ? <Users className="size-4 text-muted" /> : <LogOut className="size-4 text-muted" />}
          {IS_OPERATOR ? 'Đổi người giao dịch' : 'Đăng xuất'}
        </button>
      </div>
    </div>
  );
};

export const Metric: React.FC<{ label: string; value: string; className?: string }> = ({ label, value, className }) => (
  <div className={cn('min-w-0', className)}>
    <p className="whitespace-nowrap text-xs leading-4 text-muted">{label}</p>
    <p className="num whitespace-nowrap text-[13px] font-medium leading-5">{value}</p>
  </div>
);

export const metricValues = (view: AccountView | null) => ({
  balance: view ? `${fmt(view.balance)} ${view.account.currency}` : '—',
  equity: fmt(view?.equity),
  margin: fmt(view?.margin),
  free: fmt(view?.free_margin),
  level: view?.margin_level ? `${fmt(view.margin_level, 1)}%` : '—',
});

export const NavTabs: React.FC<{ view: AppView; onChange: (v: AppView) => void; locked?: AppView[] }> = ({ view, onChange, locked = [] }) => {
  const items: [AppView, string][] = [
    ['terminal', 'Terminal'],
    ['personal', 'Khu cá nhân'],
  ];
  if (IS_OPERATOR) items.push(['chaos', 'Chaos']);
  return (
    <nav className="hidden items-center gap-1 lg:flex" aria-label="Khu vực">
      {items.map(([key, label]) => (
        <button
          key={key}
          type="button"
          aria-current={view === key ? 'page' : undefined}
          disabled={locked.includes(key)}
          title={locked.includes(key) ? 'Chọn một tài khoản trước' : undefined}
          onClick={() => onChange(key)}
          className={cn(
            'inline-flex h-8 shrink-0 items-center whitespace-nowrap rounded-lg px-3 text-sm disabled:cursor-not-allowed disabled:opacity-40',
            view === key ? 'bg-selected font-medium text-fg' : 'text-muted enabled:hover:bg-hover enabled:hover:text-fg',
          )}
        >
          {label}
        </button>
      ))}
    </nav>
  );
};

interface HeaderProps extends SwitcherProps {
  view: AppView;
  accountView: AccountView | null;
  onChangeView: (v: AppView) => void;
  onRefresh: () => void;
  onBrand: () => void;
}

/** Shown in the header while the account's auto-trade bot is on. */
export const BotRunningPill: React.FC<{ compact?: boolean }> = ({ compact }) => (
  <span
    title="Auto trade đang chạy"
    className="inline-flex h-6 shrink-0 items-center gap-1.5 whitespace-nowrap rounded-full bg-ok/10 px-2 text-xs font-medium text-ok"
  >
    <span className="size-1.5 animate-pulse rounded-full bg-ok" />
    {compact ? 'Auto' : 'Auto trade'}
  </span>
);

export const TerminalHeader: React.FC<HeaderProps> = ({ view, accountView, onChangeView, onRefresh, onBrand, ...switcher }) => {
  const m = metricValues(accountView);
  return (
    <header className="flex h-14 shrink-0 items-center gap-4 border-b border-line bg-surface px-4">
      <Brand onClick={onBrand} fullFrom="xl" />
      <div className="h-6 w-px bg-line" />
      <AccountSwitcher {...switcher} />
      {accountView?.bot.enabled && accountView.account.account_number === switcher.active.account_number && <BotRunningPill />}
      {view === 'terminal' && (
        <div className="ml-2 hidden items-center gap-6 lg:flex">
          <Metric label="Số dư" value={m.balance} />
          <Metric label="Equity" value={m.equity} />
          <Metric label="Margin" value={m.margin} className="hidden xl:block" />
          <Metric label="Margin trống" value={m.free} />
          <Metric label="Mức margin" value={m.level} className="hidden xl:block" />
        </div>
      )}
      <div className="ml-auto flex items-center gap-2">
        <NavTabs view={view} onChange={onChangeView} />
        <IconButton icon={RefreshCw} label="Tải lại dữ liệu" onClick={onRefresh} />
      </div>
    </header>
  );
};
