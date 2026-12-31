import React, { useEffect, useState } from 'react';
import { Check, Clock, ExternalLink, TriangleAlert } from 'lucide-react';
import { Client, Payout, RebateSummary, VaultInfo } from '../../types';
import { ApiError, api } from '../../lib/api';
import { usePolling } from '../../lib/usePolling';
import { fmt, fmtTime } from '../../lib/format';
import { PrimaryButton, SecondaryButton, cn } from '../ui';

const short = (s: string) => `${s.slice(0, 6)}…${s.slice(-4)}`;
const isAddress = (s: string) => /^0x[0-9a-fA-F]{40}$/.test(s.trim());

const PAYOUT_ERRORS: Record<string, string> = {
  NO_WALLET: 'Client chưa có ví nhận.',
  NOTHING_TO_PAY: 'Rebate chưa trả chưa đủ để trừ phí.',
  PAYOUT_PENDING: 'Còn một lệnh trả đang chờ xác nhận.',
  NOT_ENOUGH_REBATE: 'Rebate chưa trả không đủ.',
  VAULT_UNREACHABLE: 'Không gọi được vault trên testnet.',
};

/** Amount the next payout sends: unpaid rebate capped by the vault, as the server computes it. */
function payable(sum: RebateSummary, info: VaultInfo): number {
  const n = Math.min(Number(sum.unpaid), Number(info.max_payout), Number(info.remaining_daily), Number(info.available));
  return Math.floor(n * 1e6) / 1e6;
}

const badgeBase = 'inline-flex h-5 shrink-0 items-center gap-1 whitespace-nowrap rounded-md px-1.5 text-[11px] font-medium';

const PayoutBadge: React.FC<{ p: Payout }> = ({ p }) => {
  if (p.status === 'CONFIRMED')
    return (
      <span className={cn(badgeBase, 'bg-ok/10 text-ok')}>
        <Check className="size-3" />
        Đã trả
      </span>
    );
  if (p.status === 'PENDING')
    return (
      <span className={cn(badgeBase, 'bg-warn/10 text-warn')}>
        <Clock className="size-3 animate-pulse" />
        Đang chờ
      </span>
    );
  return (
    <span className={cn(badgeBase, 'bg-danger/10 text-danger')} title={p.error}>
      <TriangleAlert className="size-3" />
      Lỗi
    </span>
  );
};

const Row: React.FC<{ label: string; value: string; className?: string }> = ({ label, value, className }) => (
  <div className="flex items-baseline justify-between gap-3 text-xs">
    <span className="text-muted">{label}</span>
    <span className={cn('num font-medium', className)}>{value}</span>
  </div>
);

interface Props {
  client: Client;
  disabled: boolean;
}

