import React, { useEffect, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Button, Empty, Input, Modal, Select, Space, Spin, Tree, message } from 'antd';
import { SearchOutlined } from '@ant-design/icons';
import { getOperationsByRole, putOperationsByRole } from './services';
import { isSiteRole, mergeSelection, visibleGroups } from './selection';
import type { OperationType, RoleType } from './types';
import './operations.less';

interface Props {
  data: OperationType[];
  role?: RoleType;
  disabled: boolean;
}

const levels = ['view', 'create', 'edit', 'delete', 'import', 'export', 'execute', 'manage', 'administration'];

export default function Operations({ data, role, disabled }: Props) {
  const { t } = useTranslation('permissions');
  const [operations, setOperations] = useState<string[]>([]);
  const [expandedKeys, setExpandedKeys] = useState<string[]>([]);
  const [search, setSearch] = useState('');
  const [level, setLevel] = useState('');
  const [loaded, setLoaded] = useState(false);
  const [dirty, setDirty] = useState(false);
  const [failed, setFailed] = useState(false);
  const limited = isSiteRole(role?.name);
  const all = data.flatMap((group) => group.ops);
  const available = all.filter((op) => !limited || op.business);
  const selected = available.filter((op) => operations.includes(op.name)).map((op) => op.name);
  const groups = visibleGroups(data, search, level);
  const roleId = role?.id;

  useEffect(() => {
    if (!roleId) return;
    let active = true;
    setLoaded(false);
    setFailed(false);
    setDirty(false);
    setOperations([]);
    getOperationsByRole(roleId)
      .then((res) => {
        if (active) {
          setOperations(res || []);
          setLoaded(true);
        }
      })
      .catch(() => {
        if (active) setFailed(true);
      });
    return () => { active = false; };
  }, [roleId]);

  if (!roleId) return <div>{t('unselect_role')}</div>;

  const treeData = groups.map((group) => {
    const allowed = group.ops.filter((op) => !limited || op.business);
    const count = allowed.filter((op) => selected.includes(op.name)).length;
    return {
      title: (
        <span className='operation-group'>
          {group.cname}
          <span className='operation-count'>{allowed.length ? count + ' / ' + allowed.length : t('restricted')}</span>
        </span>
      ),
      key: group.name,
      disabled: !allowed.length,
      children: group.ops.map((op) => ({
        title: (
          <span className='operation-label' title={op.name}>
            {op.cname}
            {op.level && <span className={'operation-level level-' + op.level}>{t('level.' + op.level)}</span>}
          </span>
        ),
        key: op.name,
        disabled: limited && !op.business,
      })),
    };
  });
  const filtering = !!(search.trim() || level);
  const save = () => {
    Modal.confirm({
      title: t('save_role', { name: role.name }),
      content: t('save_detail', { count: selected.length }),
      onOk: async () => {
        await putOperationsByRole(roleId, selected);
        setDirty(false);
        message.success(t('common:success.save'));
      },
    });
  };

  return (
    <div className='role-operations'>
      <div className='role-operations-tools'>
        <Space wrap>
          <Input
            allowClear
            aria-label={t('filter')}
            placeholder={t('filter')}
            value={search}
            onChange={(event) => setSearch(event.target.value)}
            prefix={<SearchOutlined />}
          />
          <Select
            style={{ width: 134 }}
            value={level}
            aria-label={t('all_levels')}
            onChange={setLevel}
            options={['', ...levels].map((key) => ({ value: key, label: t(key ? 'level.' + key : 'all_levels') }))}
          />
          {!filtering && (
            <Space size={0}>
              <Button type='link' size='small' onClick={() => setExpandedKeys(data.map((group) => group.name))}>{t('expand_all')}</Button>
              <Button type='link' size='small' onClick={() => setExpandedKeys([])}>{t('collapse_all')}</Button>
            </Space>
          )}
        </Space>
        <Space>
          {loaded && <span className='operation-count'>{t('selected', { count: selected.length, total: available.length })}</span>}
          {!disabled && <Button type='primary' disabled={!loaded || !dirty || !data.length} onClick={save}>{t('common:btn.save')}</Button>}
        </Space>
      </div>
      {limited && <div className='role-operations-tip'>{t('scope_tip')}</div>}
      <div className='role-operations-list'>
        {failed ? <Empty description={t('load_failed')} /> : !loaded ? <Spin /> : !groups.length ? <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} /> : (
          <Tree
            checkable
            disabled={disabled}
            expandedKeys={filtering ? groups.map((group) => group.name) : expandedKeys}
            checkedKeys={selected}
            treeData={treeData}
            onExpand={(keys) => setExpandedKeys(keys.map(String))}
            onCheck={(keys) => {
              const checked = Array.isArray(keys) ? keys : keys.checked;
              setOperations(mergeSelection(selected, groups, checked.map(String), limited));
              setDirty(true);
            }}
          />
        )}
      </div>
    </div>
  );
}
