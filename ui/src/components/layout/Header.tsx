import React from 'react';
import { Client, Account } from '../../types';
import { TrendingUp, User, Zap, RefreshCw, Plus } from 'lucide-react';

interface HeaderProps {
  currentTab: 'terminal' | 'personal' | 'chaos';
  setCurrentTab: (tab: 'terminal' | 'personal' | 'chaos') => void;
  clients: Client[];
  currentClient: Client | null;
  onSelectClient: (client: Client) => void;
  accounts: Account[];
  activeAccount: Account | null;
  onSelectAccount: (acc: Account) => void;
  onRefresh: () => void;
  onOpenNewClientModal: () => void;
}

export const Header: React.FC<HeaderProps> = ({
  currentTab,
  setCurrentTab,
  clients,
  currentClient,
  onSelectClient,
  accounts,
  activeAccount,
  onSelectAccount,
  onRefresh,
  onOpenNewClientModal,
}) => {
  const clientAccounts = currentClient
    ? accounts.filter((a) => a.client_id === currentClient.client_id)
    : [];

  return (
    <header className="h-14 bg-[#181C24] border-b border-[#282F3D] px-4 flex items-center justify-between select-none">
      {/* Brand & Mode */}
      <div className="flex items-center gap-6">
        <div className="flex items-center gap-2.5">
          <div className="w-8 h-8 rounded bg-exness-yellow flex items-center justify-center font-black text-black text-lg tracking-tighter">
            E
          </div>
          <div>
            <div className="font-extrabold text-white text-sm tracking-wider leading-none flex items-center gap-1.5">
              EXNESS <span className="text-exness-yellow font-normal">SIMULATOR</span>
            </div>
            <div className="text-[10px] text-[#848E9C] tracking-wide font-mono leading-none mt-0.5">
              Zentrix Partner Bridge
            </div>
          </div>
        </div>

        {/* Tab Switcher */}
        <nav className="flex items-center gap-1 bg-[#131722] p-1 rounded border border-[#282F3D]">
          <button
            onClick={() => setCurrentTab('terminal')}
            className={`flex items-center gap-1.5 px-3 py-1.5 rounded text-xs font-semibold transition ${
              currentTab === 'terminal'
                ? 'bg-exness-yellow text-black shadow font-bold'
                : 'text-[#848E9C] hover:text-white'
            }`}
          >
            <TrendingUp className="w-3.5 h-3.5" /> WebTrader
          </button>
          <button
            onClick={() => setCurrentTab('personal')}
            className={`flex items-center gap-1.5 px-3 py-1.5 rounded text-xs font-semibold transition ${
              currentTab === 'personal'
                ? 'bg-exness-yellow text-black shadow font-bold'
                : 'text-[#848E9C] hover:text-white'
            }`}
          >
            <User className="w-3.5 h-3.5" /> Khu Vực Cá Nhân
          </button>
          <button
            onClick={() => setCurrentTab('chaos')}
            className={`flex items-center gap-1.5 px-3 py-1.5 rounded text-xs font-semibold transition ${
              currentTab === 'chaos'
                ? 'bg-exness-yellow text-black shadow font-bold'
                : 'text-[#848E9C] hover:text-white'
            }`}
          >
            <Zap className="w-3.5 h-3.5" /> Dev & Chaos Tools
          </button>
        </nav>
      </div>

      {/* Right Controls: Client Switcher & Account Switcher */}
      <div className="flex items-center gap-3">
        {/* Client Switcher */}
        <div className="flex items-center gap-2 bg-[#131722] px-3 py-1.5 rounded border border-[#282F3D] text-xs">
          <span className="text-[#848E9C]">Trader:</span>
          <select
            value={currentClient?.client_id || ''}
            onChange={(e) => {
              const cl = clients.find((c) => c.client_id === e.target.value);
              if (cl) onSelectClient(cl);
            }}
            className="bg-transparent text-white font-semibold focus:outline-none cursor-pointer"
          >
            {clients.map((c) => (
              <option key={c.client_id} value={c.client_id} className="bg-[#181C24] text-white">
                {c.name} {c.is_partner ? '(IB)' : ''}
              </option>
            ))}
          </select>
          <button
            onClick={onOpenNewClientModal}
            title="Thêm Trader Mới"
            className="p-1 hover:bg-[#2A3140] rounded text-exness-yellow"
          >
            <Plus className="w-3.5 h-3.5" />
          </button>
        </div>

        {/* Account Switcher */}
        {clientAccounts.length > 0 && (
          <div className="flex items-center gap-2 bg-[#131722] px-3 py-1.5 rounded border border-[#282F3D] text-xs">
            <span className="text-[#848E9C]">Tài khoản:</span>
            <select
              value={activeAccount?.account_number || ''}
              onChange={(e) => {
                const acc = accounts.find((a) => a.account_number === e.target.value);
                if (acc) onSelectAccount(acc);
              }}
              className="bg-transparent text-amber-300 font-mono font-bold focus:outline-none cursor-pointer"
            >
              {clientAccounts.map((a) => (
                <option key={a.account_number} value={a.account_number} className="bg-[#181C24] text-white">
                  #{a.account_number} ({a.platform} {a.currency})
                </option>
              ))}
            </select>
          </div>
        )}

        {/* Refresh Button */}
        <button
          onClick={onRefresh}
          title="Làm mới trạng thái"
          className="p-2 hover:bg-[#222834] rounded text-[#848E9C] hover:text-white transition"
        >
          <RefreshCw className="w-4 h-4" />
        </button>
      </div>
    </header>
  );
};
