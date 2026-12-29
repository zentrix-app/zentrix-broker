import React, { useEffect, useState } from 'react';
import { X } from 'lucide-react';
import { Client, PushResult } from '../../types';
import { api } from '../../lib/api';
import { Place, TierFields } from './TierFields';
import { IconButton, PrimaryButton, SecondaryButton } from '../ui';

interface Props {
  open: boolean;
  clients: Client[];
  onClose: () => void;
  onCreated: (client: Client, webhook?: PushResult) => void;
}

const noPlace: Place = { tier: '', parent: '' };

const inputCls = 'h-9 w-full rounded-lg border border-line bg-bg px-2.5 text-sm placeholder:text-muted';

export const CreateClientModal: React.FC<Props> = ({ open, clients, onClose, onCreated }) => {
  const [email, setEmail] = useState('');
  const [name, setName] = useState('');
  const [isPartner, setIsPartner] = useState(false);
  const [partnerCode, setPartnerCode] = useState('');
  const [place, setPlace] = useState<Place>(noPlace);
  const [openAccount, setOpenAccount] = useState<'USD' | 'USC' | ''>('USD');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');

  useEffect(() => {
    if (!open) return;
    const onKey = (e: KeyboardEvent) => e.key === 'Escape' && onClose();
    document.addEventListener('keydown', onKey);
    return () => document.removeEventListener('keydown', onKey);
  }, [open, onClose]);

  if (!open) return null;

  const submit = async (e: React.FormEvent) => {
    e.preventDefault();
    setBusy(true);
    setError('');
    try {
      const res = await api.createClient({
        email: email.trim(),
        name: name.trim() || email.trim(),
        is_partner: isPartner,
        partner_code: isPartner ? partnerCode.trim() : '',
        tier: place.tier,
        parent_client_id: place.parent,
        open_account: openAccount,
        push: true,
      });
      setEmail('');
      setName('');
      setIsPartner(false);
      setPartnerCode('');
      setPlace(noPlace);
      onCreated(res.client, res.webhook);
    } catch (err) {
      setError((err as Error).message);
    } finally {
      setBusy(false);
    }
  };

  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/60 p-4" onMouseDown={(e) => e.target === e.currentTarget && onClose()}>
      <form
        role="dialog"
        aria-modal="true"
        aria-labelledby="create-client-title"
        onSubmit={submit}
        className="w-full max-w-md rounded-xl border border-line bg-surface-2 shadow-2xl shadow-black/50"
      >
        <div className="flex items-center justify-between border-b border-line px-5 py-3.5">
          <h2 id="create-client-title" className="text-base font-semibold">
            Tạo client
          </h2>
          <IconButton icon={X} label="Đóng" onClick={onClose} />
        </div>
        <div className="space-y-4 px-5 py-4">
          <label className="block">
            <span className="mb-1.5 block text-[13px] font-medium">Email</span>
            <input type="email" required autoFocus value={email} onChange={(e) => setEmail(e.target.value)} placeholder="trader@example.com" className={inputCls} />
          </label>
          <label className="block">
            <span className="mb-1.5 block text-[13px] font-medium">Họ tên</span>
            <input value={name} onChange={(e) => setName(e.target.value)} placeholder="Nguyễn Văn A" className={inputCls} />
          </label>
          <label className="flex items-center gap-2.5">
            <input type="checkbox" checked={isPartner} onChange={(e) => setIsPartner(e.target.checked)} className="size-4 accent-[rgb(var(--primary))]" />
            <span className="text-[13px]">Client này là IB partner</span>
          </label>
          {isPartner && (
            <label className="block">
              <span className="mb-1.5 block text-[13px] font-medium">Mã partner</span>
              <input value={partnerCode} onChange={(e) => setPartnerCode(e.target.value)} placeholder="P-MINH" className={inputCls} />
            </label>
          )}
          <TierFields
            clients={clients}
            value={place}
            onChange={setPlace}
            labelClassName="mb-1.5 block text-[13px] font-medium"
            selectClassName={inputCls}
          />
          <label className="block">
            <span className="mb-1.5 block text-[13px] font-medium">Mở sẵn tài khoản</span>
            <select value={openAccount} onChange={(e) => setOpenAccount(e.target.value as 'USD' | 'USC' | '')} className={inputCls}>
              <option value="USD">MT5 Standard (USD)</option>
              <option value="USC">MT5 Cent (USC)</option>
              <option value="">Không mở tài khoản</option>
            </select>
          </label>
          <p className="text-xs text-muted">Tạo xong sẽ gửi webhook CLIENT_UPSERT (và ACCOUNT_UPSERT nếu mở tài khoản) sang Zentrix.</p>
          {error && (
            <p role="alert" className="rounded-lg bg-danger/10 px-2.5 py-1.5 text-xs text-danger">
              {error}
            </p>
          )}
        </div>
        <div className="flex justify-end gap-2 border-t border-line px-5 py-3">
          <SecondaryButton onClick={onClose}>Huỷ</SecondaryButton>
          <PrimaryButton type="submit" disabled={busy}>
            {busy ? 'Đang tạo…' : 'Tạo client'}
          </PrimaryButton>
        </div>
      </form>
    </div>
  );
};
