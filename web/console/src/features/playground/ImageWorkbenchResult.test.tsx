import { cleanup, render, screen } from '@testing-library/react';
import { afterEach, expect, it } from 'vitest';
import { safeImageURL } from '../../utils/image-url';
import { ImageWorkbenchResult } from './ImageWorkbenchResult';

afterEach(cleanup);

it.each(['javascript:', 'http://example.com/a.png', '//example.com/a.png', 'data:text/plain;base64,YQ=='])(
  'does not render a preview or download for a disallowed URL (%s)', (source) => {
    render(<ImageWorkbenchResult source={source} number={1} workbench />);
    expect(screen.queryByRole('img')).toBeNull();
    expect(screen.queryByRole('link')).toBeNull();
    expect(screen.getByRole('status')).toHaveTextContent('图片地址不可用。');
  },
);

it.each(['/assets/render.png', 'https://example.com/render.png', 'data:image/webp;base64,YQ=='])(
  'preserves allowed image destinations (%s)', (source) => {
    expect(safeImageURL(source)).toBe(source);
    render(<ImageWorkbenchResult source={source} number={1} workbench />);
    expect(screen.getByRole('link', { name: '下载' })).toHaveAttribute('href', source);
  },
);
