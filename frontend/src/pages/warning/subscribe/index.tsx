import { useCanOperate } from '@/components/AuthorizationWrapper';
import React, { useState, useEffect, useContext } from 'react';
import { Alert, Button } from 'antd';
import { CopyOutlined } from '@ant-design/icons';
import { useHistory } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import _ from 'lodash';

import PageLayout from '@/components/pageLayout';
import { getBusiGroupsAlertSubscribes } from '@/services/subscribe';
import { subscribeItem } from '@/store/warningInterface/subscribe';
import BusinessGroupSideBarWithAll, { getDefaultGids } from '@/components/BusinessGroup/BusinessGroupSideBarWithAll';
import { CommonStateContext } from '@/App';

import './locale';
import './index.less';

export { default as Add } from './add';
export { default as Edit } from './edit';
import ListNG from './ListNG';
import { DOC_URL } from './constants';

const N9E_GIDS_LOCALKEY = 'n9e_subscribes_gids';

export default function List() {
  const can = useCanOperate();
  const { t } = useTranslation('alertSubscribes');
  const history = useHistory();
  const { businessGroup } = useContext(CommonStateContext);
  const [gids, setGids] = useState<string | undefined>(getDefaultGids(N9E_GIDS_LOCALKEY, businessGroup)); // -2: 所有告警策略
  const [groupSwitchCount, setGroupSwitchCount] = useState(0);
  // 切换业务组时通知列表重置到第一页（在业务组选择源头触发，不依赖 gids 变化时序）
  const handleSelectGids = (ids: string) => {
    if (ids !== gids) setResult(undefined);
    setGids(ids);
    setGroupSwitchCount((count) => count + 1);
  };
  const [refreshFlag, setRefreshFlag] = useState<string>(_.uniqueId('refresh_'));
  // A response is actionable only for the exact selection and refresh that requested it.
  const [result, setResult] = useState<{ gids: string; refreshFlag: string; rows: subscribeItem[] | null }>();
  const current = result?.gids === gids && result?.refreshFlag === refreshFlag ? result : undefined;
  useEffect(() => {
    if (!gids) return;
    let active = true;
    const load = async () => {
      const ids = gids === '-2' ? undefined : gids;
      try {
        const { success, dat } = await getBusiGroupsAlertSubscribes(ids);
        if (!active) return;
        const groups = ids && new Set(ids.split(','));
        const rows: subscribeItem[] = dat ?? [];
        const valid = success && Array.isArray(rows) && (!groups || rows.every((row) => groups.has(String(row.group_id))));
        setResult({ gids, refreshFlag, rows: valid ? rows : null });
      } catch {
        if (active) setResult({ gids, refreshFlag, rows: null });
      }
    };
    void load();
    return () => {
      active = false;
    };
  }, [gids, refreshFlag]);

  return (
    <PageLayout title={t('title')} icon={<CopyOutlined />} doc={DOC_URL}>
      <div className='shield-content'>
        <BusinessGroupSideBarWithAll gids={gids} setGids={handleSelectGids} localeKey={N9E_GIDS_LOCALKEY} />
        <div
          className='fc-border rounded-lg p-4'
          style={{
            minWidth: 0,
            flex: 1,
            overflow: 'hidden auto',
          }}
        >
          {current?.rows === null && (
            <Alert
              type='error'
              showIcon
              message={t('list_error')}
              action={<Button onClick={() => setRefreshFlag(_.uniqueId('refresh_'))}>{t('retry_list')}</Button>}
            />
          )}
          <ListNG
            hideBusinessGroupColumn={businessGroup.isLeaf && gids !== '-2'}
            canCreate={can('/alert-subscribes/add') && businessGroup.isLeaf && gids !== '-2'}
            gids={gids}
            groupSwitchCount={groupSwitchCount}
            headerExtra={
              businessGroup.isLeaf && gids !== '-2' ? (
                <div>
                  {can('/alert-subscribes/add') && (
                    <Button
                      type='primary'
                      className='add'
                      onClick={() => {
                        history.push('/alert-subscribes/add');
                      }}
                    >
                      {t('common:btn.add')}
                    </Button>
                  )}
                </div>
              ) : null
            }
            data={current?.rows ?? []}
            loading={!!gids && !current}
            loadFailed={current?.rows === null}
            setRefreshFlag={setRefreshFlag}
          />
        </div>
      </div>
    </PageLayout>
  );
}
