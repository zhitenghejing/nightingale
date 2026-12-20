/** @jest-environment jsdom */
import React from 'react';
import { act, fireEvent, render, screen } from '@testing-library/react';
import { getBusiGroupsAlertSubscribes } from '@/services/subscribe';
import List from './index';

jest.mock('@/services/subscribe', () => ({ getBusiGroupsAlertSubscribes: jest.fn() }));
jest.mock('@/components/AuthorizationWrapper', () => ({ useCanOperate: () => () => true }));
jest.mock('@/App', () => ({ CommonStateContext: require('react').createContext({ businessGroup: { isLeaf: true } }) }));
jest.mock('react-router-dom', () => ({ useHistory: () => ({}) }));
jest.mock('react-i18next', () => ({ useTranslation: () => ({ t: (key: string) => key }) }));
jest.mock('@/components/pageLayout', () => ({ children }) => children);
jest.mock('./locale', () => ({}));
jest.mock('./add', () => () => null);
jest.mock('./edit', () => () => null);
jest.mock('./constants', () => ({}));
jest.mock('@/components/BusinessGroup/BusinessGroupSideBarWithAll', () => ({
  __esModule: true,
  getDefaultGids: () => '2',
  default: ({ setGids }) => <button onClick={() => setGids('3')}>West</button>,
}));
jest.mock('./ListNG', () => ({ loading, data }) => <div>{loading ? 'Loading' : data.map((r) => r.note).join(',')}</div>);

const fetchRows = getBusiGroupsAlertSubscribes as jest.Mock;
it('ignores responses from a previous group even when they arrive last', async () => {
  let finish;
  fetchRows.mockImplementationOnce(() => new Promise((resolve) => (finish = resolve)))
    .mockResolvedValueOnce({ success: true, dat: [{ group_id: 3, note: 'west row' }] });
  render(<List />);
  fireEvent.click(screen.getByText('West'));
  await screen.findByText('west row');
  await act(async () => finish({ success: true, dat: [{ group_id: 2, note: 'east row' }] }));
  expect(screen.queryByText('east row')).toBeNull();
  expect(screen.getByText('west row')).toBeTruthy();
});

it('stops loading and offers retry on a failed list request', async () => {
  fetchRows.mockResolvedValueOnce({ success: false }).mockResolvedValueOnce({ success: true, dat: [{ group_id: 2, note: 'restored' }] });
  render(<List />);
  const retry = await screen.findByText('retry_list');
  expect(screen.queryByText('Loading')).toBeNull();
  fireEvent.click(retry);
  expect(await screen.findByText('restored')).toBeTruthy();
});
