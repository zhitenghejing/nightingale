import React, { useEffect, useState } from 'react';
import { Alert, Card, Empty, Select, Space, Spin, Table, Tabs, Tag, Typography } from 'antd';
import moment from 'moment';
import request from '@/utils/request';
import { RequestMethod } from '@/store/common';
import { DeviceDetailData, DeviceSubject, getAgentDeviceMetrics } from '@/services/collection';
import LinuxTrendChart from './LinuxTrendChart';
import { errorText } from './errors';
import './LinuxDashboard.less';

const diskPercentTicks = [0, 20, 40, 60, 80, 100];
const usageBands: [number, number, string][] = [[0, 20, '#B8E986'], [20, 40, '#7ED321'], [40, 60, '#00CD00'], [60, 80, '#ffe58f'], [80, 90, '#fa8c16'], [90, 100, '#ff4d4f']];
const memoryMetrics = ['有效内存使用率（扣除 buffers/cache）', '物理内存占用率（含 buffers/cache）', 'Swap 使用率', '物理内存总量', '物理内存空闲量', '有效内存已用量', '内存 buffers', '内存 cache'];
const processCPU = '进程 CPU 使用率';
const processRSS = '进程内存使用量';
const memoryTotal = '物理内存总量';
const groups: Record<string, string[]> = {
  cpu: ['CPU 使用率', '1 分钟平均负载', '5 分钟平均负载', '15 分钟平均负载'],
  memory: memoryMetrics,
  network: ['network_in', 'network_out', '网络接收速率', '网络发送速率', '网络延迟', '丢包率'],
  disk: ['disk', '磁盘使用率', '磁盘总量', '磁盘空闲量', '磁盘已用量'],
  io: ['磁盘读取 IOPS', '磁盘写入 IOPS', '磁盘读取速率', '磁盘写入速率'],
  process: [processCPU, processRSS],
  ports: ['监听端口'],
};
function diskMountLabel(path: string) {
  if (!path.startsWith('/')) return path;
  const levels = path.split('/').filter(Boolean);
  return levels.length > 2 ? `/${levels.slice(0, 2).join('/')}` : path;
}

const tabs = [['asset', '资产信息'], ['cpu', 'CPU信息'], ['memory', '内存信息'], ['network', '网络信息'], ['disk', '硬盘'], ['io', '硬盘IO'], ['process', '进程'], ['ports', '监听端口'], ['topology', '拓扑']];
interface Series { metric: Record<string, string>; values: [number, string][]; }
type Metrics = Record<string, Series[]>;
type ProcessUsage = { id: string; name: string; pid?: string; cpu?: number; rss?: number };

function processUsage(metrics: Metrics, cutoff: number) {
  const processes = new Map<string, ProcessUsage>();
  for (const [metric, field] of [[processCPU, 'cpu'], [processRSS, 'rss']] as const) {
    for (const series of metrics[metric] || []) {
      const sample = series.values.at(-1);
      const value = Number(sample?.[1]);
      if (!sample || sample[0] < cutoff || !Number.isFinite(value) || value < 0) continue;
      const pid = series.metric.pid || series.metric.index;
      const name = series.metric.process || (pid && `PID ${pid}`);
      if (!name) continue;
      const id = JSON.stringify([name, pid]);
      const process = processes.get(id) ?? { id, name, pid };
      process[field] = value;
      processes.set(id, process);
    }
  }
  return [...processes.values()];
}

