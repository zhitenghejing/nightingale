/** @jest-environment jsdom */
import React from 'react';
import { render, screen } from '@testing-library/react';

import Item from './Item';

jest.mock('@/utils/constant', () => ({ SIZE: 8 }));
jest.mock('@/services/manage', () => ({
  getRoles: async () => [{ name: 'Admin' }, { name: '员工只读' }],
  getTeamInfoList: async () => ({ dat: [] }),
}));
jest.mock('./services', () => ({}));
jest.mock('@/components/CodeMirror', () => () => null);
jest.mock('@/components/DocumentDrawer', () => jest.fn());
jest.mock('react-i18next', () => ({ useTranslation: () => ({ t: (key: string) => key }), Trans: () => null }));

describe.each(['dingtalk', 'feishu'])('%s provisioning', (name) => {
  it('leaves the role selection empty even if Admin is the first available role', async () => {
    render(<Item item={{ id: 1, name, content: '', setting: { display_name: 'New provider' } }} />);
    await screen.findByDisplayValue('New provider');
    expect(screen.queryByText('Admin')).not.toBeInTheDocument();
    expect(screen.queryByText('员工只读')).not.toBeInTheDocument();
  });

  it('keeps the role selected by the site administrator', async () => {
    render(<Item item={{ id: 1, name, content: '', setting: { default_roles: ['员工只读'] } }} />);
    expect(await screen.findByText('员工只读')).toBeInTheDocument();
  });
});
