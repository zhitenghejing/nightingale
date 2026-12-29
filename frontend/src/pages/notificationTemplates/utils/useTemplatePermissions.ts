import React, { useContext, useEffect, useState } from 'react';
import { CommonStateContext } from '@/App';
import { useCanOperate } from '@/components/AuthorizationWrapper';
import { getTeamInfoList } from '@/services/manage';
import { Item } from '../types';

import { templatePermissions } from './permissions';

export function useTemplatePermissions(item?: Item) {
  const can = useCanOperate();
  const { profile } = useContext(CommonStateContext);
  const [groups, setGroups] = useState<number[]>([]);
  useEffect(() => {
    let active = true;
    getTeamInfoList()
      .then((res) => {
        if (active) setGroups((res.dat ?? []).map((group) => group.id));
      })
      .catch(() => {
        if (active) setGroups([]);
      });
    return () => {
      active = false;
    };
  }, []);
  return templatePermissions(can, !!profile?.admin, groups, item);
}