function ProcessRanking({ title, kind, rows, total, fallback }: { title: string; kind: 'cpu' | 'rss'; rows: ProcessUsage[]; total?: number; fallback: React.ReactNode }) {
  const ranked = rows.flatMap((row) => row[kind] === undefined ? [] : [{ ...row, value: row[kind]! }])
    .sort((a, b) => b.value - a.value || a.name.localeCompare(b.name) || (a.pid || '').localeCompare(b.pid || '')).slice(0, 10);
  const max = ranked[0]?.value || 1;
  const number = (value: number) => value.toLocaleString(undefined, { maximumFractionDigits: 2 });
  return <Card title={title} size='small' className='linux-dashboard-process'>
    {ranked.length ? <>
      <div className='linux-dashboard-process-header' aria-hidden='true'><span>进程</span><span>{kind === 'cpu' ? '%CPU' : '%MEM'}</span><span>RSS</span></div>
      <ol className='linux-dashboard-process-list' aria-label={title}>
        {ranked.map(({ id, name, pid, value, rss }, index) => {
          const percent = kind === 'cpu' ? value : total && total > 0 ? 100 * value / total : undefined;
          const band = percent === undefined ? undefined : usageBands.find(([, end]) => percent < end) ?? usageBands.at(-1);
          return <li key={id}>
            <span className='linux-dashboard-process-rank' aria-hidden='true'>{index + 1}</span>
            <span className='linux-dashboard-process-name' title={pid ? `${name} · PID ${pid}` : name}>{name}</span>
            <span className='linux-dashboard-process-track' aria-hidden='true'><span style={{ width: `${100 * value / max}%`, backgroundColor: band?.[2] }} /></span>
            <span className='linux-dashboard-process-percent' aria-label={kind === 'cpu' ? 'CPU 使用率' : '内存使用率'}>{percent === undefined ? '—' : `${number(percent)}%`}</span>
            <span className='linux-dashboard-process-rss-value' aria-label='RSS'>{rss === undefined ? '—' : `${number(rss / 1024 ** 2)} MiB`}</span>
          </li>;
        })}
      </ol>
    </> : fallback}
  </Card>;
}
const diskMount = ({ metric }: Series) => metric.mount || metric.storage_description || metric.mountpoint || metric.path || metric.index || '—';

function preferDiskSample(label: string, sample: { path: string; value?: number }, current: { path: string; value?: number }) {
  const exact = sample.path === label;
  const currentExact = current.path === label;
  return exact !== currentExact ? exact : (sample.value ?? -Infinity) > (current.value ?? -Infinity);
}

