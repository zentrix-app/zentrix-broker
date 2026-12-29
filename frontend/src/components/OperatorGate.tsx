import React, { useCallback, useEffect, useState } from 'react';
import { api, ApiError } from '../lib/api';
import { getOperatorToken, onLocked, setOperatorToken } from '../lib/operator';
import { Brand, PrimaryButton } from './ui';

type Gate = 'checking' | 'open' | 'locked' | 'off';

const HTTP_UNAUTHORIZED = 401;
const CONTROLS_OFF = 'SIM_CONTROLS_OFF';

/** Asks for the operator token before anything of the simulator is shown. */
export const OperatorGate: React.FC<{ children: React.ReactNode }> = ({ children }) => {
  const [gate, setGate] = useState<Gate>('checking');
  const [token, setToken] = useState('');
  const [error, setError] = useState('');

  const check = useCallback(async () => {
    try {
      await api.config();
      setGate('open');
      return true;
    } catch (e) {
      const { status, code } = e as ApiError;
      if (code === CONTROLS_OFF) setGate('off');
      else if (status === HTTP_UNAUTHORIZED) setGate('locked');
      else setGate('open'); // the app shows its own offline state
      return false;
    }
  }, []);

  useEffect(() => {
    void check();
    return onLocked(() => setGate((g) => (g === 'open' ? 'locked' : g)));
  }, [check]);

  const submit = async (e: React.FormEvent) => {
    e.preventDefault();
    setError('');
    setOperatorToken(token.trim());
    if (await check()) setToken('');
    else if (getOperatorToken()) {
      setOperatorToken('');
      setError('Mã không đúng');
    }
  };

  if (gate === 'open') return <>{children}</>;
  if (gate === 'checking') return <div className="h-dvh bg-bg" />;
  return (
    <main className="flex h-dvh items-center justify-center bg-bg px-4 text-fg">
      <form onSubmit={submit} className="w-full max-w-sm rounded-xl border border-line bg-surface p-6">
        <Brand onClick={() => undefined} />
        {gate === 'off' ? (
          <p className="mt-5 text-sm text-muted">Máy chủ chưa đặt SIM_ADMIN_TOKEN nên trang này đang khóa.</p>
        ) : (
          <>
            <label htmlFor="operator-token" className="mt-5 block text-sm font-medium">
              Mã quản trị
            </label>
            <input
              id="operator-token"
              type="password"
              autoComplete="off"
              autoFocus
              value={token}
              onChange={(e) => setToken(e.target.value)}
              aria-invalid={Boolean(error)}
              aria-describedby="operator-token-note"
              className="mt-2 h-10 w-full rounded-lg border border-line bg-bg px-3 text-sm text-fg outline-none focus:border-primary"
            />
            <p id="operator-token-note" className={error ? 'mt-2 text-xs text-sell' : 'mt-2 text-xs text-muted'}>
              {error || 'Trang này thao tác thay mọi khách của sàn, chỉ dành cho người vận hành.'}
            </p>
            <PrimaryButton type="submit" disabled={!token.trim()} className="mt-5 w-full">
              Mở khóa
            </PrimaryButton>
          </>
        )}
      </form>
    </main>
  );
};
