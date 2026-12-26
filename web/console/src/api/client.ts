import type {
  ApiResponse,
  AuthCredentials,
  AuthSessionData,
  AuthUser,
} from './contracts';

const API_BASE_PATH = '/api';

export type AuthErrorKind =
  | 'invalid_credentials'
  | 'username_unavailable'
  | 'invalid_registration'
  | 'invalid_captcha'
  | 'invalid_invitation'
  | 'invitation_unavailable'
  | 'unauthorized'
  | 'rate_limited'
  | 'edge_blocked'
  | 'network'
  | 'unknown';

export class AuthClientError extends Error {
  readonly kind: AuthErrorKind;
  readonly status?: number;

  constructor(kind: AuthErrorKind, status?: number) {
    super('Authentication request failed.');
    this.name = 'AuthClientError';
    this.kind = kind;
    this.status = status;
  }
}

type AuthListener = (user: AuthUser | null) => void;

let memorySession: AuthSessionData | null = null;
let memorySessionIssuedAt = 0;
let sessionGeneration = 0;
let sessionLifecycle = 0;
let refreshAttempt: {
  generation: number;
  controller: AbortController;
  promise: Promise<AuthSessionData>;
} | null = null;
let logoutPromise: Promise<void> | null = null;
let authMutationTail: Promise<void> = Promise.resolve();
const authListeners = new Set<AuthListener>();
const PORTAL_SESSION_KEY = 'ztapi.portal.session';
const PORTAL_LOGIN_REQUIRED_KEY = 'ztapi.portal.login-required';
let portalBootstrap: Promise<AuthSessionData> | null = null;
let portalLoginRequired = false;
let portalExchangeFailed = false;
let portalExchanging = false;

function portalStorage<T>(operation: (storage: Storage) => T): T | undefined {
  try { return operation(window.sessionStorage); } catch { return undefined; }
}

function persistPortalSession(session: AuthSessionData | null) {
  portalStorage((storage) => {
    if (session?.ephemeral === true) {
      storage.setItem(PORTAL_SESSION_KEY, JSON.stringify(session));
    } else {
      storage.removeItem(PORTAL_SESSION_KEY);
    }
  });
}

function requirePortalLogin(required: boolean) {
  portalLoginRequired = required;
  portalStorage((storage) => {
    if (required) storage.setItem(PORTAL_LOGIN_REQUIRED_KEY, '1');
    else storage.removeItem(PORTAL_LOGIN_REQUIRED_KEY);
  });
}

export function portalHandoffLoginRequired() {
  return portalLoginRequired || portalStorage((storage) => storage.getItem(PORTAL_LOGIN_REQUIRED_KEY)) === '1';
}

export function portalHandoffFailed() {
  return portalExchangeFailed;
}

export function portalHandoffInFlight() {
  return portalExchanging;
}

function storedPortalUser(): number | undefined {
  const session = portalStorage((storage) => {
    const raw = storage.getItem(PORTAL_SESSION_KEY);
    return raw === null ? null : JSON.parse(raw) as unknown;
  });
  return isAuthSessionData(session) && session.ephemeral === true ? session.user.id : undefined;
}

// Called synchronously before the browser router or React effects can see the fragment.
export function bootstrapPortalHandoff() {
  if (window.location.pathname !== '/console/wallet') return false;
  const params = new URLSearchParams(window.location.hash.slice(1));
  if (!params.has('handoff')) return false;
  const code = params.get('handoff') ?? '';
  const billing = params.get('section') === 'topup-history-heading';
  const valid = params.getAll('handoff').length === 1 && /^[A-Za-z0-9_-]{43}$/.test(code);
  window.history.replaceState(window.history.state, '', '/console/wallet' + (billing ? '#topup-history-heading' : ''));
  portalExchanging = true;
  clearAuthSession();
  const generation = sessionGeneration;
  requirePortalLogin(true);
  portalStorage((storage) => storage.removeItem('ztapi.usdt.pending_trade_no'));
  portalBootstrap = queueAuthMutation(async () => {
    if (!valid) throw new AuthClientError('unauthorized', 401);
    const session = await performAuthSessionRequest('/auth/portal-handoff/exchange', {
      method: 'POST', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ code }),
    });
    if (session.ephemeral !== true || (session.page !== 'topup' && session.page !== 'billing')) {
      throw new AuthClientError('unknown');
    }
    if (generation !== sessionGeneration) throw new AuthClientError('unauthorized', 401);
    portalExchanging = false;
    setAuthSession(session);
    return session;
  }).catch((error: unknown) => {
    if (generation === sessionGeneration) {
      portalExchanging = false;
      portalExchangeFailed = true;
      notifyAuthListeners();
    }
    throw error;
  });
  // React may subscribe before or after this request finishes.
  const started = portalBootstrap;
  void started.finally(() => {
    if (portalBootstrap === started) portalBootstrap = null;
  }).catch(() => {});
  return true;
}

