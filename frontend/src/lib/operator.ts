// The operator token opens /sim/*. It lives in this tab only and is never put in the build.
const TOKEN_KEY = 'zentrix-sim.operator';
const LOCKED_EVENT = 'zentrix-sim:locked';

export const getOperatorToken = (): string => sessionStorage.getItem(TOKEN_KEY) ?? '';

export function setOperatorToken(token: string): void {
  if (token) sessionStorage.setItem(TOKEN_KEY, token);
  else sessionStorage.removeItem(TOKEN_KEY);
}

export const reportLocked = (): boolean => window.dispatchEvent(new Event(LOCKED_EVENT));

export function onLocked(listener: () => void): () => void {
  window.addEventListener(LOCKED_EVENT, listener);
  return () => window.removeEventListener(LOCKED_EVENT, listener);
}
