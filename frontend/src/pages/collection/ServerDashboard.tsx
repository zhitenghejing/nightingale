import React, { useEffect, useState } from 'react';
import { Alert, Card, Descriptions, Empty, Grid, Space, Spin, Table, Tabs, Tag, Typography } from 'antd';
import { useTranslation } from 'react-i18next';
import moment from 'moment';
import type { Device, DeviceDetailData } from '@/services/collection';
import { api } from '@/pages/cmdb/api';
import type { Device as Asset } from '@/pages/cmdb/model';
import { Health } from './Health';
import LinuxTrendChart from './LinuxTrendChart';
import { assetNumber } from './useLinuxAssetSummary';
import { label, serverTabs, useServerMetrics, ServerMetrics, ServerTab } from './useServerMetrics';
import './LinuxDashboard.less';

const columns = { xs: 1, sm: 1, md: 2, lg: 2, xl: 2, xxl: 2 };
const { Item } = Descriptions;

function health(value?: number) {
  switch (value) {
    case 1: return <Tag color='green'>正常</Tag>;
    case 2: return <Tag color='orange'>警告</Tag>;
    case 3: return <Tag color='red'>严重</Tag>;
    default: return value === undefined ? '—' : <Tag>未知</Tag>;
  }
}

function powerState(state?: string) {
  switch (state?.toLowerCase()) {
    case 'on': return <Tag color='green'>已开机</Tag>;
    case 'off': return <Tag>已关机</Tag>;
    case 'poweringon': return <Tag color='blue'>开机中</Tag>;
    case 'poweringoff': return <Tag color='orange'>关机中</Tag>;
    default: return label(state) || '—';
  }
}

interface Props {
  data: DeviceDetailData;
  device: Device;
  actions: React.ReactNode;
  refresh: number;
  active: boolean;
}

function ServerAsset({ device, data, actions, metrics }: Pick<Props, 'device' | 'data' | 'actions'> & { metrics: ServerMetrics }) {
  const { t } = useTranslation('collection');
  const screens = Grid.useBreakpoint();
  const { target } = data;
  const { inventory } = target;
  const { profile, collection } = device;
  const catalog = profile?.catalog;
  const sample = inventory?.last_sample_at || collection.last_sample_at;
  const system = metrics.latest('system_health')[0];
  const tags = Object.entries(device.labels || {});
  const reachability = inventory?.reachability || 'unknown';
  return <div className='linux-dashboard-asset-info mb-3'>
    {actions}
    <Descriptions className='device-detail-summary' bordered column={screens.xs || (screens.sm && !screens.md) ? 1 : 2} size='small'>
      <Item label='设备名称'>{inventory?.name || device.name}</Item>
      <Item label='序列号'>{label(system?.labels.serial) || '—'}</Item>
      <Item label='稳定标识'>{target.ident}</Item>
      <Item label={t('device_ip')}>{device.address}</Item>
      <Item label={t('device_type')}>{inventory?.device_type || t('device_unclassified')}</Item>
      <Item label={t('device_model')}>{label(system?.labels.model) || inventory?.device_model || '—'}</Item>
      <Item label={t('health')}><Health state={collection.health} /></Item>
      <Item label='电源状态'>{powerState(system?.labels.power_state)}</Item>
      <Item label={t('device_method')}><Tag color={inventory?.collection_ok ? 'green' : undefined}>API</Tag></Item>
      <Item label='健康状态'>{health(system?.value)}</Item>
      <Item label={t('collector')}>{data.collector_name || device.collector_id || '—'}</Item>
      <Item label={t('device_reachability')}><Tag color={reachability === 'up' ? 'green' : reachability === 'down' ? 'red' : undefined}>{t(`hosts:inventory.reachability_${reachability}`)}</Tag></Item>
      <Item label='所属业务'>{target.group_objs?.map((group) => group.name).join('、') || '—'}</Item>
      <Item label={t('last_sample')}>{sample ? moment.unix(sample).format('YYYY-MM-DD HH:mm:ss') : t('no_sample')}</Item>
      <Item label='运行时间'><span title='当前 iLO 模板未采集系统运行时间'>—</span></Item>
      <Item label='系统描述'>{target.os || target.note || '—'}</Item>
      <Item label={t('device_template_version')}>{catalog ? `${profile?.name} · v${catalog.version} · ${catalog.category_path.join(' → ')}` : profile?.name || '—'}</Item>
      <Item label='标签'>{tags.length ? tags.map(([key, value]) => <Tag key={key}>{key}={value}</Tag>) : '—'}</Item>
    </Descriptions>
  </div>;
}