const SESSION_HINT = 'ztapi.auth.has_session';

function hasSessionHint() {
  try { return window.localStorage.getItem(SESSION_HINT) === '1'; }
  catch { return false; }
}

function rememberSession(present: boolean) {
  try {
    if (present) window.localStorage.setItem(SESSION_HINT, '1');
    else window.localStorage.removeItem(SESSION_HINT);
  } catch { /* Private storage is optional; protected routes still probe the cookie. */ }
}

// null means "not probed", not a rejected or expired session.
export function initializeAuthSession(): Promise<AuthSessionData | null> {
  if (portalBootstrap !== null) return portalBootstrap;
  if (portalHandoffLoginRequired()) return Promise.reject(new AuthClientError('unauthorized', 401));
  if (memorySession !== null) return Promise.resolve(memorySession);
  if (!refreshAttempt && storedPortalUser() === undefined && !hasSessionHint()) return Promise.resolve(null);
  return refreshSession();
}

function queueAuthMutation<T>(operation: () => Promise<T>): Promise<T> {
  const result = authMutationTail.then(operation, operation);
  authMutationTail = result.then(
    () => undefined,
    () => undefined,
  );
  return result;
}

function notifyAuthListeners() {
  const user = memorySession?.user ?? null;
  authListeners.forEach((listener) => listener(user));
}

export function getAuthSession() {
  return memorySession;
}

export function getAuthSessionExpiryMs(): number | null {
  if (memorySession === null) {
    return null;
  }
  return memorySessionIssuedAt + memorySession.expires_in * 1000;
}

// JWT refreshes retain this identity; explicit login/logout never do.
export function getAuthSessionLifecycle() {
  return sessionLifecycle;
}

export function setAuthSession(session: AuthSessionData) {
  sessionGeneration += 1;
  sessionLifecycle += 1;
  refreshAttempt?.controller.abort();
  refreshAttempt = null;
  memorySession = session;
  memorySessionIssuedAt = Date.now();
  persistPortalSession(session);
  requirePortalLogin(false);
  portalExchangeFailed = false;
  notifyAuthListeners();
}

export function clearAuthSession() {
  if (memorySession?.ephemeral === true || storedPortalUser() !== undefined) requirePortalLogin(true);
  sessionGeneration += 1;
  sessionLifecycle += 1;
  refreshAttempt?.controller.abort();
  refreshAttempt = null;
  memorySession = null;
  memorySessionIssuedAt = 0;
  persistPortalSession(null);
  notifyAuthListeners();
}

export function subscribeAuthSession(listener: AuthListener) {
  authListeners.add(listener);

  return () => {
    authListeners.delete(listener);
  };
}

