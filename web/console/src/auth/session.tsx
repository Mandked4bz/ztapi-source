import {
  createContext,
  useContext,
  useEffect,
  useMemo,
  useState,
  type PropsWithChildren,
  type ReactNode,
} from 'react';
import { Navigate, useLocation } from 'react-router-dom';
import {
  clearAuthSession,
  getAuthSession,
  getAuthSessionExpiryMs,
  initializeAuthSession,
  portalHandoffFailed,
  portalHandoffInFlight,
  portalHandoffLoginRequired,
  login as loginRequest,
  logoutSession,
  refreshSession,
  register as registerRequest,
  subscribeAuthSession,
} from '../api/client';
import type { AuthCredentials, AuthUser } from '../api/contracts';
import { useLocale } from '../i18n/locale';
import { consoleReturnTo, isWorkbenchDestination } from '../features/auth/return-to';

type AuthState =
  | { status: 'loading'; user: null }
  | { status: 'unauthenticated'; user: null; unprobed?: boolean }
  | { status: 'authenticated'; user: AuthUser };

type AuthContextValue = AuthState & {
  ephemeral: boolean;
  passwordUpdated: boolean;
  finishPasswordUpdate: () => void;
  login: (credentials: AuthCredentials) => Promise<void>;
  register: (credentials: AuthCredentials) => Promise<void>;
  logout: () => Promise<void>;
};

const AuthContext = createContext<AuthContextValue | null>(null);

const PROACTIVE_REFRESH_LEAD_MS = 120_000;
const MIN_PROACTIVE_REFRESH_DELAY_MS = 30_000;

export function AuthProvider({ children }: PropsWithChildren) {
  const [passwordUpdated, setPasswordUpdated] = useState(false);
  const [state, setState] = useState<AuthState>({
    status: 'loading',
    user: null,
  });

  useEffect(() => {
    let active = true;
    let refreshTimer: ReturnType<typeof setTimeout> | undefined;

    const clearRefreshTimer = () => {
      if (refreshTimer !== undefined) {
        clearTimeout(refreshTimer);
        refreshTimer = undefined;
      }
    };

    const scheduleProactiveRefresh = () => {
      clearRefreshTimer();
      const expiryMs = getAuthSessionExpiryMs();
      if (!active || expiryMs === null || getAuthSession() === null) {
        return;
      }
      const delay = Math.max(
        MIN_PROACTIVE_REFRESH_DELAY_MS,
        expiryMs - Date.now() - PROACTIVE_REFRESH_LEAD_MS,
      );
      refreshTimer = setTimeout(() => {
        if (!active || getAuthSession() === null) {
          return;
        }
        void refreshSession().catch(() => {
          // Transient network failures keep the remaining in-memory token and retry before expiry.
          if (active && getAuthSession() !== null) {
            scheduleProactiveRefresh();
          }
        });
      }, delay);
    };

    const handleVisibilityChange = () => {
      if (!active || document.visibilityState !== 'visible' || getAuthSession() === null) {
        return;
      }
      const expiryMs = getAuthSessionExpiryMs();
      if (expiryMs !== null && Date.now() >= expiryMs - PROACTIVE_REFRESH_LEAD_MS) {
        void refreshSession().catch(() => {});
      }
    };

    document.addEventListener('visibilitychange', handleVisibilityChange);

    const unsubscribe = subscribeAuthSession((user) => {
      if (!active) {
        return;
      }

      if (user === null) {
        clearRefreshTimer();
        setState({ status: portalHandoffInFlight() ? 'loading' : 'unauthenticated', user: null });
      } else {
        setState({ status: 'authenticated', user });
        scheduleProactiveRefresh();
      }
    });

    void initializeAuthSession().then((session) => {
      if (active && getAuthSession() === session) {
        if (session === null) {
          setState({ status: 'unauthenticated', user: null, unprobed: true });
        } else {
          setState({ status: 'authenticated', user: session.user });
          scheduleProactiveRefresh();
        }
      }
    }).catch(() => {
      if (active) {
        setState({ status: 'unauthenticated', user: null });
      }
    });

    return () => {
      active = false;
      clearRefreshTimer();
      document.removeEventListener('visibilitychange', handleVisibilityChange);
      unsubscribe();
    };
  }, []);

  const value = useMemo<AuthContextValue>(
    () => ({
      ...state,
      ephemeral: state.status === 'authenticated' && getAuthSession()?.ephemeral === true,
      passwordUpdated,
      finishPasswordUpdate: () => {
        setPasswordUpdated(true);
        clearAuthSession();
      },
      login: async (credentials) => {
        await loginRequest(credentials);
        setPasswordUpdated(false);
      },
      register: async (credentials) => {
        await registerRequest(credentials);
        setPasswordUpdated(false);
      },
      logout: async () => {
        await logoutSession();
        setPasswordUpdated(false);
      },
    }),
    [state, passwordUpdated],
  );

  return <AuthContext.Provider value={value}>{children}</AuthContext.Provider>;
}

export function useAuth(): AuthContextValue;
export function useAuth(optional: true): AuthContextValue | null;
export function useAuth(optional = false) {
  const context = useContext(AuthContext);

  if (context === null && !optional) {
    throw new Error('useAuth must be used within AuthProvider.');
  }

  return context;
}

function SessionLoading() {
  const { t } = useLocale();
  return (
    <main className="session-loading" aria-live="polite" aria-busy="true">
      <img src="/brand/ztapi-mark.png" alt="" width="24" height="24" />
      <span>{t('正在确认会话...')}</span>
    </main>
  );
}

export function ProtectedRoute({ children }: { children: ReactNode }) {
  const auth = useAuth();
  const { status, passwordUpdated } = auth;
  const location = useLocation();
  const probe = auth.status === 'unauthenticated' && auth.unprobed && !portalHandoffLoginRequired();

  // Older HttpOnly cookies have no hint. The provider subscription consumes
  // this state on either outcome, including when navigation leaves mid-probe.
  useEffect(() => {
    if (probe && !getAuthSession() && !portalHandoffInFlight() && !portalHandoffLoginRequired()) {
      void refreshSession().catch(() => {});
    }
  }, [probe]);

  if (status === 'loading' || probe) {
    return <SessionLoading />;
  }

  if (status === 'unauthenticated') {
    return <Navigate to={`/login?redirect=${encodeURIComponent(`${location.pathname}${location.search}${location.hash}`)}`} replace
      state={passwordUpdated || portalHandoffFailed() ? { passwordUpdated, portalHandoffFailed: portalHandoffFailed() } : undefined} />;
  }

  return children;
}

export function PublicOnlyRoute({ children }: { children: ReactNode }) {
  const { status } = useAuth();
  const location = useLocation();

  if (status === 'loading') {
    return <SessionLoading />;
  }

  if (status === 'authenticated') {
    const target = consoleReturnTo(location.search);
    return isWorkbenchDestination(target) ? <ReplaceDocument target={target} /> : <Navigate to={target} replace />;
  }

  return children;
}

function ReplaceDocument({ target }: { target: string }) {
  useEffect(() => window.location.replace(target), [target]);
  return <SessionLoading />;
}