function CmdbInfo({ id }: { id: string }) {
  const [asset, setAsset] = useState<Asset | null>();
  const [error, setError] = useState('');
  useEffect(() => {
    if (!id) return;
    let current = true;
    api<Asset[]>('devices').then((assets) => {
      if (current) setAsset(assets.find((item) => item.id === id) || null);
    }).catch(() => { if (current) setError('无法读取关联资产，请检查 CMDB 访问权限。'); });
    return () => { current = false; };
  }, [id]);
  if (!id) return <Empty description='此设备尚未关联 CMDB 资产' />;
  if (error) return <Alert showIcon type='warning' message={error} />;
  if (asset === undefined) return <Spin />;
  if (!asset) return <Empty description='未找到关联的 CMDB 资产' />;
  return <Descriptions bordered size='small' column={columns}>
    <Item label='主机名'>{asset.hostname || '—'}</Item><Item label='序列号'>{asset.serial || '—'}</Item>
    <Item label='设备品牌'>{asset.vendor || '—'}</Item><Item label='设备型号'>{asset.model || '—'}</Item>
    <Item label='业务 IP'>{asset.businessIp || '—'}</Item><Item label='带外管理 IP'>{asset.managementIp || '—'}</Item>
    <Item label='机房位置'>{asset.room || '—'}</Item><Item label='机柜名称'>{asset.rack || '—'}</Item>
    <Item label='所属业务'>{asset.business || '—'}</Item><Item label='生命周期'>{asset.lifecycle || '—'}</Item>
  </Descriptions>;
}

// iLO exposes component readings and health as separate series, sometimes in different orders.
function components(metrics: ServerMetrics, names: string[]) {
  const rows = new Map<string, { key: string; name: string; bay: string; unit: string; readings: Record<string, number> }>();
  for (const metric of names) {
    for (const { labels, value } of metrics.latest(metric)) {
      const name = label(labels.name);
      const bay = label(labels.bay);
      const key = JSON.stringify([name, bay]);
      let row = rows.get(key);
      if (!row) {
        row = { key, name, bay, unit: '', readings: {} };
        rows.set(key, row);
      }
      row.readings[metric] ??= value;
      row.unit ||= label(labels.unit);
    }
  }
  return [...rows.values()].sort((a, b) => (a.bay || a.name).localeCompare(b.bay || b.name, undefined, { numeric: true }));
}

const sensors = {
  cpu: /CPU|Processor/i,
  memory: /DIMM|Mem/i,
  network: /NIC|LOM|Ethernet|Network/i,
  storage: /\bHD\b|HDD|SSD|Storage|Drive|Disk|NVMe|RAID/i,
  fan: /./,
};

type SensorRows = ReturnType<typeof components>;

function sensorHealth(value?: number) {
  return value === 3 ? <Tag color='red'>故障</Tag> : health(value);
}

function sensorSummary(rows: SensorRows, fallback?: number) {
  const states = rows.map((row) => row.readings.temperature_health);
  if (!states.length) return sensorHealth(fallback);
  if (states.includes(3)) return sensorHealth(3);
  if (states.includes(2)) return sensorHealth(2);
  return states.every((state) => state === 1) ? sensorHealth(1) : '—';
}