function diskTrendPoints(series: Series[]) {
  const groups = new Map<string, Map<number, { path: string; value: number }>>();
  for (const item of series) {
    const path = diskMount(item);
    const label = diskMountLabel(path);
    const samples = groups.get(label) ?? new Map<number, { path: string; value: number }>();
    groups.set(label, samples);
    for (const [timestamp, raw] of item.values) {
      const time = Number(timestamp) * 1000;
      const value = Number(raw);
      if (!Number.isFinite(time) || !Number.isFinite(value)) continue;
      const current = samples.get(time);
      const sample = { path, value };
      if (!current || preferDiskSample(label, sample, current)) samples.set(time, sample);
    }
  }
  return Array.from(groups, ([series, samples]) =>
    Array.from(samples, ([time, { value }]) => ({ time, value, series })).sort((a, b) => a.time - b.time),
  ).flat();
}
export function supportsLinuxDashboard(data: DeviceDetailData): boolean {
  if (data.device?.protocol === 'ssh') return true;
  const linux = (data.device?.profile?.catalog?.category_path || data.target.inventory?.template_path || []).some((part) => /^linux$/i.test(part)) || /^linux/i.test(data.target.os || '');
  // Older Linux packs use different metric names; keep their existing boards by default.
  return linux && (!data.device || data.metrics.some((metric) => metric.name === 'CPU 使用率'));
}
export function linuxPoints(metrics: Metrics, names: string[], disk = '') {
  return names.flatMap((name) => (metrics[name] || []).filter((s) => !disk || (s.metric.disk_name || s.metric.disk) === disk).flatMap((s) => {
    const identity = ['disk_name', 'disk', 'storage_description', 'mountpoint', 'mount', 'path', 'interface', 'process', 'pid', 'cpu'].filter((key) => s.metric[key]);
    const labels = (identity.length ? identity : ['index']).map((key) => s.metric[key]).filter(Boolean).join(' / ');
    return (s.values || []).map(([time, value]) => ({ time: Number(time) * 1000, value: Number(value), series: `${name}${labels ? ` · ${labels}` : ''}` }));
  })).filter((p) => Number.isFinite(p.time) && Number.isFinite(p.value));
}
// Join HOST-RESOURCES rows by their SNMP index, never by array position.
export function linuxStorageMetrics(raw: Metrics): Metrics {
  const result: Metrics = { 磁盘使用率: [], 磁盘总量: [], 磁盘空闲量: [], 磁盘已用量: [] };
  for (const size of raw.snmp_storage_size || []) {
    if (!/^\//.test(size.metric.storage_description || '')) continue;
    const match = (name: string) => (raw[name] || []).find((s) => s.metric.index === size.metric.index && s.metric.storage_description === size.metric.storage_description);
    const used = match('snmp_storage_used'); const units = match('snmp_storage_allocation_units');
    if (!used || !units) continue;
    const usedValues = new Map(used.values); const unitValues = new Map(units.values);
    const values: Record<string, [number, string][]> = { 磁盘使用率: [], 磁盘总量: [], 磁盘空闲量: [], 磁盘已用量: [] };
    for (const [time, blocks] of size.values) {
      const total = Number(blocks) * Number(unitValues.get(time)); const occupied = Number(usedValues.get(time)) * Number(unitValues.get(time));
      if (!Number.isFinite(total) || !Number.isFinite(occupied) || total <= 0 || occupied < 0 || occupied > total) continue;
      for (const [name, value] of Object.entries({ 磁盘使用率: 100 * occupied / total, 磁盘总量: total, 磁盘空闲量: total - occupied, 磁盘已用量: occupied })) values[name].push([time, String(value)]);
    }
    for (const name of Object.keys(values)) if (values[name].length) result[name].push({ metric: size.metric, values: values[name] });
  }
  return result;
}
// The full scale remains visible while the pointer alone follows the sample.
export function LinuxGauge({ value, title }: { value: number; title: string }) {
  const percent = Math.round(Math.max(0, Math.min(100, value)));
  const point = (n: number, radius: number) => {
    const angle = (157.5 + n * 2.25) * Math.PI / 180;
    return { x: 180 + Math.cos(angle) * radius, y: 180 + Math.sin(angle) * radius };
  };
  const needle = point(percent, 78);
  return <svg className='linux-dashboard-dial' viewBox='0 0 360 270' role='meter' aria-label={title} aria-valuemin={0} aria-valuemax={100} aria-valuenow={percent} aria-valuetext={`${percent}%`}>
    {usageBands.map(([start, end, color]) => {
      const from = point(start, 145); const to = point(end, 145);
      return <path key={start} className='linux-dashboard-dial-band' d={`M ${from.x} ${from.y} A 145 145 0 ${end - start > 180 / 2.25 ? 1 : 0} 1 ${to.x} ${to.y}`} fill='none' stroke={color} strokeWidth={8} />;
    })}
    {Array.from({ length: 26 }, (_, i) => i * 4).map((n) => {
      const from = point(n, 140); const to = point(n, n % 20 === 0 ? 134 : 137);
      return <line key={n} className='linux-dashboard-dial-mark' x1={from.x} y1={from.y} x2={to.x} y2={to.y} stroke='#8c9baa' strokeWidth={0.7} />;
    })}
    {[0, 20, 40, 60, 80, 100].map((n) => {
      const pos = point(n, 124);
      return <text key={n} x={pos.x} y={pos.y} textAnchor='middle' dominantBaseline='middle' className='linux-dashboard-dial-tick'>{n}</text>;
    })}
    <line className='linux-dashboard-dial-needle' x1={180} y1={180} x2={needle.x} y2={needle.y} stroke='#4b4b4b' strokeWidth={2.5} strokeLinecap='round' />
    <circle cx={180} cy={180} r={4} fill='white' stroke='#4b4b4b' strokeWidth={2} />
    <text x={180} y={213} textAnchor='middle' className='linux-dashboard-dial-value'>{percent}%</text>
  </svg>;
}
export default function LinuxDashboard({ data, subject, refresh, assetInfo }: { data: DeviceDetailData; subject: DeviceSubject; refresh: number; assetInfo?: React.ReactNode }) {
  const [tab, setTab] = useState('asset');
  const [metrics, setMetrics] = useState<Metrics>({});
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState('');
  const [disk, setDisk] = useState('');
  const [checked, setChecked] = useState(0);
  const device = data.device;
  const ssh = device?.protocol === 'ssh';
  const snmp = device?.protocol === 'snmp_v2c' && supportsLinuxDashboard(data);
  const available = data.metrics.map((m) => m.name);
  const wanted = (groups[tab] || []).filter((name) => available.includes(name));
  if (tab === 'process' && wanted.includes(processRSS) && available.includes(memoryTotal)) wanted.push(memoryTotal);
  if (!device) {
    if (tab === 'cpu') wanted.push('cpu');
    if (tab === 'memory') wanted.push('memory');
    if (tab === 'disk') wanted.push('disk');
    if (tab === 'network') wanted.push('network_in', 'network_out');
  }
  const sshPanel = ssh && !!groups[tab] ? tab : '';
  const snmpPanel = snmp && ['network', 'process', 'ports'].includes(tab) ? tab : '';
  const key = sshPanel || snmpPanel || (device && tab === 'disk' && available.includes('物理内存总量') ? '__storage' : [...new Set(wanted)].join('|'));
  useEffect(() => {
    let active = true;
    setMetrics({}); setError(''); setChecked(0); setDisk('');
    const names = key ? key.split('|') : [];
    if (!names.length) { setLoading(false); return; }
    const load = async () => {
      setLoading(true);
      try {
        const params = new URLSearchParams({ step_seconds: '30' });
        if (sshPanel) params.set('linux_ssh_panel', sshPanel);
        else if (snmpPanel) params.set('linux_snmp_panel', snmpPanel);
        else if (key !== '__storage') names.forEach((name) => params.append('profile_metric', name));
        const result = device ? await request(`/api/n9e/collection/devices/${device.id}/metrics?${params}`, { method: RequestMethod.Get, silence: true }).then((r) => r.dat) : await getAgentDeviceMetrics(subject);
        if (active) {
          setMetrics(key === '__storage' ? linuxStorageMetrics(result.metrics) : result.metrics); setChecked(Date.now());
          setError(Object.values(result.metric_errors || {}).some(Boolean) ? '部分指标查询失败，请检查数据源后重试。' : '');
        }
      } catch (e) { if (active) { setMetrics({}); setError(errorText(e, '指标查询失败')); } }
      finally { if (active) setLoading(false); }
    };
    load(); const timer = window.setInterval(load, 30000);
    return () => { active = false; window.clearInterval(timer); };
  }, [key, sshPanel, snmpPanel, subject.device_id, subject.ident, device?.collection.revision, refresh]);
  const cutoff = Date.now() - Math.max(120, (device?.interval_seconds || 30) * 3) * 1000;
  const latest = (name: string) => {
    const points = linuxPoints(metrics, [name]).filter((p) => p.time >= cutoff);
    return points.length === 1 ? points[0].value : points.length ? points.reduce((a, b) => a.time > b.time ? a : b).value : undefined;
  };
  const display = (value?: number, unit = '') => value === undefined ? '—' : `${value.toLocaleString(undefined, { maximumFractionDigits: 2 })}${unit}`;
  const bytes = (value?: number) => value === undefined || !Number.isFinite(value) ? '—' : value >= 1024 ** 3 ? display(value / 1024 ** 3, ' GiB') : display(value / 1024 ** 2, ' MiB');
  const empty = (names: string[]) => <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description={ssh ? (names.includes('Swap 使用率') && latest('Swap 总量') === 0 ? '设备未配置 Swap。' : '当前时间范围暂无 SSH 采集样本。') : (snmpPanel || key === '__storage' || names.some((n) => available.includes(n))) ? '当前时间范围暂无样本，请检查采集状态和设备 SNMP 视图。' : '当前模板未配置此项采集，请在模板中心补充采集项并更新设备。'} />;
  const chart = (title: string, names: string[], unit = '', selectedDisk = '') => {
    const points = linuxPoints(metrics, names, selectedDisk);
    const trendPoints = tab === 'io' ? points.map((point) => ({ ...point, series: point.series.replace(/^磁盘/, '硬盘') })) : points;
    return <Card title={title} size='small' className='linux-dashboard-chart'>
      {points.length ? <LinuxTrendChart points={trendPoints} unit={unit} /> : loading ? <Spin /> : empty(names)}
    </Card>;
  };
  const gauge = (title: string, name: string) => {
    const value = latest(name);
    return <Card title={title} size='small' className='linux-dashboard-gauge'>{value === undefined ? loading ? <Spin /> : empty([name]) : <LinuxGauge value={value} title={title} />}</Card>;
  };
  const cpu = device ? 'CPU 使用率' : 'cpu';
  const memory = device ? '有效内存使用率（扣除 buffers/cache）' : 'memory';
  const processes = tab === 'process' ? processUsage(metrics, cutoff / 1000) : [];
  const ioDisks = [...new Set(Object.values(metrics).flatMap((series) => series.map((s) => s.metric.disk_name || s.metric.disk).filter(Boolean)))].sort();
  const diskNames = ['disk', '磁盘使用率'];
  const diskTrend = tab === 'disk' ? diskTrendPoints(diskNames.flatMap((name) => metrics[name] || [])) : [];
  const last = (series?: Series) => series?.values.slice(-1)[0];
  const diskSamples = diskNames.flatMap((name) => (metrics[name] || []).map((series) => {
    const size = (metric: string) => Number(last(metrics[metric]?.find((candidate) => diskMount(candidate) === diskMount(series)
      && candidate.metric.index === series.metric.index))?.[1]);
    const total = size('磁盘总量');
    const free = size('磁盘空闲量');
    const value = linuxPoints({ [name]: [series] }, [name]).slice(-1)[0]?.value;
    const freePercent = total > 0 && Number.isFinite(free) ? (100 * free / total) : value === undefined ? undefined : 100 - value;
    return { path: diskMount(series), value, total, free, freePercent, used: size('磁盘已用量') };
  }));
  const diskGroups = new Map<string, { sample: (typeof diskSamples)[number]; paths: Set<string> }>();
  for (const sample of diskSamples) {
    const label = diskMountLabel(sample.path);
    const group = diskGroups.get(label);
    if (!group) {
      diskGroups.set(label, { sample, paths: new Set([sample.path]) });
      continue;
    }
    group.paths.add(sample.path);
    if (preferDiskSample(label, sample, group.sample)) {
      group.sample = sample;
    }
  }
  const diskRows = Array.from(diskGroups, ([name, { sample, paths }]) => ({ ...sample, name, fullPaths: [...paths].sort().join('\n') }));
  const portSeries = metrics['监听端口'] || [];
  const lastPortSample = Math.max(...portSeries.map((series) => Number(last(series)?.[0] || 0)));
  const portRows = portSeries.filter((series) => !ssh || (lastPortSample >= Date.now() / 1000 - 60 && Number(last(series)?.[0]) === lastPortSample))
    .map((series, index) => ({ ...series.metric, address: series.metric.listen_address || series.metric.address || '—', process: series.metric.process || '—', key: index }));

  return <div className='linux-dashboard'>
    <div className='linux-dashboard-heading'><Typography.Title level={4}>Linux 系统仪表盘</Typography.Title><Space><Tag color='purple'>{ssh ? 'SSH' : device ? 'SNMP' : 'Agent'}</Tag><span>最近 1 小时 · 每 30 秒刷新</span><span>{checked ? `更新于 ${moment(checked).format('HH:mm:ss')}` : ''}</span></Space></div>
    {error && <Alert type='error' showIcon message={error} />}
    <Tabs activeKey={tab} onChange={setTab} destroyInactiveTabPane>
      {tabs.map(([id, title]) => <Tabs.TabPane key={id} tab={title} />)}
    </Tabs>
    {tab === 'asset' && <>
      {assetInfo && <div className='linux-dashboard-asset-info mb-3'>{assetInfo}</div>}
    </>}
    {tab === 'cpu' && <>
      <div className='linux-dashboard-gauge-row'>{gauge('CPU 平均使用率', cpu)}{chart('CPU 使用趋势', [cpu], '%')}</div>
      {chart('系统负载趋势', ['1 分钟平均负载', '5 分钟平均负载', '15 分钟平均负载'], '负载')}
    </>}
    {tab === 'memory' && <>
      <div className='linux-dashboard-gauge-row'>{gauge('内存使用率', memory)}{chart('内存使用趋势', [memory, '物理内存占用率（含 buffers/cache）'], '%')}</div>
      <div className='linux-dashboard-gauge-row'>{gauge('Swap 使用率', 'Swap 使用率')}{chart('Swap 使用趋势', ['Swap 使用率'], '%')}</div>
      {chart('内存容量趋势', ['物理内存总量', '物理内存空闲量', '有效内存已用量', '内存 buffers', '内存 cache'], 'bytes')}
    </>}
    {tab === 'network' && <>{chart('延迟 / 丢包趋势', ['网络延迟', '丢包率'], 'ms / %')}{chart('网络流量趋势', ['network_in', 'network_out', '网络接收速率', '网络发送速率'], 'bit/s')}</>}
    {tab === 'disk' && <><Card title='主机硬盘使用趋势' size='small' className='linux-dashboard-chart'>
      {diskTrend.length ? <LinuxTrendChart points={diskTrend} unit='%' yAxisTicks={diskPercentTicks} /> : loading ? <Spin /> : empty(diskNames)}
    </Card><Card title='主机分区列表' size='small'><Table rowKey='name' dataSource={diskRows} pagination={false} columns={[{ title: '分区', dataIndex: 'name', width: '40%', ellipsis: { showTitle: false }, render: (name: string, row) => <span title={row.fullPaths}>{name}</span> }, { title: '总大小', dataIndex: 'total', render: bytes }, { title: '空闲大小', dataIndex: 'free', render: bytes }, { title: '空闲率', dataIndex: 'freePercent', render: (v) => display(v, '%') }, { title: '使用率', dataIndex: 'value', render: (v) => display(v, '%') }, { title: '已用大小', dataIndex: 'used', render: bytes }]} locale={{ emptyText: empty(diskNames) }} /></Card></>}
    {tab === 'io' && <><Space className='mb-3'>硬盘<Select aria-label='硬盘' value={disk} onChange={setDisk} style={{ minWidth: 180 }} options={[{ value: '', label: '全部硬盘' }, ...ioDisks.map((value) => ({ value, label: value }))]} /></Space>{chart('硬盘I/O每秒读写次数', ['磁盘读取 IOPS', '磁盘写入 IOPS'], '次/秒', disk)}{chart('硬盘 I/O 每秒读写大小', ['磁盘读取速率', '磁盘写入速率'], 'bytes/s', disk)}</>}
    {tab === 'process' && <div className='linux-dashboard-two-col'>
      <ProcessRanking title='CPU资源占用率前十' kind='cpu' rows={processes} fallback={loading ? <Spin /> : empty([processCPU])} />
      <ProcessRanking title='内存资源占用前十' kind='rss' rows={processes} total={latest(memoryTotal)} fallback={loading ? <Spin /> : empty([processRSS])} />
    </div>}
    {tab === 'ports' && <Card title='监听端口' size='small'><Table dataSource={portRows} pagination={false} columns={[{ title: '监听端口', dataIndex: 'port' }, { title: '监听协议', dataIndex: 'protocol' }, { title: '监听 IP', dataIndex: 'address' }, { title: '进程名', dataIndex: 'process' }]} locale={{ emptyText: empty(['监听端口']) }} /></Card>}
    {tab === 'topology' && <Card title='端口下联设备拓扑' size='small'><Empty description='当前设备尚未关联拓扑数据。需要配置端口邻居发现及资产关系后展示。' /></Card>}
  </div>;
}
