import React, { useCallback, useEffect, useState } from 'react';
import { api, ApiError } from '../lib/api';
import { goToSignIn } from '../lib/mode';
import { getOperatorToken, onLocked, setOperatorToken } from '../lib/operator';
import { Brand, PrimaryButton, SecondaryButton } from './ui';

type Gate = 'checking' | 'open' | 'locked' | 'off';

const HTTP_UNAUTHORIZED = 401;
const CONTROLS_OFF = 'SIM_CONTROLS_OFF';
const NOT_OPERATOR = 'SIM_NOT_OPERATOR';

/** Asks an operator to sign in, or for the token of scripts, before anything of the simulator is shown. */
export const OperatorGate: React.FC<{ children: React.ReactNode }> = ({ children }) => {
  const [gate, setGate] = useState<Gate>('checking');
  const [token, setToken] = useState('');
  const [error, setError] = useState('');
  // Who is signed in without being an operator.
  const [stranger, setStranger] = useState('');

  const check = useCallback(async () => {
    try {
      await api.config();
      setGate('open');
      return true;
    } catch (e) {
      const { status, code, email } = e as ApiError;
      setStranger(code === NOT_OPERATOR ? (email ?? '') : '');
      if (code === CONTROLS_OFF) setGate('off');
      else if (status === HTTP_UNAUTHORIZED || code === NOT_OPERATOR) setGate('locked');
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
          <p className="mt-5 text-sm text-muted">Máy chủ chưa khai báo người vận hành (SIM_OPERATOR_EMAILS) nên trang này đang khóa.</p>
        ) : (
          <>
            <h1 className="mt-5 text-base font-semibold">Trang vận hành sàn</h1>
            <p className="mt-1.5 text-pretty text-[13px] text-muted">
              {stranger ? `${stranger} không có quyền vận hành. Hãy đăng nhập bằng email quản trị.` : 'Tạo F0, F1, F2 và giao dịch thay mọi khách. Đăng nhập bằng email quản trị của sàn.'}
            </p>
            <PrimaryButton onClick={goToSignIn} className="mt-4 w-full">
              {stranger ? 'Dùng tài khoản khác' : 'Đăng nhập bằng email'}
            </PrimaryButton>
            <details className="mt-5 border-t border-line pt-4" open={Boolean(error)}>
              <summary className="cursor-pointer text-[13px] text-muted">Dùng mã vận hành</summary>
              <label htmlFor="operator-token" className="mt-3 block text-[13px] font-medium">
                Mã vận hành
              </label>
              <input
                id="operator-token"
                type="password"
                autoComplete="off"
                value={token}
                onChange={(e) => setToken(e.target.value)}
                aria-invalid={Boolean(error)}
                aria-describedby={error ? 'operator-token-error' : undefined}
                className="mt-1.5 h-9 w-full rounded-lg border border-line bg-bg px-3 text-sm text-fg outline-none focus:border-primary"
              />
              {error && (
                <p id="operator-token-error" role="alert" className="mt-2 text-xs text-sell">
                  {error}
                </p>
              )}
              <SecondaryButton type="submit" disabled={!token.trim()} className="mt-3 w-full">
                Mở khóa
              </SecondaryButton>
            </details>
          </>
        )}
      </form>
    </main>
  );
};
