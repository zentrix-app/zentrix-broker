interface Env {
  ASSETS: {
    fetch(request: Request): Promise<Response>;
  };
  SIM_BACKEND_URL?: string;
  CF_ACCESS_CLIENT_ID?: string;
  CF_ACCESS_CLIENT_SECRET?: string;
}

const DEFAULT_BACKEND_URL = 'https://broker-origin.zentrix.cash';

const PROXY_PREFIXES = [
  '/sim/',
  '/my/',
  '/login',
  '/logout',
  '/statements',
  '/health',
  '/oauth/',
  '/authorize',
  '/token',
  '/jwks',
  '/.well-known/',
];

function shouldProxy(pathname: string): boolean {
  if (pathname === '/sim') return true;
  return PROXY_PREFIXES.some((prefix) => pathname.startsWith(prefix));
}

export default {
  async fetch(request: Request, env: Env): Promise<Response> {
    const url = new URL(request.url);

    if (shouldProxy(url.pathname)) {
      const backendBase = (env.SIM_BACKEND_URL || DEFAULT_BACKEND_URL).replace(/\/+$/, '');
      const targetUrl = new URL(`${url.pathname}${url.search}`, backendBase);

      const headers = new Headers(request.headers);
      headers.delete('host');
      if (env.CF_ACCESS_CLIENT_ID && env.CF_ACCESS_CLIENT_SECRET) {
        headers.set('CF-Access-Client-Id', env.CF_ACCESS_CLIENT_ID);
        headers.set('CF-Access-Client-Secret', env.CF_ACCESS_CLIENT_SECRET);
      }

      const method = request.method.toUpperCase();
      const hasBody = method !== 'GET' && method !== 'HEAD';

      return fetch(targetUrl.toString(), {
        method,
        headers,
        body: hasBody ? request.body : undefined,
        redirect: 'manual',
      });
    }

    return env.ASSETS.fetch(request);
  },
};
