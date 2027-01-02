import {
  createBrowserRouter,
  createMemoryRouter,
  Link,
  Navigate,
  redirectDocument,
  type RouteObject,
} from 'react-router-dom';
import { ProtectedRoute, PublicOnlyRoute } from '../auth/session';
import { ConsoleShell } from '../components/layout/ConsoleShell';
import { WorkbenchShell } from '../components/layout/WorkbenchShell';
import { LoginPage } from '../features/auth/LoginPage';
import { ForgotPasswordPage } from '../features/auth/ForgotPasswordPage';
import { RegisterPage } from '../features/auth/RegisterPage';
import { ResetPasswordPage } from '../features/auth/ResetPasswordPage';
import { DashboardPage } from '../features/dashboard/DashboardPage';
import { UsageGuidePage } from '../features/guide/UsageGuidePage';
import { KeysPage } from '../features/keys/KeysPage';
import { LogsPage } from '../features/logs/LogsPage';
import { ModelsPage } from '../features/models/ModelsPage';
import { PlaygroundPage } from '../features/playground/PlaygroundPage';
import { SupportedModelsPage } from '../features/models/SupportedModelsPage';
import { WalletPage } from '../features/wallet/WalletPage';
import { AccountPage } from '../features/account/AccountPage';
import { SupportPage } from '../features/support/SupportPage';
import { SpendingPage } from '../features/spending/SpendingPage';
import { ReferralPage } from '../features/referrals/ReferralPage';
import { PublicHeader } from '../components/layout/PublicHeader';
import { useLocale } from '../i18n/locale';

const routes: RouteObject[] = [
  {
    path: '/',
    HydrateFallback: () => null,
    lazy: async () => {
      const { HomePage } = await import('../features/home/HomePage');

      return { Component: HomePage };
    },
  },
  {
    path: '/models',
    element: <ModelsPage />,
  },
  {
    path: '/showcase',
    HydrateFallback: () => null,
    lazy: async () => {
      const { ShowcasePage } = await import('../features/showcase/ShowcasePage');
      return { Component: ShowcasePage };
    },
  },
  {
    path: '/docs',
    element: <Navigate replace to="/docs/integration" />,
  },
  {
    path: '/docs/:section',
    lazy: async () => {
      const { PublicDocsPage } = await import('../features/docs/PublicDocsPage');

      return { Component: PublicDocsPage };
    },
  },
  {
    path: '/login',
    element: (
      <PublicOnlyRoute>
        <LoginPage />
      </PublicOnlyRoute>
    ),
  },
  {
    path: '/register',
    element: (
      <PublicOnlyRoute>
        <RegisterPage />
      </PublicOnlyRoute>
    ),
  },
  {
    path: '/forgot-password',
    element: (
      <PublicOnlyRoute>
        <ForgotPasswordPage />
      </PublicOnlyRoute>
    ),
  },
  {
    path: '/reset-password',
    element: (
      <PublicOnlyRoute>
        <ResetPasswordPage />
      </PublicOnlyRoute>
    ),
  },
  {
    path: '/user/reset',
    element: (
      <PublicOnlyRoute>
        <ResetPasswordPage />
      </PublicOnlyRoute>
    ),
  },
  // Some Telegram clients included the final full stop in old /start links.
  {
    path: '/console/support。',
    element: <Navigate replace to="/console/support" />,
  },
  {
    path: '/console',
    element: (
      <ProtectedRoute>
        <ConsoleShell />
      </ProtectedRoute>
    ),
    children: [
      {
        index: true,
        element: <DashboardPage />,
      },
      {
        path: 'keys',
        element: <KeysPage />,
      },
      {
        path: 'models',
        element: <SupportedModelsPage />,
      },
      {
        path: 'test',
        loader: ({ request }) => legacyWorkbenchRedirect(request.url),
      },
      {
        path: 'guide',
        element: <UsageGuidePage />,
      },
      {
        path: 'logs',
        element: <LogsPage />,
      },
      {
        path: 'spending',
        element: <SpendingPage />,
      },
      {
        path: 'wallet',
        element: <WalletPage />,
      },
      {
        path: 'referrals',
        element: <ReferralPage />,
      },
      {
        path: 'account',
        element: <AccountPage />,
      },
      {
        path: 'support',
        element: <SupportPage />,
      },
    ],
  },
  {
    path: '/console/workbench',
    element: (
      <ProtectedRoute>
        <WorkbenchShell />
      </ProtectedRoute>
    ),
    children: [
      {
        index: true,
        element: <Navigate replace to="text" />,
      },
      {
        path: 'text',
        element: <PlaygroundPage initialMode="text" workbench />,
      },
      {
        path: 'image',
        element: <PlaygroundPage initialMode="image" workbench />,
      },
      {
        path: 'video',
        element: <PlaygroundPage initialMode="video" workbench />,
      },
    ],
  },
  { path: '*', element: <NotFoundPage /> },
];

export function legacyWorkbenchRedirect(url: string) {
  return redirectDocument(`/console/workbench/text${new URL(url).search}`);
}

function NotFoundPage() {
  const { t } = useLocale();
  return (
    <>
      <PublicHeader />
      <main className="public-shell" style={{ paddingBlock: '48px' }}>
        <h1>{t('找不到此页面')}</h1>
        <p>{t('页面可能已移动，或地址有误。')}</p>
        <div className="console-actions">
          <Link className="button-link button-link--secondary" to="/">{t('返回首页')}</Link>
          <Link className="button-link button-link--primary" to="/console">{t('返回控制台')}</Link>
        </div>
      </main>
    </>
  );
}

export function createZTAPIRouter(initialEntries?: string[]) {
  return initialEntries === undefined
    ? createBrowserRouter(routes)
    : createMemoryRouter(routes, { initialEntries });
}