function Temperatures({ metrics, tab, rows }: { metrics: ServerMetrics; tab: keyof typeof sensors; rows: SensorRows }) {
  if (!rows.length) return null;
  const renderHealth = tab === 'cpu' || tab === 'memory' ? sensorHealth : health;
  const points = metrics.series('temperature_celsius').filter(({ metric }) => sensors[tab].test(label(metric.name)))
    .flatMap(({ metric, values }) => values.map(([time, raw]) => ({ time: time * 1000, value: Number(raw), series: metric.name })))
    .filter(({ value }) => Number.isFinite(value));
  return <>
    {tab !== 'fan' && points.length > 0 && <Card title='温度趋势 (°C)' size='small' className='linux-dashboard-chart'>
      <LinuxTrendChart points={points} unit='°C' />
    </Card>}
    <Card title='温度传感器' size='small'>
      <Table size='small' pagination={false} dataSource={rows} scroll={{ x: 580 }} columns={[
        { title: '传感器', dataIndex: 'name' },
        { title: '当前温度', render: (_, row) => assetNumber(row.readings.temperature_celsius, ' °C') },
        { title: '预警阈值', render: (_, row) => assetNumber(row.readings.temperature_warning_celsius, ' °C') },
        { title: '严重阈值', render: (_, row) => assetNumber(row.readings.temperature_critical_celsius, ' °C') },
        { title: '健康状态', render: (_, row) => renderHealth(row.readings.temperature_health) },
      ]} />
    </Card>
  </>;
}

function Storage({ metrics }: { metrics: ServerMetrics }) {
  const rows = ['array_health', 'disk_health'].flatMap((metric) => metrics.latest(metric).map(({ labels, value }) => ({
    key: JSON.stringify(labels), type: metric === 'array_health' ? '阵列控制器' : '物理硬盘',
    name: label(labels.Name) || '—', location: label(labels.Location) || label(labels.Id) || '—', serial: label(labels.SerialNumber) || '—', value,
  })));
  return <Card title='存储信息' size='small' extra={health(metrics.latest('storage_health')[0]?.value)}>
    <Table size='small' pagination={false} dataSource={rows} scroll={{ x: 580 }} columns={[
      { title: '部件', dataIndex: 'type' }, { title: '名称', dataIndex: 'name' }, { title: '位置 / ID', dataIndex: 'location' },
      { title: '序列号', dataIndex: 'serial' }, { title: '健康状态', dataIndex: 'value', render: health },
    ]} />
  </Card>;
}

function Power({ metrics }: { metrics: ServerMetrics }) {
  const points = metrics.series('power_watts').flatMap(({ metric, values }) =>
    values.map(([time, raw]) => ({ time: time * 1000, value: Number(raw), series: label(metric.name) || '服务器功耗' }))).filter(({ value }) => Number.isFinite(value));
  return <>
    <Card title='电源信息' size='small'>
      <Descriptions bordered size='small' column={columns}>
        <Item label='电源状态'>{powerState(metrics.latest('system_health')[0]?.labels.power_state)}</Item>
        <Item label='服务器功耗'>{assetNumber(metrics.latest('power_watts')[0]?.value, ' W')}</Item>
      </Descriptions>
    </Card>
    {points.length > 0 && <Card title='服务器功耗趋势 (W)' size='small' className='linux-dashboard-chart'><LinuxTrendChart points={points} unit='W' /></Card>}
    <Card title='电源模块' size='small'>
      <Table size='small' pagination={false} dataSource={components(metrics, ['supply_health', 'supply_watts'])} columns={[
        { title: '电源名称', dataIndex: 'name', render: (name) => name || '—' },
        { title: '槽位', dataIndex: 'bay', render: (bay) => bay || '—' },
        { title: '输出功率', render: (_, row) => assetNumber(row.readings.supply_watts, ' W') },
        { title: '健康状态', render: (_, row) => health(row.readings.supply_health) },
      ]} />
    </Card>
  </>;
}

