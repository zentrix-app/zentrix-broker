import React, { useEffect, useRef, useState } from 'react';
import { clsx } from 'clsx';
import { Check, Clock, TriangleAlert, WifiOff, LucideIcon } from 'lucide-react';
import { Side, WebhookStatus } from '../../types';

export const cn = clsx;

type ButtonProps = React.ButtonHTMLAttributes<HTMLButtonElement>;

export const PrimaryButton: React.FC<ButtonProps> = ({ className, ...props }) => (
  <button
    type="button"
    {...props}
    className={cn(
      'inline-flex h-9 shrink-0 items-center justify-center gap-2 whitespace-nowrap rounded-lg bg-primary px-4 text-sm font-medium text-white hover:bg-primary-hover disabled:opacity-50',
      className,
    )}
  />
);

export const SecondaryButton: React.FC<ButtonProps> = ({ className, ...props }) => (
  <button
    type="button"
    {...props}
    className={cn(
      'inline-flex h-9 shrink-0 items-center justify-center gap-2 whitespace-nowrap rounded-lg border border-line bg-surface px-3 text-sm font-medium text-fg hover:bg-surface-2 disabled:opacity-50',
      className,
    )}
  />
);

export const IconButton: React.FC<ButtonProps & { icon: LucideIcon; label: string }> = ({ icon: Icon, label, className, ...props }) => (
  <button
    type="button"
    aria-label={label}
    title={label}
    {...props}
    className={cn(
      'inline-flex size-8 shrink-0 items-center justify-center rounded-lg text-muted hover:bg-hover hover:text-fg disabled:opacity-40',
      className,
    )}
  >
    <Icon className="size-4" />
  </button>
);

export const Avatar: React.FC<{ text: string; className?: string }> = ({ text, className }) => (
  <span
    className={cn(
      'inline-flex shrink-0 items-center justify-center rounded-full bg-surface-2 text-xs font-semibold text-fg ring-1 ring-white/10',
      className ?? 'size-8',
    )}
  >
    {text}
  </span>
);

export const SideBadge: React.FC<{ side?: Side }> = ({ side }) =>
  side === 'SELL' ? (
    <span className="inline-flex h-5 items-center rounded bg-sell/15 px-1.5 text-xs font-semibold text-sell">SELL</span>
  ) : side === 'BUY' ? (
    <span className="inline-flex h-5 items-center rounded bg-buy/15 px-1.5 text-xs font-semibold text-buy">BUY</span>
  ) : (
    <span className="text-muted">—</span>
  );

const badgeBase = 'inline-flex h-5 shrink-0 items-center gap-1 whitespace-nowrap rounded-full px-2 text-xs font-medium';

export const WebhookBadge: React.FC<{ status: WebhookStatus; error?: string }> = ({ status, error }) => {
  if (status === 'DELIVERED')
    return (
      <span className={cn(badgeBase, 'bg-ok/10 text-ok')}>
        <Check className="size-3" />
        Đã gửi
      </span>
    );
  if (status === 'PENDING')
    return (
      <span
        className={cn(badgeBase, 'bg-surface-2 text-muted')}
        title={error ? `Chưa gửi được (${error}), sẽ tự gửi lại` : 'Đang chờ gửi webhook sang Zentrix'}
      >
        <Clock className="size-3" />
        {error ? 'Chờ gửi lại' : 'Đang gửi'}
      </span>
    );
  if (status === 'DROPPED')
    return (
      <span className={cn(badgeBase, 'bg-warn/10 text-warn')} title="Webhook bị rớt (giả lập), sao kê ngày sẽ bù">
        <Clock className="size-3" />
        Chờ sao kê
      </span>
    );
  const code = error?.match(/^HTTP (\d{3})$/)?.[1];
  return (
    <span className={cn(badgeBase, 'bg-danger/10 text-danger')} title={error ? (code ? `Zentrix trả ${error}` : error) : undefined}>
      <TriangleAlert className="size-3" />
      {code ? `Lỗi ${code}` : 'Lỗi gửi'}
    </span>
  );
};

export const EmptyState: React.FC<{ icon: LucideIcon; title: string; body: string; children?: React.ReactNode }> = ({
  icon: Icon,
  title,
  body,
  children,
}) => (
  <div className="flex flex-col items-center justify-center gap-2 px-6 py-8 text-center">
    <span className="inline-flex size-10 items-center justify-center rounded-full bg-surface-2 text-muted">
      <Icon className="size-5" />
    </span>
    <p className="text-sm font-medium">{title}</p>
    <p className="max-w-sm text-pretty text-[13px] text-muted">{body}</p>
    {children}
  </div>
);

