/** @jest-environment jsdom */
import React from 'react';
import { render, waitFor } from '@testing-library/react';

import { CommonStateContext } from '@/App';
import { getMonObjectList } from '@/services/targets';
import { getBusiGroupsDashboards } from '@/services/dashboardV2';
import { getBusiGroupsAlertRules } from '@/services/warning';
import { getItems as getNotifyRules } from '@/pages/notificationRules/services';
import { getList as getLlmConfigs } from '@/pages/aiConfig/llmConfigs/services';
import { getNotifyUsed } from '@/pages/event/EventNotifyRecords/services';
import useOnboardingProgress from './useOnboardingProgress';

jest.mock('@/App', () => ({ CommonStateContext: require('react').createContext({}) }));
jest.mock('react-router-dom', () => ({ useLocation: () => ({ pathname: '/landing' }) }));
jest.mock('@/services/targets', () => ({ getMonObjectList: jest.fn().mockResolvedValue({ dat: { total: 0 } }) }));
jest.mock('@/services/dashboardV2', () => ({ getBusiGroupsDashboards: jest.fn().mockResolvedValue([]) }));
jest.mock('@/services/warning', () => ({ getBusiGroupsAlertRules: jest.fn().mockResolvedValue({ dat: [] }) }));
jest.mock('@/pages/notificationRules/services', () => ({ getItems: jest.fn().mockResolvedValue([]) }));
jest.mock('@/pages/aiConfig/llmConfigs/services', () => ({ getList: jest.fn().mockResolvedValue([]) }));
jest.mock('@/pages/event/EventNotifyRecords/services', () => ({ getNotifyUsed: jest.fn() }));

function Progress() {
  const { loaded } = useOnboardingProgress();
  return <span>{loaded ? 'ready' : 'waiting'}</span>;
}

function probe(profile: object, perms: string[]) {
  return (
    <CommonStateContext.Provider value={{ profile, perms, datasourceList: [] } as any}>
      <Progress />
    </CommonStateContext.Provider>
  );
}

it('does not probe administrative APIs on login, on a managed session or without permissions', async () => {
  const view = render(probe({}, []));
  for (const person_type of ['employee', 'engineer']) {
    view.rerender(probe({ id: 9, person_type }, ['/targets', '/ai-config/llm-configs']));
  }
  view.rerender(probe({ id: 3 }, []));
  for (const api of [getMonObjectList, getBusiGroupsDashboards, getBusiGroupsAlertRules, getNotifyRules, getLlmConfigs, getNotifyUsed]) {
    expect(api).not.toHaveBeenCalled();
  }
  view.rerender(probe({ id: 4 }, ['/targets']));
  await view.findByText('ready');
  expect(getMonObjectList).toHaveBeenCalledTimes(1);
  expect(getLlmConfigs).not.toHaveBeenCalled();
  expect(getNotifyRules).not.toHaveBeenCalled();
  view.rerender(probe({ id: 1, admin: true }, []));
  await waitFor(() => expect(getLlmConfigs).toHaveBeenCalledTimes(1));
  expect(getNotifyRules).toHaveBeenCalledTimes(1);
});
