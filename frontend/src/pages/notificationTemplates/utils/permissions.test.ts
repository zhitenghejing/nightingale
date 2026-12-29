import { templatePermissions } from './permissions';
import { Item } from '../types';
const item = { user_group_ids: [10], private: 0 } as Item;
test('read permission never grants writes even to a team member', () => {
  expect(templatePermissions((op) => op === '/notification-templates', false, [10], item)).toEqual({ add: false, edit: false, delete: false });
});
test('public visibility grants no ownership; add, edit and delete are independent', () => {
  expect(templatePermissions(() => true, false, [], item)).toEqual({ add: false, edit: false, delete: false });
  expect(templatePermissions(() => true, false, [20], item)).toEqual({ add: true, edit: false, delete: false });
  expect(templatePermissions((op) => op.endsWith('/put'), false, [10], item)).toEqual({ add: false, edit: true, delete: false });
  expect(templatePermissions(() => true, true, [], item)).toEqual({ add: true, edit: true, delete: true });
  expect(templatePermissions(() => true, true, [])).toEqual({ add: true, edit: false, delete: false });
});
