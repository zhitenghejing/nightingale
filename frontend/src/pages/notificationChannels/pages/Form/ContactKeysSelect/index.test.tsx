/** @jest-environment jsdom */
import React from 'react';
import { Form } from 'antd';
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { CommonStateContext } from '@/App';
import ContactKeysSelect from './index';

const mockRequest = jest.fn();
jest.mock('@/utils/request', () => ({ __esModule: true, default: (...args: unknown[]) => mockRequest(...args) }));
jest.mock('react-i18next', () => ({ useTranslation: () => ({ t: (key: string) => key }) }));
jest.mock('@/App', () => ({ CommonStateContext: require('react').createContext({}) }));
jest.mock('@/utils', () => ({ copy2ClipBoard: jest.fn() }));

const contacts = '/api/n9e/notify-contact';
const keys = '/api/n9e/contact-keys';

beforeAll(() => {
  window.matchMedia = jest.fn().mockImplementation(() => ({ matches: false, addListener: jest.fn(), removeListener: jest.fn() }));
});
beforeEach(() => {
  mockRequest.mockReset().mockResolvedValue({ dat: [] });
});

function renderSelect(role: string) {
  return render(
    <CommonStateContext.Provider value={{ profile: { roles: [role] } } as React.ContextType<typeof CommonStateContext>}>
      <Form>
        <ContactKeysSelect />
      </Form>
    </CommonStateContext.Provider>,
  );
}

it('lets maintainers use contact keys without requesting administrator settings', async () => {
  renderSelect('ZT-maintainer');
  await waitFor(() => expect(mockRequest).toHaveBeenCalledWith(keys, expect.anything()));
  expect(screen.queryByLabelText('setting')).toBeNull();
  expect(mockRequest).not.toHaveBeenCalledWith(contacts, expect.anything());
});

it('loads administrator settings only on open and keeps writes unavailable until a retry succeeds', async () => {
  mockRequest.mockResolvedValueOnce({ dat: [] }).mockRejectedValueOnce(new Error('offline')).mockResolvedValue({
    dat: [{ name: 'Duty phone', ident: 'duty', hide: false, built_in: true }],
  });
  renderSelect('Admin');
  expect(mockRequest).not.toHaveBeenCalledWith(contacts, expect.anything());
  fireEvent.click(screen.getByLabelText('setting'));
  const retry = await screen.findByRole('button', { name: 'common:btn.reload' });
  expect(screen.queryByText('common:btn.add')).toBeNull();
  fireEvent.click(retry);
  expect(await screen.findByText('Duty phone')).toBeTruthy();
  expect(screen.getByText('common:btn.add')).toBeTruthy();
});
