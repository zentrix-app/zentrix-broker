import React, { useState } from 'react';
import { Wallet } from 'lucide-react';
import { Client } from '../../types';
import { api } from '../../lib/api';
import { Brand, EmptyState, ErrorBanner, PrimaryButton, SecondaryButton } from '../ui';

interface Props {
  /** null while the first load is running. */
  client: Client | null;
  offline: boolean;
  onOpened: () => Promise<void>;
  onRetry: () => void;
  onLogout: () => void;
}

/** What a customer sees before he has an account to trade on. */
export const MemberStart: React.FC<Props> = ({ client, offline, onOpened, onRetry, onLogout }) => {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');

  const open = async () => {
    setBusy(true);
    setError('');
    try {
      await api.openOwnAccount({ platform: 'MT5', currency: 'USD' });
      await onOpened();
    } catch {
      setError('Chưa mở được tài khoản. Hãy thử lại.');
    } finally {
      setBusy(false);
    }
  };

  return (
    <div className="flex min-h-dvh flex-col bg-bg">
      <header className="flex h-14 shrink-0 items-center border-b border-line bg-surface px-4">
        <Brand />
        {client && (
          <SecondaryButton className="ml-auto" onClick={onLogout}>
            Đăng xuất
          </SecondaryButton>
        )}
      </header>
      {offline && <ErrorBanner text="Mất kết nối máy chủ của sàn." onRetry={onRetry} />}
      {client && (
        <main className="grid flex-1 place-items-center">
          <EmptyState icon={Wallet} title={`Chào ${client.name}`} body="Bạn chưa có tài khoản giao dịch. Mở một tài khoản MT5 với 10,000,000 USD để bắt đầu.">
            <PrimaryButton className="mt-2" disabled={busy} onClick={open}>
              {busy ? 'Đang mở…' : 'Mở tài khoản'}
            </PrimaryButton>
            {error && (
              <p role="alert" className="text-xs text-danger">
                {error}
              </p>
            )}
          </EmptyState>
        </main>
      )}
    </div>
  );
};
