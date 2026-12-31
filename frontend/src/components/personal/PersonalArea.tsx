import React, { useState } from 'react';
import { Client, Account, WebhookLogItem } from '../../types';
import { Place, TierFields } from '../users/TierFields';
import { ApiError, api } from '../../lib/api';
import { pushProblem } from '../../lib/format';
import { IS_OPERATOR } from '../../lib/mode';
import { Wallet, Plus, ShieldCheck } from 'lucide-react';

interface PersonalAreaProps {
  currentClient: Client | null;
  clients: Client[];
  accounts: Account[];
  balances: Record<string, string>;
  onAccountCreated: () => void;
  onClientUpdated: () => void;
  onWebhookLogged: (log: WebhookLogItem) => void;
}

export const PersonalArea: React.FC<PersonalAreaProps> = ({
  currentClient,
  clients,
  accounts,
  balances,
  onAccountCreated,
  onClientUpdated,
  onWebhookLogged,
}) => {
  const [isOpeningAccount, setIsOpeningAccount] = useState(false);
  const [platform, setPlatform] = useState<'MT4' | 'MT5'>('MT5');
  const [currency, setCurrency] = useState<'USD' | 'USC'>('USD');
  const [isPartner, setIsPartner] = useState(currentClient?.is_partner ?? false);
  const [partnerCode, setPartnerCode] = useState(currentClient?.partner_code ?? '');
  // Set once the operator changes it: a place that was only read here may be older than the stored one.
  const [newPlace, setNewPlace] = useState<Place | null>(null);
  const place: Place = newPlace ?? { tier: currentClient?.tier ?? '', parent: currentClient?.parent_client_id ?? '' };
  const [loading, setLoading] = useState(false);

  const handleOpenAccount = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!currentClient) return;
    setLoading(true);
    try {
      if (!IS_OPERATOR) {
        await api.openOwnAccount({ platform, currency });
        setIsOpeningAccount(false);
        onAccountCreated();
        return;
      }
      const res = await api.createAccount({
        client_id: currentClient.client_id,
        platform,
        currency,
        push: true,
      });
      setIsOpeningAccount(false);
      onAccountCreated();

      if (res.webhook) {
        onWebhookLogged({
          id: 'wh-' + Math.random().toString(36).substring(2, 8),
          timestamp: new Date().toLocaleTimeString(),
          type: 'ACCOUNT_UPSERT',
          payload: res.account,
          status: res.webhook.status,
          response: res.webhook.response,
          error: res.webhook.error,
        });
      }
    } catch (err: any) {
      alert(err instanceof ApiError && err.code === 'TOO_MANY_ACCOUNTS' ? 'Mỗi khách mở được tối đa 5 tài khoản.' : 'Lỗi tạo tài khoản: ' + err.message);
    } finally {
      setLoading(false);
    }
  };

  const handleUpdateClient = async () => {
    if (!currentClient) return;
    setLoading(true);
    try {
      const res = await api.createClient({
        client_id: currentClient.client_id,
        email: currentClient.email,
        name: currentClient.name,
        is_partner: isPartner,
        partner_code: partnerCode,
        ...(newPlace && { tier: newPlace.tier, parent_client_id: newPlace.parent }),
        push: true,
      });
      setNewPlace(null);
      onClientUpdated();

      if (res.webhook) {
        onWebhookLogged({
          id: 'wh-' + Math.random().toString(36).substring(2, 8),
          timestamp: new Date().toLocaleTimeString(),
          type: 'CLIENT_UPSERT',
          payload: res.client,
          status: res.webhook.status,
          response: res.webhook.response,
          error: res.webhook.error,
        });
      }
      alert(
        res.webhook?.delivered
          ? 'Đã cập nhật khách hàng & bắn Webhook thành công!'
          : `Đã lưu ở sàn nhưng Zentrix chưa nhận (${pushProblem(res.webhook)}). Thông tin này sẽ được gửi lại cùng webhook tiếp theo.`,
      );
    } catch (err: any) {
      alert('Lỗi cập nhật: ' + err.message);
    } finally {
      setLoading(false);
    }
  };

  if (!currentClient) {
    return (
      <div className="p-8 text-center text-[#848E9C]">
        Vui lòng chọn hoặc tạo một Khách hàng (Client) để xem Khu vực cá nhân.
      </div>
    );
  }

  const clientAccounts = accounts.filter((a) => a.client_id === currentClient.client_id);

  return (
    <div className="flex-1 overflow-y-auto p-6 bg-[#0F1218] text-[#EAECEF] space-y-6">
      {/* Top Header Card */}
      <div className="bg-[#181C24] p-6 rounded-lg border border-[#282F3D] flex items-center justify-between">
        <div className="flex items-center gap-4">
          <div className="w-14 h-14 rounded-full bg-exness-yellow/10 border border-exness-yellow/30 flex items-center justify-center text-exness-yellow font-bold text-xl">
            {currentClient.name.slice(0, 2).toUpperCase()}
          </div>
          <div>
            <div className="flex items-center gap-2">
              <h2 className="text-xl font-bold text-white">{currentClient.name}</h2>
              {currentClient.is_partner && (
                <span className="bg-amber-500/20 text-amber-300 border border-amber-500/30 text-xs px-2.5 py-0.5 rounded-full font-semibold">
                  IB Partner (Mã: {currentClient.partner_code || 'Chưa gán'})
                </span>
              )}
            </div>
            <p className="text-xs text-[#848E9C] mt-1 font-mono">
              {IS_OPERATOR && `ClientID: ${currentClient.client_id} · `}Email: {currentClient.email}
            </p>
          </div>
        </div>

        <button
          onClick={() => setIsOpeningAccount(true)}
          className="flex items-center gap-2 bg-exness-yellow hover:bg-exness-yellowHover text-black font-bold px-4 py-2.5 rounded transition text-sm shadow"
        >
          <Plus className="w-4 h-4" /> Mở Tài Khoản Mới
        </button>
      </div>

      {/* Grid: Trading Accounts & Partner Settings */}
      <div className="grid grid-cols-1 lg:grid-cols-3 gap-6">
        {/* Left 2 Cols: Trading Accounts List */}
        <div className="lg:col-span-2 space-y-4">
          <div className="flex items-center justify-between">
            <h3 className="font-bold text-base text-white flex items-center gap-2">
              <Wallet className="w-4 h-4 text-exness-yellow" /> Tài Khoản Giao Dịch Của Tôi ({clientAccounts.length})
            </h3>
          </div>

          <div className="space-y-3">
            {clientAccounts.map((acc) => (
              <div
                key={acc.account_number}
                className="bg-[#181C24] p-4 rounded-lg border border-[#282F3D] hover:border-[#3E485C] transition flex items-center justify-between"
              >
                <div>
                  <div className="flex items-center gap-3">
                    <span className="font-mono font-bold text-base text-white">
                      #{acc.account_number}
                    </span>
                    <span className="text-xs bg-[#242A36] text-white px-2 py-0.5 rounded font-mono font-medium">
                      {acc.platform}
                    </span>
                    <span className="text-xs bg-emerald-500/20 text-emerald-400 px-2 py-0.5 rounded font-semibold">
                      {acc.account_type} {acc.currency}
                    </span>
                    <span className="text-[11px] text-[#848E9C]">
                      {acc.status}
                    </span>
                  </div>
                  <div className="mt-2 text-xs text-[#848E9C] flex items-center gap-4">
                    <span>Đòn bẩy: 1:100</span>
                    <span>Server: Zentrix-Broker</span>
                    <span>Số dư: <strong className="text-white">{Number(balances[acc.account_number] ?? (acc.currency === 'USC' ? 1000000000 : 10000000)).toLocaleString('en-US', { minimumFractionDigits: 2, maximumFractionDigits: 2 })} {acc.currency}</strong></span>
                  </div>
                </div>

                <div className="text-right">
                  <span className="text-xs text-emerald-400 bg-emerald-500/10 px-2.5 py-1 rounded border border-emerald-500/20 font-medium">
                    Sẵn sàng giao dịch
                  </span>
                </div>
              </div>
            ))}

            {clientAccounts.length === 0 && (
              <div className="bg-[#181C24] p-8 rounded-lg border border-dashed border-[#282F3D] text-center text-[#848E9C]">
                Chưa có tài khoản MT4/MT5 nào. Bấm nút "Mở Tài Khoản Mới" để tạo ngay!
              </div>
            )}
          </div>
        </div>

        {/* Right Col: partner, tree place & SSO */}
        <div className="space-y-4">
          {IS_OPERATOR && (
            <div className="bg-[#181C24] p-5 rounded-lg border border-[#282F3D] space-y-4">
              <h3 className="font-bold text-sm text-white flex items-center gap-2 border-b border-[#282F3D] pb-3">
                <ShieldCheck className="w-4 h-4 text-amber-400" /> Đối Tác & Tuyến Đại Lý
              </h3>

              <div className="space-y-3">
                <label className="flex items-center gap-3 cursor-pointer">
                  <input
                    type="checkbox"
                    checked={isPartner}
                    onChange={(e) => setIsPartner(e.target.checked)}
                    className="rounded bg-[#222834] border-[#3B4455] text-exness-yellow focus:ring-0"
                  />
                  <span className="text-sm font-medium text-white">Đăng ký làm IB Partner</span>
                </label>

                {isPartner && (
                  <div>
                    <label className="text-xs text-[#848E9C] block mb-1">Mã partner:</label>
                    <input
                      type="text"
                      value={partnerCode}
                      onChange={(e) => setPartnerCode(e.target.value)}
                      placeholder="VD: P-EXNESS-99"
                      className="w-full bg-[#131722] border border-[#282F3D] rounded px-3 py-2 text-sm font-mono text-white focus:outline-none focus:border-exness-yellow"
                    />
                  </div>
                )}

                <TierFields
                  clients={clients}
                  clientId={currentClient.client_id}
                  value={place}
                  onChange={setNewPlace}
                  labelClassName="text-xs text-[#848E9C] block mb-1"
                  selectClassName="w-full bg-[#131722] border border-[#282F3D] rounded px-3 py-2 text-sm text-white focus:outline-none focus:border-exness-yellow"
                />

                <button
                  onClick={handleUpdateClient}
                  disabled={loading}
                  className="w-full bg-[#2A3140] hover:bg-[#343D4F] text-white font-medium py-2 rounded text-xs transition"
                >
                  Cập nhật & Bắn CLIENT_UPSERT Webhook
                </button>
              </div>
            </div>
          )}

          <div className="bg-[#181C24] p-5 rounded-lg border border-[#282F3D] space-y-3">
            <h3 className="font-bold text-sm text-white border-b border-[#282F3D] pb-2">
              {IS_OPERATOR ? 'Xác Thực SSO (OpenID Connect)' : 'Đăng nhập Zentrix'}
            </h3>
            <p className="text-xs text-[#848E9C] leading-relaxed">
              {IS_OPERATOR
                ? 'Khách này đăng nhập Zentrix bằng email qua OpenID Connect; sub là client_id.'
                : 'Ở app Zentrix, bấm nút đăng nhập bằng tài khoản sàn. Tài khoản này dùng được luôn, không cần mật khẩu.'}
            </p>
            {IS_OPERATOR && (
              <div className="bg-[#131722] p-2.5 rounded font-mono text-xs text-[#848E9C] break-all border border-[#282F3D]">
                sub: {currentClient.client_id}
              </div>
            )}
          </div>
        </div>
      </div>

      {/* Modal Mở tài khoản */}
      {isOpeningAccount && (
        <div className="fixed inset-0 bg-black/70 backdrop-blur-sm flex items-center justify-center z-50 p-4">
          <div className="bg-[#181C24] w-full max-w-md rounded-lg border border-[#282F3D] p-6 space-y-4">
            <h3 className="text-lg font-bold text-white">Mở Tài Khoản Giao Dịch Mới</h3>

            <form onSubmit={handleOpenAccount} className="space-y-4">
              <div>
                <label className="text-xs text-[#848E9C] block mb-1">Nền tảng:</label>
                <div className="grid grid-cols-2 gap-2">
                  {(['MT5', 'MT4'] as const).map((p) => (
                    <button
                      type="button"
                      key={p}
                      onClick={() => setPlatform(p)}
                      className={`py-2 rounded text-xs font-bold border ${
                        platform === p
                          ? 'bg-exness-yellow text-black border-exness-yellow'
                          : 'bg-[#222834] text-[#848E9C] border-[#2E3646]'
                      }`}
                    >
                      {p}
                    </button>
                  ))}
                </div>
              </div>

              <div>
                <label className="text-xs text-[#848E9C] block mb-1">Loại tiền tệ & Loại tài khoản:</label>
                <div className="grid grid-cols-2 gap-2">
                  <button
                    type="button"
                    onClick={() => setCurrency('USD')}
                    className={`py-2 px-3 rounded text-xs font-bold text-left border ${
                      currency === 'USD'
                        ? 'bg-[#242A36] text-emerald-400 border-emerald-500'
                        : 'bg-[#222834] text-[#848E9C] border-[#2E3646]'
                    }`}
                  >
                    <div>Standard (USD)</div>
                    <div className="text-[10px] text-[#848E9C] font-normal">Tài khoản tiêu chuẩn</div>
                  </button>

                  <button
                    type="button"
                    onClick={() => setCurrency('USC')}
                    className={`py-2 px-3 rounded text-xs font-bold text-left border ${
                      currency === 'USC'
                        ? 'bg-[#242A36] text-amber-300 border-amber-500'
                        : 'bg-[#222834] text-[#848E9C] border-[#2E3646]'
                    }`}
                  >
                    <div>Cent (USC)</div>
                    <div className="text-[10px] text-[#848E9C] font-normal">Tài khoản Cent (x100)</div>
                  </button>
                </div>
              </div>

              <div className="flex items-center justify-end gap-3 pt-3 border-t border-[#282F3D]">
                <button
                  type="button"
                  onClick={() => setIsOpeningAccount(false)}
                  className="px-4 py-2 text-xs text-[#848E9C] hover:text-white"
                >
                  Hủy
                </button>
                <button
                  type="submit"
                  disabled={loading}
                  className="bg-exness-yellow hover:bg-exness-yellowHover text-black font-bold px-5 py-2 rounded text-xs shadow"
                >
                  {IS_OPERATOR ? 'Tạo tài khoản & Bắn Webhook' : 'Mở tài khoản'}
                </button>
              </div>
            </form>
          </div>
        </div>
      )}
    </div>
  );
};