function classifyServerError(message: unknown, status: number): AuthErrorKind {
  if (status === 429) return 'rate_limited';
  if (status === 456) return 'edge_blocked';
  if (status >= 500) return 'unknown';

  const normalized = typeof message === 'string' ? message.trim().toLowerCase() : '';

  if (status === 400 && normalized === 'invalid captcha') {
    return 'invalid_captcha';
  }

  if (status === 400 && normalized === 'invalid invitation code') {
    return 'invalid_invitation';
  }

  if (status === 409 && normalized === 'invitation temporarily unavailable') {
    return 'invitation_unavailable';
  }

  if (
    normalized.includes('invalid credentials') ||
    normalized.includes('invalid username or password')
  ) {
    return 'invalid_credentials';
  }

  if (
    normalized.includes('username unavailable') ||
    normalized.includes('username already exists') ||
    normalized.includes('username is taken')
  ) {
    return 'username_unavailable';
  }

  if (
    normalized.includes('invalid registration') ||
    normalized.includes('invalid registration input')
  ) {
    return 'invalid_registration';
  }

  if (
    status === 401 ||
    normalized.includes('invalid session') ||
    normalized === 'unauthorized'
  ) {
    return 'unauthorized';
  }

  return 'unknown';
}

function isApiResponse<T>(value: unknown): value is ApiResponse<T> {
  if (typeof value !== 'object' || value === null || !('success' in value)) {
    return false;
  }

  if (value.success === true) {
    return true;
  }

  return value.success === false && 'message' in value;
}

async function readResponse<T>(
  response: Response,
  returnFullResponse = false,
): Promise<T> {
  const status = response.status;
  if (status === 429 || status === 456 || status >= 500) {
    throw new AuthClientError(classifyServerError(undefined, status), status);
  }

  let body: unknown;

  try {
    body = await response.json();
  } catch {
    throw new AuthClientError(status === 403 ? 'edge_blocked' : 'unknown', status);
  }

  if (!isApiResponse<T>(body) || (status === 403 && body.success !== false)) {
    throw new AuthClientError(status === 403 ? 'edge_blocked' : 'unknown', status);
  }

  if (!response.ok || body.success === false) {
    const message = body.success === false ? body.message : undefined;
    throw new AuthClientError(classifyServerError(message, response.status), response.status);
  }

  return (returnFullResponse ? body : body.data) as T;
}

function isAuthSessionData(value: unknown): value is AuthSessionData {
  if (typeof value !== 'object' || value === null) {
    return false;
  }

  const candidate = value as Partial<AuthSessionData>;
  const user = candidate.user as Partial<AuthUser> | undefined;

  return (
    typeof candidate.access_token === 'string' &&
    candidate.access_token.length > 0 &&
    typeof candidate.expires_in === 'number' &&
    Number.isFinite(candidate.expires_in) &&
    candidate.expires_in > 0 &&
    typeof user === 'object' &&
    user !== null &&
    typeof user.id === 'number' &&
    Number.isInteger(user.id) &&
    user.id > 0 &&
    typeof user.username === 'string' &&
    user.username.length > 0 &&
    typeof user.role === 'number' &&
    Number.isInteger(user.role) &&
    typeof user.group === 'string'
  );
}

async function performAuthSessionRequest(
  path: string,
  init: RequestInit,
): Promise<AuthSessionData> {
  const session = await performRequest<unknown>(path, init, false, false);

  if (!isAuthSessionData(session)) {
    throw new AuthClientError('unknown');
  }

  return session;
}

