import React, { useState, useEffect } from 'react';
import { Header } from './components/layout/Header';
import { WebTrader } from './components/terminal/WebTrader';
import { PersonalArea } from './components/personal/PersonalArea';
import { ChaosPanel } from './components/chaos/ChaosPanel';
import { Client, Account, Trade, Clawback, WebhookLogItem } from './types';
import { api } from './lib/api';
import { Zap } from 'lucide-react';

export const App: React.FC = () => {
  const [currentTab, setCurrentTab] = useState<'terminal' | 'personal' | 'chaos'>('terminal');
  const [clients, setClients] = useState<Client[]>([]);
  const [currentClient, setCurrentClient] = useState<Client | null>(null);
  const [accounts, setAccounts] = useState<Account[]>([]);
  const [activeAccount, setActiveAccount] = useState<Account | null>(null);
  const [closedTrades, setClosedTrades] = useState<Trade[]>([]);
  const [clawbacks, setClawbacks] = useState<Clawback[]>([]);
  const [webhookLogs, setWebhookLogs] = useState<WebhookLogItem[]>([]);
  const [isClientModalOpen, setIsClientModalOpen] = useState(false);
  const [loading, setLoading] = useState(true);

  // New Client Form State
  const [newEmail, setNewEmail] = useState('');
  const [newName, setNewName] = useState('');
  const [newIsPartner, setNewIsPartner] = useState(false);
  const [newPartnerCode, setNewPartnerCode] = useState('');
  const [newOpenAccount, setNewOpenAccount] = useState<'USD' | 'USC' | ''>('USD');

  const loadState = async () => {
    try {
      const state = await api.getState();
      const clientList = Object.values(state.clients || {});
      const accountList = Object.values(state.accounts || {});
      setClients(clientList);
      setAccounts(accountList);
      setClosedTrades(state.trades || []);
      setClawbacks(state.clawbacks || []);

      if (clientList.length > 0) {
        if (!currentClient || !clientList.some((c) => c.client_id === currentClient.client_id)) {
          setCurrentClient(clientList[0]);
        }
      }

      if (accountList.length > 0) {
        if (!activeAccount || !accountList.some((a) => a.account_number === activeAccount.account_number)) {
          setActiveAccount(accountList[0]);
        }
      }
    } catch (err) {
      console.error('Failed to load state:', err);
    } finally {
      setLoading(false);
    }
  };

  useEffect(() => {
    loadState();
  }, []);

  // Update active account when current client changes
  useEffect(() => {
    if (currentClient) {
      const clientAccs = accounts.filter((a) => a.client_id === currentClient.client_id);
      if (clientAccs.length > 0) {
        if (!activeAccount || activeAccount.client_id !== currentClient.client_id) {
          setActiveAccount(clientAccs[0]);
        }
      } else {
        setActiveAccount(null);
      }
    }
  }, [currentClient, accounts]);

  const handleWebhookLogged = (log: WebhookLogItem) => {
    setWebhookLogs((prev) => [log, ...prev.slice(0, 49)]);
  };

  const handleCreateClient = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!newEmail) return;
    try {
      const res = await api.createClient({
        email: newEmail,
        name: newName || newEmail,
        is_partner: newIsPartner,
        partner_code: newPartnerCode,
        open_account: newOpenAccount,
        push: true,
      });

      if (res.webhook) {
        handleWebhookLogged({
          id: 'wh-' + Math.random().toString(36).substring(2, 8),
          timestamp: new Date().toLocaleTimeString(),
          type: 'CLIENT_UPSERT',
          payload: res.client,
          status: res.webhook.status,
          response: res.webhook.response,
          error: res.webhook.error,
        });
      }

      setIsClientModalOpen(false);
      setNewEmail('');
      setNewName('');
      setNewIsPartner(false);
      setNewPartnerCode('');
      await loadState();
      if (res.client) {
        setCurrentClient(res.client);
      }
    } catch (err: any) {
      alert('Lỗi tạo khách hàng: ' + err.message);
    }
  };

  return (
    <div className="flex flex-col h-screen w-screen overflow-hidden bg-[#0F1218]">
      {/* Top Header */}
      <Header
        currentTab={currentTab}
        setCurrentTab={setCurrentTab}
        clients={clients}
        currentClient={currentClient}
        onSelectClient={setCurrentClient}
        accounts={accounts}
        activeAccount={activeAccount}
        onSelectAccount={setActiveAccount}
        onRefresh={loadState}
        onOpenNewClientModal={() => setIsClientModalOpen(true)}
      />

      {/* Main Workspace */}
      <main className="flex-1 flex overflow-hidden">
        {clients.length === 0 && !loading ? (
          <div className="flex-1 flex flex-col items-center justify-center p-6 text-center">
            <div className="w-16 h-16 rounded-full bg-exness-yellow/10 flex items-center justify-center text-exness-yellow mb-4">
              <Zap className="w-8 h-8" />
            </div>
            <h2 className="text-xl font-bold text-white mb-2">Chào mừng đến với Exness Simulator</h2>
            <p className="text-sm text-[#848E9C] max-w-md mb-6 leading-relaxed">
              Chưa có dữ liệu sàn nào được tạo. Hãy bấm khởi tạo nhanh bộ dữ liệu mẫu (Seed) để có ngay 3 Trader và các tài khoản giao dịch MT5.
            </p>
            <button
              onClick={async () => {
                await api.seed();
                await loadState();
              }}
              className="bg-exness-yellow hover:bg-exness-yellowHover text-black font-bold px-6 py-3 rounded text-sm shadow-lg transition"
            >
              Khởi Tạo Dữ Liệu Mẫu (Seed Demo)
            </button>
          </div>
        ) : (
          <>
            {currentTab === 'terminal' && (
              <WebTrader
                activeAccount={activeAccount}
                onTradeExecuted={loadState}
                onWebhookLogged={handleWebhookLogged}
                closedTrades={closedTrades}
              />
            )}
            {currentTab === 'personal' && (
              <PersonalArea
                currentClient={currentClient}
                accounts={accounts}
                onAccountCreated={loadState}
                onClientUpdated={loadState}
                onWebhookLogged={handleWebhookLogged}
              />
            )}
            {currentTab === 'chaos' && (
              <ChaosPanel
                closedTrades={closedTrades}
                clawbacks={clawbacks}
                webhookLogs={webhookLogs}
                onRefreshState={loadState}
                onWebhookLogged={handleWebhookLogged}
              />
            )}
          </>
        )}
      </main>

      {/* Modal Tạo Khách Hàng Mới */}
      {isClientModalOpen && (
        <div className="fixed inset-0 bg-black/70 backdrop-blur-sm flex items-center justify-center z-50 p-4">
          <div className="bg-[#181C24] w-full max-w-md rounded-lg border border-[#282F3D] p-6 space-y-4">
            <h3 className="text-lg font-bold text-white">Thêm Khách Hàng Mới (Trader)</h3>
            <form onSubmit={handleCreateClient} className="space-y-4">
              <div>
                <label className="text-xs text-[#848E9C] block mb-1">Email:</label>
                <input
                  type="email"
                  required
                  value={newEmail}
                  onChange={(e) => setNewEmail(e.target.value)}
                  placeholder="trader@example.com"
                  className="w-full bg-[#131722] border border-[#282F3D] rounded px-3 py-2 text-xs text-white focus:outline-none focus:border-exness-yellow"
                />
              </div>

              <div>
                <label className="text-xs text-[#848E9C] block mb-1">Họ tên:</label>
                <input
                  type="text"
                  value={newName}
                  onChange={(e) => setNewName(e.target.value)}
                  placeholder="Nguyễn Văn A"
                  className="w-full bg-[#131722] border border-[#282F3D] rounded px-3 py-2 text-xs text-white focus:outline-none focus:border-exness-yellow"
                />
              </div>

              <div className="flex items-center gap-2">
                <input
                  type="checkbox"
                  id="partner-check"
                  checked={newIsPartner}
                  onChange={(e) => setNewIsPartner(e.target.checked)}
                  className="rounded bg-[#222834] border-[#3B4455] text-exness-yellow focus:ring-0"
                />
                <label htmlFor="partner-check" className="text-xs font-semibold text-white cursor-pointer">
                  Khách hàng này là IB Partner
                </label>
              </div>

              {newIsPartner && (
                <div>
                  <label className="text-xs text-[#848E9C] block mb-1">Mã IB (Partner Code):</label>
                  <input
                    type="text"
                    value={newPartnerCode}
                    onChange={(e) => setNewPartnerCode(e.target.value)}
                    placeholder="P-EXN-01"
                    className="w-full bg-[#131722] border border-[#282F3D] rounded px-3 py-2 text-xs font-mono text-white focus:outline-none focus:border-exness-yellow"
                  />
                </div>
              )}

              <div>
                <label className="text-xs text-[#848E9C] block mb-1">Mở sẵn tài khoản giao dịch:</label>
                <select
                  value={newOpenAccount}
                  onChange={(e) => setNewOpenAccount(e.target.value as any)}
                  className="w-full bg-[#131722] border border-[#282F3D] rounded px-3 py-2 text-xs font-mono text-white focus:outline-none focus:border-exness-yellow"
                >
                  <option value="USD">Tài khoản MT5 Standard (USD)</option>
                  <option value="USC">Tài khoản MT5 Cent (USC)</option>
                  <option value="">Không mở tài khoản</option>
                </select>
              </div>

              <div className="flex items-center justify-end gap-3 pt-3 border-t border-[#282F3D]">
                <button
                  type="button"
                  onClick={() => setIsClientModalOpen(false)}
                  className="px-4 py-2 text-xs text-[#848E9C] hover:text-white"
                >
                  Hủy
                </button>
                <button
                  type="submit"
                  className="bg-exness-yellow hover:bg-exness-yellowHover text-black font-bold px-5 py-2 rounded text-xs shadow"
                >
                  Tạo Trader & Bắn Webhook
                </button>
              </div>
            </form>
          </div>
        </div>
      )}
    </div>
  );
};
