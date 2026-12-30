import React, { useState } from 'react';
import { Trade, Clawback } from '../../types';
import { WebhookInspector } from './WebhookInspector';
import { ApiError, api } from '../../lib/api';
import { pushProblem } from '../../lib/format';
import { AlertTriangle, FileText, Send } from 'lucide-react';

const CLAWBACK_ERRORS: Record<string, string> = {
  INVALID_DATE: 'Ngày sao kê không hợp lệ.',
  PAST_DATE: 'Ngày sao kê phải từ hôm nay (giờ UTC) trở đi, vì Zentrix đã đọc sao kê của các ngày trước.',
};

interface ChaosPanelProps {
  closedTrades: Trade[];
  clawbacks: Clawback[];
  onRefreshState: () => void;
}

export const ChaosPanel: React.FC<ChaosPanelProps> = ({
  closedTrades,
  clawbacks,
  onRefreshState,
}) => {
  const [selectedTicket, setSelectedTicket] = useState<string>('');
  const [clawbackAmount, setClawbackAmount] = useState<string>('20.00');
  const [clawbackReason, setClawbackReason] = useState<'SCALPING' | 'FRAUD' | 'CHARGEBACK' | 'OTHER'>('SCALPING');
  const [statementDate, setStatementDate] = useState<string>(new Date().toISOString().slice(0, 10));
  const [statementJson, setStatementJson] = useState<any>(null);
  const [loading, setLoading] = useState<boolean>(false);
  const currency = closedTrades.find((t) => t.ticket === selectedTicket)?.rebate_currency;

  const handlePushAll = async () => {
    setLoading(true);
    try {
      const { webhooks } = await api.pushAll();
      onRefreshState();
      const failed = webhooks.filter((r) => !r.delivered);
      alert(
        failed.length === 0
          ? 'Đã gửi toàn bộ sự kiện tồn đọng sang Zentrix!'
          : `Zentrix chưa nhận hết: ${failed.length}/${webhooks.length} webhook có lỗi (${pushProblem(failed[0])}). Xem chi tiết ở danh sách webhook.`,
      );
    } catch (err: any) {
      alert('Lỗi push: ' + err.message);
    } finally {
      setLoading(false);
    }
  };

  const handleCreateClawback = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!selectedTicket) {
      alert('Vui lòng chọn một Ticket lệnh để thu hồi hoa hồng!');
      return;
    }
    setLoading(true);
    try {
      await api.createClawback({
        ticket: selectedTicket,
        amount: clawbackAmount,
        reason: clawbackReason,
        statement_date: statementDate,
      });
      onRefreshState();
      alert(`Đã tạo Clawback thành công cho Ticket #${selectedTicket}. Thu hồi sẽ được Zentrix xử lý khi kéo sao kê ngày ${statementDate}.`);
    } catch (err: any) {
      alert('Lỗi tạo clawback: ' + ((err instanceof ApiError && err.code && CLAWBACK_ERRORS[err.code]) || err.message));
    } finally {
      setLoading(false);
    }
  };

  const handleFetchStatement = async () => {
    setLoading(true);
    try {
      const data = await api.getStatement(statementDate);
      setStatementJson(data);
    } catch (err: any) {
      alert('Lỗi xem sao kê: ' + err.message);
    } finally {
      setLoading(false);
    }
  };

  return (
    <div className="flex-1 overflow-y-auto p-6 bg-[#0F1218] text-[#EAECEF] space-y-6">
      <WebhookInspector />

      {/* Top Section: Presets & Controls */}
      <div className="grid grid-cols-1 md:grid-cols-2 gap-4">
        <div className="bg-[#181C24] p-5 rounded-lg border border-[#282F3D] flex flex-col justify-between">
          <div>
            <div className="flex items-center gap-2 text-emerald-400 font-bold text-sm mb-1">
              <Send className="w-4 h-4" /> Đẩy Tất Cả Webhook Tồn Đọng
            </div>
            <p className="text-xs text-[#848E9C]">
              Bắn toàn bộ clients, accounts và trades chưa được push sang Zentrix Ingestion Service.
            </p>
          </div>
          <button
            onClick={handlePushAll}
            disabled={loading}
            className="mt-4 bg-emerald-600 hover:bg-emerald-500 text-white font-bold py-2 px-4 rounded text-xs transition shadow"
          >
            Bắn Webhook (Push All)
          </button>
        </div>

        <div className="bg-[#181C24] p-5 rounded-lg border border-[#282F3D] flex flex-col justify-between">
          <div>
            <div className="flex items-center gap-2 text-cyan-400 font-bold text-sm mb-1">
              <FileText className="w-4 h-4" /> Kéo Sao Kê Sàn (Statement Pull)
            </div>
            <p className="text-xs text-[#848E9C]">
              Xem trước JSON mà Zentrix Daily Puller sẽ nhận được khi gọi `GET /statements?date=`.
            </p>
          </div>
          <div className="mt-4 flex gap-2">
            <input
              type="date"
              value={statementDate}
              onChange={(e) => setStatementDate(e.target.value)}
              className="bg-[#131722] border border-[#282F3D] rounded px-2.5 py-1 text-xs font-mono text-white"
            />
            <button
              onClick={handleFetchStatement}
              disabled={loading}
              className="flex-1 bg-[#2A3140] hover:bg-[#384357] text-white font-medium py-1 px-3 rounded text-xs transition"
            >
              Xem JSON
            </button>
          </div>
        </div>
      </div>

      {/* Middle Section: Clawback Form */}
      <div className="bg-[#181C24] p-6 rounded-lg border border-[#282F3D] space-y-4">
        <h3 className="font-bold text-base text-white flex items-center gap-2 border-b border-[#282F3D] pb-3">
          <AlertTriangle className="w-5 h-5 text-rose-400" /> Giả Lập Thu Hồi Hoa Hồng Sàn (Clawback Simulator)
        </h3>
        <p className="text-xs text-[#848E9C]">
          Khi sàn Exness phát hiện Trader vi phạm quy chế (đánh scalping dưới 2 phút, gian lận, chargeback), sàn sẽ đưa dòng Clawback vào sao kê ngày để Zentrix tự động cấn trừ hoa hồng của F0/F1/F2.
        </p>

        <form onSubmit={handleCreateClawback} className="grid grid-cols-1 md:grid-cols-4 gap-4 items-end">
          <div>
            <label className="text-xs text-[#848E9C] block mb-1">Chọn Ticket Lệnh:</label>
            <select
              value={selectedTicket}
              onChange={(e) => setSelectedTicket(e.target.value)}
              className="w-full bg-[#131722] border border-[#282F3D] rounded px-3 py-2 text-xs font-mono text-white focus:outline-none focus:border-rose-400"
            >
              <option value="">-- Chọn Ticket đã đóng --</option>
              {closedTrades.map((t) => (
                <option key={t.ticket} value={t.ticket}>
                  #{t.ticket} - {t.symbol} {t.lots} Lots (Hoa hồng: {t.rebate_amount} {t.rebate_currency})
                </option>
              ))}
            </select>
          </div>

          <div>
            <label className="text-xs text-[#848E9C] block mb-1">Số tiền thu hồi{currency && ` (${currency})`}:</label>
            <input
              type="number"
              step="0.01"
              value={clawbackAmount}
              placeholder="Để trống: phần còn lại"
              onChange={(e) => setClawbackAmount(e.target.value)}
              className="w-full bg-[#131722] border border-[#282F3D] rounded px-3 py-2 text-xs font-mono text-white focus:outline-none focus:border-rose-400"
            />
          </div>

          <div>
            <label className="text-xs text-[#848E9C] block mb-1">Lý do thu hồi (Reason):</label>
            <select
              value={clawbackReason}
              onChange={(e) => setClawbackReason(e.target.value as any)}
              className="w-full bg-[#131722] border border-[#282F3D] rounded px-3 py-2 text-xs font-sans text-white focus:outline-none focus:border-rose-400"
            >
              <option value="SCALPING">SCALPING (Giao dịch lướt sóng quá ngắn)</option>
              <option value="FRAUD">FRAUD (Gian lận đối ứng)</option>
              <option value="CHARGEBACK">CHARGEBACK (Khiếu nại bồi hoàn)</option>
              <option value="OTHER">OTHER (Lý do khác)</option>
            </select>
          </div>

          <button
            type="submit"
            disabled={loading || !selectedTicket}
            className="w-full bg-rose-500 hover:bg-rose-600 disabled:opacity-50 text-white font-bold py-2 px-4 rounded text-xs transition shadow"
          >
            Tạo Clawback Vào Sao Kê
          </button>
        </form>

        {clawbacks.length > 0 && (
          <div className="mt-4 pt-3 border-t border-[#282F3D]">
            <h4 className="text-xs font-semibold text-rose-300 mb-2">Danh Sách Clawbacks Đã Tạo ({clawbacks.length}):</h4>
            <div className="space-y-1.5 max-h-36 overflow-y-auto font-mono text-xs">
              {clawbacks.map((c) => (
                <div key={c.clawback_id} className="bg-[#131722] p-2 rounded flex justify-between border border-[#282F3D]">
                  <span>ID: {c.clawback_id} (Ticket #{c.original_ticket})</span>
                  <span className="text-rose-400 font-bold">-{c.amount} {c.currency} ({c.reason})</span>
                  <span className="text-[#848E9C]">Ngày: {c.statement_date}</span>
                </div>
              ))}
            </div>
          </div>
        )}
      </div>

      {/* Statement Preview JSON Modal/Block */}
      {statementJson && (
        <div className="bg-[#181C24] p-5 rounded-lg border border-[#282F3D] space-y-2">
          <div className="flex items-center justify-between">
            <h4 className="font-bold text-sm text-cyan-400">
              Sao Kê Ngày {statementJson.statement_date} (Tổng: {statementJson.totals?.trade_count} lệnh, {statementJson.totals?.clawback_count} clawbacks)
            </h4>
            <button
              onClick={() => setStatementJson(null)}
              className="text-xs text-[#848E9C] hover:text-white"
            >
              Đóng
            </button>
          </div>
          <pre className="bg-[#131722] p-4 rounded text-xs font-mono text-emerald-400 overflow-x-auto max-h-64 border border-[#282F3D]">
            {JSON.stringify(statementJson, null, 2)}
          </pre>
        </div>
      )}

    </div>
  );
};