async function performRequest<T>(
  path: string,
  init: RequestInit,
  retryUnauthorized: boolean,
  attachAccessToken: boolean,
  returnFullResponse = false,
): Promise<T> {
  const sessionAtRequest = attachAccessToken ? memorySession : null;
  const tokenAtRequest = sessionAtRequest?.access_token;
  const userAtRequest = sessionAtRequest?.user.id;
  const lifecycleAtRequest = sessionLifecycle;
  const headers = new Headers(init.headers);
  headers.set('Accept', 'application/json');

  if (tokenAtRequest !== undefined && userAtRequest !== undefined) {
    headers.set('Authorization', `Bearer ${tokenAtRequest}`);
    headers.set('New-Api-User', String(userAtRequest));
  }

  let response: Response;

  try {
    response = await fetch(`${API_BASE_PATH}${path}`, {
      ...init,
      headers,
      credentials: 'include',
      // Account data is always read from the server. It also keeps a stale
      // cached answer — a 404 from before a route existed, say — from
      // outliving the release that fixed it.
      cache: 'no-store',
    });
  } catch (error) {
    if (init.signal?.aborted) throw error;
    throw new AuthClientError('network');
  }

  const method = (init.method ?? 'GET').toUpperCase();
  const canReplayOn401 =
    method === 'GET' || method === 'HEAD' || headers.has('Idempotency-Key');

  if (
    response.status === 401 &&
    retryUnauthorized &&
    canReplayOn401 &&
    tokenAtRequest !== undefined &&
    userAtRequest !== undefined
  ) {
    const currentSession = memorySession;
    if (
      currentSession === null ||
      sessionLifecycle !== lifecycleAtRequest ||
      currentSession.user.id !== userAtRequest
    ) {
      throw new AuthClientError('unauthorized', 401);
    }

    try {
      if (currentSession.access_token === tokenAtRequest) {
        await refreshSession();
      }
    } catch (error) {
      if (
        error instanceof AuthClientError &&
        (error.kind === 'rate_limited' || error.kind === 'edge_blocked' || error.kind === 'network')
      ) {
        throw error;
      }

      if (
        sessionLifecycle === lifecycleAtRequest &&
        memorySession?.access_token === tokenAtRequest
      ) {
        clearAuthSession();
      }

      throw new AuthClientError('unauthorized', 401);
    }

    if (
      memorySession === null ||
      sessionLifecycle !== lifecycleAtRequest ||
      memorySession.user.id !== userAtRequest
    ) {
      throw new AuthClientError('unauthorized', 401);
    }

    return performRequest<T>(path, init, false, true, returnFullResponse);
  }

  try {
    return await readResponse<T>(response, returnFullResponse);
  } catch (error) {
    if (
      error instanceof AuthClientError &&
      error.kind === 'unauthorized' &&
      tokenAtRequest !== undefined &&
      sessionLifecycle === lifecycleAtRequest &&
      memorySession?.access_token === tokenAtRequest
    ) {
      clearAuthSession();
    }

    throw error;
  }
}

export function authRequest<T>(
  path: string,
  init: RequestInit = {},
): Promise<T> {
  return performRequest<T>(`/auth${path}`, init, true, true);
}

export const apiClient = {
  get<T>(path: string, init: RequestInit = {}) {
    return performRequest<T>(
      path,
      { ...init, method: 'GET' },
      true,
      true,
    );
  },
  getResponse<T>(path: string, init: RequestInit = {}) {
    return performRequest<T>(
      path,
      { ...init, method: 'GET' },
      true,
      true,
      true,
    );
  },
  post<T>(path: string, body?: unknown, init: RequestInit = {}) {
    const headers = new Headers(init.headers);
    let requestBody = init.body;

    if (body !== undefined) {
      headers.set('Content-Type', 'application/json');
      requestBody = JSON.stringify(body);
    }

    return performRequest<T>(
      path,
      {
        ...init,
        method: 'POST',
        headers,
        body: requestBody,
      },
      true,
      true,
    );
  },
  put<TResponse, TBody>(
    path: string,
    body: TBody,
    init: RequestInit = {},
  ) {
    const headers = new Headers(init.headers);
    headers.set('Content-Type', 'application/json');

    return performRequest<TResponse>(
      path,
      {
        ...init,
        method: 'PUT',
        headers,
        body: JSON.stringify(body),
      },
      true,
      true,
    );
  },
  delete<T>(path: string, init: RequestInit = {}) {
    return performRequest<T>(
      path,
      { ...init, method: 'DELETE' },
      true,
      true,
    );
  },
};

