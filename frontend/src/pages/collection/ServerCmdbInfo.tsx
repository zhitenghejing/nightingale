import React, { useEffect, useState } from 'react';
import { Alert, Button, Card, Descriptions, Empty, Grid, Space, Spin, Table, Tag, Typography } from 'antd';
import { ReloadOutlined } from '@ant-design/icons';
import { api } from '@/pages/cmdb/api';
import { Device, fieldGroups, warrantyStatus } from '@/pages/cmdb/model';
import { materials } from '@/pages/cmdb/materialCatalog';

function fieldValue(value: Device[keyof Device]) {
  if (typeof value === 'boolean') return <Tag color={value ? 'green' : undefined}>{value ? '是' : '否'}</Tag>;
  if (typeof value === 'number') return value;
  return typeof value === 'string' && value.trim() ? value : '—';
}

function AssetDetails({ asset }: { asset: Device }) {
  const screens = Grid.useBreakpoint();
  const columns = screens.xs || (screens.sm && !screens.md) ? 1 : 2;
  const material = materials.find((item) => item.id === asset.assetMaterialId);
  return <>
    {fieldGroups.map(({ title, fields }) => (
      <Card key={title} title={title} size='small'>
        <Descriptions className='device-detail-summary' bordered size='small' column={columns}>
          {material && title === '基本信息' && (
            <Descriptions.Item label='设备素材型号' span={columns}>{material.brand} {material.model} · {material.units}U</Descriptions.Item>
          )}
          {fields.map(({ key, label }) => (
            <Descriptions.Item key={key} label={label}>{fieldValue(asset[key])}</Descriptions.Item>
          ))}
          {title === '维保与监控' && <Descriptions.Item label='保修状态'>{warrantyStatus(asset.expire)}</Descriptions.Item>}
          {title === '维保与监控' && <Descriptions.Item label='监控状态'>{asset.monitored ? fieldValue(asset.monitorState) : '未接入'}</Descriptions.Item>}
        </Descriptions>
      </Card>
    ))}
    <Card title='硬盘信息' size='small'>
      {asset.disks?.length ? (
        <Table size='small' pagination={false} dataSource={asset.disks.map((disk, key) => ({ ...disk, key }))} columns={[
          { title: '硬盘型号', dataIndex: 'model', render: fieldValue },
          { title: '描述', dataIndex: 'description', render: fieldValue },
          { title: '数量', dataIndex: 'count', render: fieldValue, width: 90 },
        ]} />
      ) : <Typography.Text type='secondary'>暂无硬盘信息</Typography.Text>}
    </Card>
  </>;
}

export default function ServerCmdbInfo({ id, serial }: { id?: string; serial?: string }) {
  const [asset, setAsset] = useState<Device | null>();
  const [failed, setFailed] = useState(false);
  const [refresh, setRefresh] = useState(0);
  const query = id ? 'id=' + encodeURIComponent(id) : serial ? 'serial=' + encodeURIComponent(serial) : '';
  useEffect(() => {
    if (!query) return;
    let current = true;
    setAsset(undefined);
    setFailed(false);
    api<Device | null>('device?' + query)
      .then((record) => { if (current) setAsset(record); })
      .catch(() => { if (current) setFailed(true); });
    return () => { current = false; };
  }, [query, refresh]);

  if (!query) return <Empty description='未关联 CMDB 资产，且暂无可用于匹配的服务器序列号' />;
  const loading = !failed && asset === undefined;
  return <>
    <Space className='mb-3' wrap>
      <Typography.Text type='secondary'>{id ? '按设备关联读取 CMDB 档案' : `按序列号 ${serial} 查询 CMDB 档案`}</Typography.Text>
      <Button size='small' icon={<ReloadOutlined />} disabled={loading} onClick={() => setRefresh((value) => value + 1)}>刷新档案</Button>
    </Space>
    {failed ? <Alert showIcon type='warning' message='无法读取设备档案，请检查 CMDB 访问权限或重试。' />
      : loading ? <Spin /> : asset ? <AssetDetails asset={asset} />
      : <Empty description={id ? '未找到关联的 CMDB 资产' : 'CMDB 中未找到此序列号对应的设备档案'} />}
  </>;
}
