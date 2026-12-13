import { render as renderComponent, type RenderOptions, type RenderResult } from '@testing-library/react';
import type { ReactNode } from 'react';
import { MemoryRouter } from 'react-router-dom';

export function render(ui: ReactNode, options?: Omit<RenderOptions, 'wrapper'>): RenderResult {
  return renderComponent(ui, { ...options, wrapper: MemoryRouter });
}