export const RebatePayout: React.FC<Props> = ({ client, disabled }) => {
  const vault = usePolling(api.payoutInfo, 15000);
  const info = vault.data;
  const enabled = Boolean(info?.enabled);
  const rebate = usePolling(enabled ? () => api.clientRebate(client.client_id) : null, 3000, [client.client_id, enabled]);
  const sum = rebate.data;
  const [wallet, setWallet] = useState('');
  const [editing, setEditing] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');

  useEffect(() => {
    setEditing(false);
    setError('');
  }, [client.client_id]);
  useEffect(() => {
    if (sum && !editing) setWallet(sum.wallet);
  }, [sum, editing]);

  // Off unless broker-sim runs with SIM_PAYOUT_* (local only).
  if (!enabled || !info) return null;

  const saveWallet = async () => {
    if (wallet.trim() && !isAddress(wallet)) {
      setError('Địa chỉ ví BSC gồm 0x và 40 ký tự hex.');
      return;
    }
    setBusy(true);
    setError('');
    try {
      await api.setWallet(client.client_id, wallet.trim());
      setEditing(false);
      await rebate.reload();
    } catch (e) {
      setError(e instanceof Error ? e.message : 'Không lưu được ví.');
    } finally {
      setBusy(false);
    }
  };

  const pay = async () => {
    setBusy(true);
    setError('');
    try {
      await api.createPayout(client.client_id);
    } catch (e) {
      const code = e instanceof ApiError ? e.code : undefined;
      const msg = e instanceof Error ? e.message : '';
      setError(code && PAYOUT_ERRORS[code] ? PAYOUT_ERRORS[code] : msg || 'Không trả được.');
    } finally {
      await Promise.all([rebate.reload(), vault.reload()]);
      setBusy(false);
    }
  };

  const fee = Number(info.fee);
  const amount = sum ? payable(sum, info) : 0;
  const pending = sum ? Number(sum.pending) > 0 : false;
  const hasWallet = Boolean(sum?.wallet);
  const lowGas = Number(info.relayer_gas) < 0.001;
  const blocker = info.error
    ? 'Không đọc được vault trên testnet.'
    : info.paused
      ? 'Vault đang tạm dừng.'
      : lowGas
        ? 'Ví relayer sắp hết tBNB trả gas.'
        : pending
          ? 'Đang chờ lệnh trước xác nhận trên chain.'
          : !hasWallet
            ? 'Nhập ví nhận để trả.'
            : amount <= fee
              ? `Cần trên ${fmt(fee)} USD rebate chưa trả để trừ phí.`
              : '';
  const capped = sum && amount > fee && amount < Number(sum.unpaid);
  const link = (kind: 'tx' | 'address', v: string) => `${info.explorer}/${kind}/${v}`;

  return (
    <section className="border-t border-line p-4">
      <div className="flex items-start justify-between gap-3">
        <span className="min-w-0">
          <span className="block text-sm font-semibold">Trả rebate</span>
          <span className="mt-0.5 block text-xs text-muted">Vault testnet · chain {info.chain_id}</span>
        </span>
        <a
          href={link('address', info.vault ?? '')}
          target="_blank"
          rel="noreferrer"
          className="inline-flex h-6 items-center gap-1 rounded-md px-1.5 text-xs text-muted hover:bg-surface-2 hover:text-fg"
          title={`Vault ${info.vault}`}
        >
          Vault
          <ExternalLink className="size-3" />
        </a>
      </div>
      <p className="mt-3 text-pretty rounded-lg bg-warn/10 px-2.5 py-1.5 text-xs text-warn">
        Nút này trả toàn bộ rebate thẳng cho client, bỏ qua đối soát của Zentrix, nên đừng dùng khi test luồng F0/F1/F2.
      </p>

      {sum ? (
        <>
          <div className="mt-3 rounded-lg border border-line bg-bg p-3">
            <p className="text-xs text-muted">Chưa trả</p>
            <p className="num mt-0.5 text-xl font-semibold">{fmt(sum.unpaid)} USD</p>
            <div className="mt-2 space-y-1 border-t border-line pt-2">
              <Row label="Đã nhận từ lệnh" value={`${fmt(sum.earned)} USD`} />
              {Number(sum.recalled) > 0 && <Row label="Bị thu hồi" value={`−${fmt(sum.recalled)} USD`} className="text-sell" />}
              <Row label="Đã trả" value={`${fmt(sum.paid)} USD`} />
              {pending && <Row label="Đang chờ" value={`${fmt(sum.pending)} USD`} className="text-warn" />}
            </div>
          </div>

          <p className="mb-1.5 mt-3 text-xs text-muted">Ví nhận (BSC)</p>
          {hasWallet && !editing ? (
            <div className="flex items-center gap-2">
              <a
                href={link('address', sum.wallet)}
                target="_blank"
                rel="noreferrer"
                className="num flex h-8 min-w-0 flex-1 items-center gap-1 rounded-lg border border-line bg-bg px-2.5 text-[13px] hover:border-line-strong"
                title={sum.wallet}
              >
                <span className="truncate">{short(sum.wallet)}</span>
                <ExternalLink className="size-3 shrink-0 text-muted" />
              </a>
              <SecondaryButton className="h-8 px-2.5 text-xs" disabled={busy} onClick={() => setEditing(true)}>
                Đổi
              </SecondaryButton>
            </div>
          ) : (
            <div className="flex items-center gap-2">
              <input
                value={wallet}
                placeholder="0x…"
                spellCheck={false}
                autoComplete="off"
                aria-label="Địa chỉ ví nhận rebate"
                onChange={(e) => setWallet(e.target.value)}
                onKeyDown={(e) => e.key === 'Enter' && saveWallet()}
                className="num h-8 min-w-0 flex-1 rounded-lg border border-line bg-bg px-2.5 text-[13px]"
              />
              <SecondaryButton className="h-8 px-2.5 text-xs" disabled={busy || disabled} onClick={saveWallet}>
                Lưu
              </SecondaryButton>
            </div>
          )}

          {error && (
            <p role="alert" className="mt-2 text-pretty rounded-lg bg-danger/10 px-2.5 py-1.5 text-xs text-danger">
              {error}
            </p>
          )}

          <PrimaryButton className="mt-3 w-full" disabled={busy || disabled || Boolean(blocker)} onClick={pay}>
            {busy ? 'Đang gửi…' : amount > fee ? `Trả ${fmt(amount)} USD` : 'Trả rebate'}
          </PrimaryButton>
          <p className="mt-2 text-pretty text-xs text-muted">
            {blocker ||
              `User nhận ${fmt(amount - fee)} USDT, phí ${fmt(fee)}.${capped ? ` Phần còn lại vượt hạn mức vault, trả ở lần sau.` : ''}`}
          </p>

          {sum.payouts.length > 0 && (
            <ul className="mt-3 divide-y divide-line border-t border-line">
              {sum.payouts.slice(0, 5).map((p) => (
                <li key={p.id} className="flex items-center gap-2 py-2 text-xs">
                  <PayoutBadge p={p} />
                  <span className="min-w-0 flex-1" title={p.error}>
                    <span className="num block truncate font-medium">{fmt(p.net)} USDT</span>
                    <span className="num block truncate text-[11px] text-muted">{fmtTime(p.created_at)}</span>
                  </span>
                  {p.tx_hash ? (
                    <a
                      href={link('tx', p.tx_hash)}
                      target="_blank"
                      rel="noreferrer"
                      className="inline-flex shrink-0 items-center gap-1 text-muted hover:text-fg"
                      title={p.tx_hash}
                    >
                      Tx
                      <ExternalLink className="size-3" />
                    </a>
                  ) : null}
                </li>
              ))}
            </ul>
          )}
        </>
      ) : (
        <div className="mt-3 space-y-2">
          <span className="sk block h-20" />
          <span className="sk block h-8" />
          <span className="sk block h-9" />
        </div>
      )}
    </section>
  );
};
