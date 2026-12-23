import { StrictMode } from 'react';
import { createRoot } from 'react-dom/client';
import { RouterProvider } from 'react-router-dom';
import { AppProviders } from './app/providers';
import { createZTAPIRouter } from './app/router';
import { bootstrapPortalHandoff } from './api/client';
import './brand/tokens.css';
import './brand/theme.css';

const rootElement = document.getElementById('root');

if (rootElement === null) {
  throw new Error('Root element not found.');
}

bootstrapPortalHandoff();
window.addEventListener('hashchange', () => {
  if (bootstrapPortalHandoff()) {
    window.dispatchEvent(new PopStateEvent('popstate', { state: window.history.state }));
  }
});
createRoot(rootElement).render(
  <StrictMode>
    <AppProviders>
      <RouterProvider router={createZTAPIRouter()} />
    </AppProviders>
  </StrictMode>,
);
