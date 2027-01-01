import React, { useEffect, useState } from 'react';
import { ApiError } from '../../lib/api';
import { SecondaryButton } from '../ui';

const REFUSED: Record<string, string> = {
  HAS_DOWNLINE: 'Còn người đứng dưới khách này. Hãy xoá hoặc chuyển họ sang nhánh khác trước.',
  EARNED_FROM_OTHERS: 'Khách này đã được chia hoa hồng từ lệnh của người khác. Hãy xoá hoặc reset tài khoản của những người đó trước.',
  ALREADY_RELEASED: 'Hoa hồng của các lệnh này đã được giải ngân nên không xoá được.',
  HAS_WITHDRAWAL: 'Khách này đã rút tiền hoặc còn lệnh rút chưa xong nên không xoá được.',
  HAS_PAYOUT: 'Sàn đã trả rebate cho khách này trên blockchain nên không xoá được.',
  STILL_PROCESSING: 'Zentrix đang xử lý lệnh của tài khoản này. Hãy thử lại sau ít phút.',
  PURGE_DISABLED: 'Zentrix chỉ cho xoá dữ liệu của sàn test. Sàn này chưa được bật (BROKER_TEST_CODES).',
  ZENTRIX_UNAVAILABLE: 'Zentrix chưa xử lý được yêu cầu, nên chưa xoá gì. Hãy thử lại.',
};

interface Props {
  title: string;
  body: string;
  action: string;
  onConfirm: () => Promise<unknown>;
  onClose: () => void;
}

export const ConfirmErase: React.FC<Props> = ({ title, body, action, onConfirm, onClose }) => {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => e.key === 'Escape' && !busy && onClose();
    document.addEventListener('keydown', onKey);
    return () => document.removeEventListener('keydown', onKey);
  }, [onClose, busy]);

  const confirm = async () => {
    setBusy(true);
    setError('');
    try {
      await onConfirm();
      onClose();
    } catch (err) {
      const { code, message } = err as ApiError;
      setError((code && REFUSED[code]) || message);
      setBusy(false);
    }
  };

  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/60 p-4" onMouseDown={(e) => e.target === e.currentTarget && !busy && onClose()}>
      <div role="alertdialog" aria-modal="true" aria-labelledby="erase-title" aria-describedby="erase-body" className="w-full max-w-md rounded-xl border border-line bg-surface-2 shadow-2xl shadow-black/50">
        <div className="space-y-3 px-5 py-4">
          <h2 id="erase-title" className="text-base font-semibold">
            {title}
          </h2>
          <p id="erase-body" className="text-pretty text-[13px] text-muted">
            {body}
          </p>
          {error && (
            <p role="alert" className="rounded-lg bg-danger/10 px-2.5 py-1.5 text-xs text-danger">
              {error}
            </p>
          )}
        </div>
        <div className="flex justify-end gap-2 border-t border-line px-5 py-3">
          <SecondaryButton autoFocus disabled={busy} onClick={onClose}>
            Huỷ
          </SecondaryButton>
          <button
            type="button"
            disabled={busy}
            onClick={confirm}
            className="inline-flex h-9 shrink-0 items-center justify-center rounded-lg bg-danger px-4 text-sm font-medium text-bg hover:opacity-90 disabled:opacity-50"
          >
            {busy ? 'Đang xử lý…' : action}
          </button>
        </div>
      </div>
    </div>
  );
};