export function refreshSession(): Promise<AuthSessionData> {
  const generation = sessionGeneration;

  if (
    refreshAttempt !== null &&
    refreshAttempt.generation === generation
  ) {
    return refreshAttempt.promise;
  }

  const expectedUser = memorySession?.user.id ?? storedPortalUser();
  const portal = memorySession?.ephemeral === true || storedPortalUser() !== undefined;
  const headers = new Headers();
  if (expectedUser !== undefined) headers.set('New-Api-User', String(expectedUser));
  if (portal) headers.set('X-ZTAPI-Portal-Session', '1');
  const controller = new AbortController();
  const promise = queueAuthMutation(() =>
    performAuthSessionRequest(
      '/auth/refresh',
      { method: 'POST', signal: controller.signal, headers },
    ),
  )
    .catch((error: unknown) => {
      // Only a real server rejection may remove the persistent account hint.
      if (generation === sessionGeneration && !portal && error instanceof AuthClientError &&
          error.status === 401 && error.kind === 'unauthorized') rememberSession(false);
      throw error;
    })
    .then((session) => {
      if ((expectedUser !== undefined && session.user.id !== expectedUser) || (portal && session.ephemeral !== true)) {
        throw new AuthClientError('unauthorized', 401);
      }
      if (generation === sessionGeneration) {
        sessionGeneration += 1;
        if (memorySession?.user.id !== session.user.id) sessionLifecycle += 1;
        memorySession = session;
        memorySessionIssuedAt = Date.now();
        persistPortalSession(session);
        if (!portal && session.ephemeral !== true) rememberSession(true);
        requirePortalLogin(false);
        notifyAuthListeners();
      }

      return session;
    })
    .catch((error: unknown) => {
      if (
        generation === sessionGeneration &&
        (memorySession === null ||
          (error instanceof AuthClientError && error.kind === 'unauthorized'))
      ) {
        sessionGeneration += 1;
        sessionLifecycle += 1;
        memorySession = null;
        memorySessionIssuedAt = 0;
        if (portal || expectedUser !== undefined) requirePortalLogin(true);
        persistPortalSession(null);
        notifyAuthListeners();
      }

      throw error;
    })
    .finally(() => {
      if (refreshAttempt?.promise === promise) {
        refreshAttempt = null;
      }
    });

  refreshAttempt = { generation, controller, promise };
  return promise;
}

async function submitCredentials(
  path: '/auth/login' | '/auth/register',
  credentials: AuthCredentials,
) {
  return queueAuthMutation(async () => {
    clearAuthSession();
    const generation = sessionGeneration;

    const session = await performAuthSessionRequest(
      path,
      {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(credentials),
      },
    );

    if (generation !== sessionGeneration) {
      throw new AuthClientError('unauthorized');
    }

    if (session.ephemeral !== true) rememberSession(true);
    setAuthSession(session);
    return session;
  });
}

export function login(credentials: AuthCredentials) {
  return submitCredentials('/auth/login', credentials);
}

export function register(credentials: AuthCredentials) {
  return submitCredentials('/auth/register', credentials);
}

export function logoutSession(): Promise<void> {
  if (logoutPromise !== null) {
    return logoutPromise;
  }

  if (!memorySession?.ephemeral && storedPortalUser() === undefined && !portalHandoffLoginRequired()) {
    rememberSession(false);
  }
  clearAuthSession();

  const request = queueAuthMutation(() =>
    performRequest<unknown>(
      '/auth/logout',
      { method: 'POST' },
      false,
      true,
    ),
  )
    .then(() => undefined)
    .catch(() => {
      // Local logout is authoritative even when the server is unavailable.
    })
    .finally(() => {
      if (logoutPromise === request) {
        logoutPromise = null;
      }
    });
  logoutPromise = request;
  return request;
}

export function authErrorMessage(error: unknown) {
  if (error instanceof AuthClientError) {
    switch (error.kind) {
      case 'invalid_credentials':
        return '账号或密码错误';
      case 'username_unavailable':
        return '账号不可用，请更换后重试';
      case 'invalid_registration':
        return '账号格式或密码不符合要求';
      case 'invalid_captcha':
        return '验证码错误或已过期，请输入新的验证码';
      case 'invalid_invitation':
        return '邀请码无效，请核对或清除邀请码后普通注册。';
      case 'invitation_unavailable':
        return '推广活动暂不可用，可移除邀请码后继续注册';
      case 'rate_limited':
        return '请求过于频繁，请稍后再试';
      case 'edge_blocked':
        return '请求触发安全防护拦截，请刷新页面或切换网络后重试';
      case 'network':
        return '网络连接异常，请检查网络或代理设置后重试';
      case 'unauthorized':
      case 'unknown':
        break;
    }
  }

  return '服务暂不可用，请稍后重试';
}
