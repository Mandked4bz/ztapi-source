import { StrictMode } from 'react';
import { createRoot } from 'react-dom/client';
import { BrowserRouter } from 'react-router-dom';
import { AppProviders } from '../../app/providers';
import { ShowcasePage } from './ShowcasePage';
import '../../brand/tokens.css';
import '../../brand/theme.css';

const root = document.getElementById('root');
if (!root) throw new Error('Root element not found.');

createRoot(root).render(
  <StrictMode>
    <AppProviders>
      <BrowserRouter><ShowcasePage standalone /></BrowserRouter>
    </AppProviders>
  </StrictMode>,
);