export const ErrorBanner: React.FC<{ text: string; onRetry?: () => void }> = ({ text, onRetry }) => (
  <div role="alert" className="flex items-center gap-3 border-b border-danger/30 bg-danger/10 px-4 py-2 text-[13px]">
    <WifiOff className="size-4 shrink-0 text-danger" />
    <span className="min-w-0 flex-1">{text}</span>
    {onRetry && (
      <button
        type="button"
        onClick={onRetry}
        className="inline-flex h-7 items-center rounded-md border border-line bg-surface px-2.5 text-xs font-medium hover:bg-hover"
      >
        Thử lại
      </button>
    )}
  </div>
);

/** Zentrix icon, shared with the favicon. */
export const LogoMark: React.FC<{ className?: string }> = ({ className }) => (
  <img src="/favicon.svg" alt="" width={32} height={32} className={cn('size-8 shrink-0', className)} />
);

const brandSwitch = {
  sm: { mark: 'sm:hidden', full: 'hidden sm:flex', suffix: '' },
  // The terminal header is tight at 1280px, so the suffix waits for 2xl.
  xl: { mark: 'xl:hidden', full: 'hidden xl:flex', suffix: 'hidden 2xl:inline' },
};

/** Zentrix wordmark from the `fullFrom` breakpoint up, icon only below it. */
export const Brand: React.FC<{ onClick?: () => void; fullFrom?: keyof typeof brandSwitch }> = ({ onClick, fullFrom = 'sm' }) => (
  <button type="button" onClick={onClick} aria-label="Zentrix Broker" className="flex h-9 min-w-9 shrink-0 items-center rounded-lg">
    <LogoMark className={brandSwitch[fullFrom].mark} />
    <span className={cn('items-center gap-2', brandSwitch[fullFrom].full)}>
      <img src="/logo.svg" alt="" width={129} height={20} className="h-5 w-auto" />
      <span className={cn('whitespace-nowrap text-sm font-medium text-muted', brandSwitch[fullFrom].suffix)}>Broker</span>
    </span>
  </button>
);

/** Open state for a dropdown that closes on outside click and Escape. */
export function useDropdown<T extends HTMLElement = HTMLDivElement>() {
  const [open, setOpen] = useState(false);
  const ref = useRef<T>(null);
  useEffect(() => {
    if (!open) return;
    const onDown = (e: MouseEvent) => {
      if (ref.current && !ref.current.contains(e.target as Node)) setOpen(false);
    };
    const onKey = (e: KeyboardEvent) => e.key === 'Escape' && setOpen(false);
    document.addEventListener('mousedown', onDown);
    document.addEventListener('keydown', onKey);
    return () => {
      document.removeEventListener('mousedown', onDown);
      document.removeEventListener('keydown', onKey);
    };
  }, [open]);
  return { open, setOpen, ref };
}

export const Skeleton: React.FC<{ className?: string }> = ({ className }) => <span className={cn('sk block', className)} />;

/** Keeps one broken panel (e.g. the chart) from blanking the whole terminal. */
export class PanelBoundary extends React.Component<{ fallback: string; children: React.ReactNode }, { failed: boolean }> {
  state = { failed: false };
  static getDerivedStateFromError() {
    return { failed: true };
  }
  render() {
    return this.state.failed ? (
      <div className="grid min-h-[240px] flex-1 place-items-center text-[13px] text-muted">{this.props.fallback}</div>
    ) : (
      this.props.children
    );
  }
}

/** Small on/off switch; the label text sits next to it in the caller. */
export const Switch: React.FC<{ checked: boolean; disabled?: boolean; label?: string; onChange: (v: boolean) => void }> = ({
  checked,
  disabled,
  label,
  onChange,
}) => (
  <span className="relative mt-0.5 inline-flex shrink-0">
    <input
      type="checkbox"
      role="switch"
      aria-label={label}
      checked={checked}
      disabled={disabled}
      onChange={(e) => onChange(e.target.checked)}
      className="peer absolute inset-0 z-10 cursor-pointer opacity-0 disabled:cursor-not-allowed"
    />
    <span
      aria-hidden="true"
      className="relative inline-flex h-4 w-7 rounded-full bg-line-strong transition-colors peer-checked:bg-primary peer-focus-visible:ring-2 peer-focus-visible:ring-primary/40 peer-disabled:opacity-50"
    >
      <span className={cn('absolute top-0.5 size-3 rounded-full bg-fg transition-[left]', checked ? 'left-3.5' : 'left-0.5')} />
    </span>
  </span>
);

export const BotBadge: React.FC = () => (
  <span className="ml-1.5 inline-flex h-4 items-center rounded bg-primary/15 px-1 align-middle text-xs font-medium leading-4 text-primary-text">Bot</span>
);
