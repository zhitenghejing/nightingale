import { Item } from '../types';

export function templatePermissions(can: (operation: string) => boolean, admin: boolean, groups: number[], item?: Item) {
  const owns = !!item && (admin || item.user_group_ids.some((id) => groups.includes(id)));
  return {
    add: can('/notification-templates/add') && (admin || groups.length > 0),
    edit: can('/notification-templates/put') && owns,
    delete: can('/notification-templates/del') && owns,
  };
}
