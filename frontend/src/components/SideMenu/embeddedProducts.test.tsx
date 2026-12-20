/** @jest-environment jsdom */
import React from 'react';
import { act, fireEvent, render, screen } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';
import { CommonStateContext } from '@/App';
import { eventBus, EVENT_KEYS } from '@/pages/embeddedProduct/eventBus';
import SideMenu from './index';

const mockRequest = jest.fn();
jest.mock('@/utils/request', () => ({ __esModule: true, default: (...args: unknown[]) => mockRequest(...args) }));
jest.mock('@/App', () => ({ CommonStateContext: require('react').createContext({}) }));
jest.mock('react-i18next', () => ({ useTranslation: () => ({ t: (key: string) => key, i18n: { language: 'zh_CN' } }) }));
jest.mock('@/services/login', () => ({}));
jest.mock('@/utils/basePrefix', () => ({ basePrefix: '' }));
jest.mock('@/utils/constant', () => ({ IS_PLUS: false, IS_ENT: false, N9E_PATHNAME: 'n9e' }));
jest.mock('@/components/DarkModeSelect', () => ({ DarkModeMenuItems: () => null }));
jest.mock('@/components/ScrollArea', () => ({ ScrollArea: ({ children }) => children }));
jest.mock('@/components/pageLayout/SideMenuColorSetting', () => ({ getSideMenuBgColor: () => '#fff' }));
jest.mock('./Header', () => () => null);
jest.mock('./QuickMenu', () => require('react').forwardRef(() => null));
jest.mock('./MenuList', () => ({ list }) => list.flatMap((group) => group.children.map((child) => child.label)));
jest.mock('./menu', () => ({
  getMenuList: (items) => [{ key: 'tools', children: [{ key: '/dashboards', label: 'Dashboards' }, ...items] }],
}));

beforeEach(() => mockRequest.mockReset());

function menu(perms: string[]) {
  return (
    <MemoryRouter initialEntries={['/alert-subscribes']}>
      <CommonStateContext.Provider value={{ perms, profile: {} } as React.ContextType<typeof CommonStateContext>}>
        <SideMenu />
      </CommonStateContext.Provider>
    </MemoryRouter>
  );
}

it('keeps other navigation available when embedded products fail and retries in place', async () => {
  mockRequest.mockRejectedValueOnce(new TypeError('Failed to fetch')).mockResolvedValueOnce({
    dat: [{ id: 7, name: 'On call', hide: false }, { id: 8, name: 'Hidden', hide: true }],
  });
  render(menu(['/dashboards', '/embedded-products']));
  const retry = await screen.findByRole('button', { name: 'retryEmbeddedProducts' });
  expect(screen.getByText('Dashboards')).toBeTruthy();
  fireEvent.click(retry);
  expect(await screen.findByText(/On call/)).toBeTruthy();
  expect(screen.queryByText(/Hidden/)).toBeNull();
  expect(screen.queryByRole('button', { name: 'retryEmbeddedProducts' })).toBeNull();
});

it('ignores an older failure after a menu update and stops fetching when permission is removed', async () => {
  let fail!: (reason: Error) => void;
  mockRequest.mockReturnValueOnce(new Promise((_, reject) => (fail = reject))).mockResolvedValueOnce({
    dat: [{ id: 5, name: 'Latest', hide: false }],
  });
  const { rerender } = render(menu(['/dashboards']));
  expect(mockRequest).not.toHaveBeenCalled();
  rerender(menu(['/dashboards', '/embedded-products']));
  expect(mockRequest).toHaveBeenCalledTimes(1);
  act(() => {
    eventBus.emit(EVENT_KEYS.EMBEDDED_PRODUCT_UPDATED);
  });
  expect(await screen.findByText(/Latest/)).toBeTruthy();
  await act(async () => fail(new Error('offline')));
  expect(screen.getByText(/Latest/)).toBeTruthy();
  expect(screen.queryByRole('button', { name: 'retryEmbeddedProducts' })).toBeNull();
  rerender(menu(['/dashboards']));
  act(() => {
    eventBus.emit(EVENT_KEYS.EMBEDDED_PRODUCT_UPDATED);
  });
  expect(screen.queryByText(/Latest/)).toBeNull();
  expect(mockRequest).toHaveBeenCalledTimes(2);
});