function Hardware({ metrics, tab }: { metrics: ServerMetrics; tab: ServerTab }) {
  const { latest } = metrics;
  const cpu = latest('cpu_count')[0];
  if (tab === 'power') return <Power metrics={metrics} />;
  if (tab === 'firmware') return <Descriptions bordered size='small' column={1}>
    <Item label='BIOS 版本'>{label(latest('system_health')[0]?.labels.bios) || '—'}</Item>
  </Descriptions>;
  if (tab === 'asset' || tab === 'cmdb') return null;
  const rows = components(metrics, ['temperature_celsius', 'temperature_health', 'temperature_warning_celsius', 'temperature_critical_celsius'])
    .filter((row) => sensors[tab].test(row.name));
  return <>
    {tab === 'cpu' && <Card title='CPU信息' size='small'>
      <Descriptions bordered size='small' column={columns}>
        <Item label='处理器型号' span={2}>{label(cpu?.labels.model) || '—'}</Item>
        <Item label='处理器数量'>{assetNumber(cpu?.value, ' 颗')}</Item>
        <Item label='健康状态'>{sensorSummary(rows, latest('cpu_health')[0]?.value)}</Item>
      </Descriptions>
    </Card>}
    {tab === 'memory' && <Card title='内存信息' size='small'>
      <Descriptions bordered size='small' column={columns}>
        <Item label='内存容量'>{assetNumber(latest('memory_gib')[0]?.value, ' GiB')}</Item>
        <Item label='健康状态'>{sensorSummary(rows, latest('memory_health')[0]?.value)}</Item>
      </Descriptions>
    </Card>}
    {tab === 'network' && <Card title='网络信息' size='small'>
      <Descriptions bordered size='small' column={1}><Item label='网卡健康状态'>{health(latest('nic_health')[0]?.value)}</Item></Descriptions>
    </Card>}
    {tab === 'storage' && <Storage metrics={metrics} />}
    {tab === 'fan' && <Card title='风扇信息' size='small'>
      <Table size='small' pagination={false} dataSource={components(metrics, ['fan_health', 'fan_speed'])} columns={[
        { title: '风扇名称', dataIndex: 'name', render: (name) => name || '—' },
        { title: '转速', render: (_, row) => assetNumber(row.readings.fan_speed, row.unit === 'Percent' ? '%' : row.unit ? ' ' + row.unit : '') },
        { title: '健康状态', render: (_, row) => health(row.readings.fan_health) },
      ]} />
    </Card>}
    <Temperatures metrics={metrics} tab={tab} rows={rows} />
  </>;
}

export default function ServerDashboard({ data, device, actions, refresh, active }: Props) {
  const [tab, setTab] = useState<ServerTab>('asset');
  const metrics = useServerMetrics(device, data.metrics, tab, refresh, active);
  return <div className='linux-dashboard server-dashboard'>
    <div className='linux-dashboard-heading'>
      <Typography.Title level={4}>服务器仪表盘</Typography.Title>
      {tab !== 'cmdb' && <Space wrap><Tag color='purple'>API</Tag><span>最近 1 小时 · 每 30 秒刷新</span>
        {metrics.checked && <span>更新于 {moment.unix(metrics.checked).format('HH:mm:ss')}</span>}
      </Space>}
    </div>
    <Tabs activeKey={tab} onChange={(key) => setTab(key as ServerTab)} destroyInactiveTabPane>
      {Object.entries(serverTabs).map(([key, { title }]) => <Tabs.TabPane key={key} tab={title} />)}
    </Tabs>
    {metrics.error && <Alert className='mb-3' type='error' showIcon message={metrics.error} />}
    {tab === 'asset' ? <ServerAsset data={data} device={device} actions={actions} metrics={metrics} />
      : tab === 'cmdb' ? <CmdbInfo key={device.cmdb_id} id={device.cmdb_id} />
      : metrics.loading ? <Spin /> : !metrics.error && <Hardware tab={tab} metrics={metrics} />}
  </div>;
}
