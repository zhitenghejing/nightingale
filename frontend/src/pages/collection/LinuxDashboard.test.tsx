/** @jest-environment jsdom */
import React from 'react';
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import request from '@/utils/request';
import LinuxDashboard, { supportsLinuxDashboard, linuxStorageMetrics, LinuxGauge } from './LinuxDashboard';
jest.mock('@/utils/request', () => jest.fn());
jest.mock('@ant-design/plots', () => ({ Area: (props) => <div aria-label='area-chart'>{JSON.stringify(props.data)}</div>, Bar: (props) => <div aria-label='bar-chart'>{JSON.stringify(props.data)}</div> }));
jest.mock('./LinuxTrendChart', () => (props) => <div aria-label='native-timeseries' data-ticks={props.yAxisTicks?.join(',')}>{JSON.stringify(props.points)}</div>);
const data: any = { target: { ident: 'linux-test', os: '', group_objs: [{ name: 'Linux业务' }] }, collector_name: 'SNMP采集', device: { id: 'device-1', name: 'Linux 主机', address: '192.0.2.1', interval_seconds: 30, labels: {}, collection: { revision: 'rev-1' }, profile: { name: 'SNMP采集', catalog: { category_path: ['主机系统', 'Linux', 'X86'] } } }, metrics: [{ name: '1 分钟平均负载' }, { name: 'CPU 使用率' }, { name: '物理内存总量' }, { name: '磁盘读取 IOPS' }] };
beforeEach(() => { jest.clearAllMocks(); jest.mocked(request).mockResolvedValue({ dat: { metrics: {} } }); });
test('Linux classification uses device taxonomy or actual OS', () => {
  expect(supportsLinuxDashboard(data)).toBe(true);
  expect(supportsLinuxDashboard({ ...data, metrics: [{ name: 'CPU usage' }] })).toBe(false);
  expect(supportsLinuxDashboard({ target: { os: 'Linux 6.8' } } as any)).toBe(true);
  expect(supportsLinuxDashboard({ target: { os: 'Windows' } } as any)).toBe(false);
});
test('storage joins by index and timestamp and excludes memory and invalid samples', () => {
  const series = (index, description, values) => ({ metric: { index, storage_description: description }, values });
  const result = linuxStorageMetrics({ snmp_storage_size: [series('1', '/', [[10, '100'], [20, '0']]), series('2', 'Physical memory', [[10, '100']])], snmp_storage_used: [series('2', 'Physical memory', [[10, '25']]), series('1', '/', [[10, '40'], [20, '20']])], snmp_storage_allocation_units: [series('1', '/', [[10, '4096'], [20, '4096']])] });
  expect(result['磁盘使用率']).toEqual([series('1', '/', [[10, '40']])]);
  expect(result['磁盘空闲量'][0].values).toEqual([[10, '245760']]);
});
test('nine categories query saved metrics and distinguish unconfigured collection', async () => {
  render(<LinuxDashboard data={data} subject={{ device_id: 'device-1' }} refresh={0} />);
  expect(screen.getAllByRole('tab')).toHaveLength(9);
  expect(screen.queryByRole('tab', { name: '历史信息' })).toBeNull();
  expect(request).not.toHaveBeenCalled();
  expect(screen.queryByText('系统负载趋势')).toBeNull();
  fireEvent.click(screen.getByRole('tab', { name: 'CPU信息' }));
  await waitFor(() => expect(jest.mocked(request).mock.calls.some(([url]) => url.includes('profile_metric=CPU'))).toBe(true));
  expect(jest.mocked(request).mock.calls.slice(-1)[0][0]).toContain('/devices/device-1/metrics');
  expect(jest.mocked(request).mock.calls.slice(-1)[0][0]).toContain('step_seconds=30');
  fireEvent.click(screen.getByRole('tab', { name: '进程' }));
  expect(screen.getAllByText(/当前模板未配置此项采集/)).toHaveLength(2);

});
test('query failures are visible and refresh retries successfully', async () => {
  jest.mocked(request).mockRejectedValueOnce(new Error('datasource unavailable'));
  const props = { data, subject: { device_id: 'device-1' }, refresh: 0 };
  const view = render(<LinuxDashboard {...props} />);
  fireEvent.click(screen.getByRole('tab', { name: 'CPU信息' }));
  expect(await screen.findByText('datasource unavailable')).toBeTruthy();
  view.rerender(<LinuxDashboard {...props} refresh={1} />);
  await waitFor(() => expect(screen.queryByText('datasource unavailable')).toBeNull());
});


test.each([[0, 0], [14.06, 14], [70.75, 71], [72.47, 72], [100, 100]])('dial %s shows a rounded value of %s with a complete scale', (value, percent) => {
  const view = render(<LinuxGauge title='CPU' value={value} />);
  const meter = screen.getByRole('meter', { name: 'CPU' });
  expect(meter.getAttribute('aria-valuenow')).toBe(String(percent));
  expect(screen.getByText(`${percent}%`)).toBeTruthy();
  expect([...meter.querySelectorAll('.linux-dashboard-dial-band')].map((el) => el.getAttribute('stroke'))).toEqual(['#B8E986', '#7ED321', '#00CD00', '#ffe58f', '#fa8c16', '#ff4d4f']);
  expect([...meter.querySelectorAll('.linux-dashboard-dial-tick')].map((el) => el.textContent)).toEqual(['0', '20', '40', '60', '80', '100']);
  const needle = meter.querySelector('.linux-dashboard-dial-needle')!;
  // Zero points left/down, 50 points up, 100 points right/down.
  expect(Number(needle.getAttribute('x2')) < 180).toBe(percent < 50);
  view.unmount();
});
test('CPU memory and Swap share rounded gauges and the shortened memory title', async () => {
  const names = ['CPU 使用率', '有效内存使用率（扣除 buffers/cache）', 'Swap 使用率'];
  const metrics = Object.fromEntries(names.map((name, i) => [name, [{ metric: {}, values: [[Date.now() / 1000, String([14, 70.75, 72.47][i])]] }]]));
  jest.mocked(request).mockResolvedValue({ dat: { metrics } });
  const view = render(<LinuxDashboard data={{ ...data, metrics: names.map((name) => ({ name, expression: '', unit: '', note: '' })) }} subject={{ device_id: 'device-1' }} refresh={0} />);
  fireEvent.click(screen.getByRole('tab', { name: 'CPU信息' }));
  expect(await screen.findByText('14%')).toBeTruthy();
  fireEvent.click(screen.getByRole('tab', { name: '内存信息' }));
  expect(await screen.findByText('71%')).toBeTruthy();
  expect(screen.getByText('72%')).toBeTruthy();
  expect(screen.getByText('内存使用率', { selector: '.ant-card-head-title' })).toBeTruthy();
  expect(screen.queryByText('内存使用率（扣除 buffers/cache）', { selector: '.ant-card-head-title' })).toBeNull();
  expect(screen.getAllByRole('meter')).toHaveLength(2);
  jest.mocked(request).mockResolvedValue({ dat: { metrics: { ...metrics, 'Swap 使用率': [{ metric: {}, values: [[Date.now() / 1000, '100']] }] } } });
  view.rerender(<LinuxDashboard data={{ ...data, metrics: names.map((name) => ({ name, expression: '', unit: '', note: '' })) }} subject={{ device_id: 'device-1' }} refresh={1} />);
  expect(await screen.findByText('100%')).toBeTruthy();
  const swap = view.container.querySelectorAll('.linux-dashboard-gauge')[1];
  expect(swap.querySelector('[role="meter"]')!.getAttribute('aria-valuenow')).toBe('100');
});

test('memory information retains memory and Swap charts without CPU charts or queries', async () => {
  const names = ['CPU 使用率', '有效内存使用率（扣除 buffers/cache）', 'Swap 使用率', '物理内存总量'];
  const metrics = Object.fromEntries(names.map((name) => [name, [{ metric: {}, values: [[Date.now() / 1000, '40']] }]]));
  jest.mocked(request).mockResolvedValue({ dat: { metrics } });
  render(<LinuxDashboard data={{ ...data, metrics: names.map((name) => ({ name, expression: '', unit: '', note: '' })) }} subject={{ device_id: 'device-1' }} refresh={0} />);
  fireEvent.click(screen.getByRole('tab', { name: '内存信息' }));
  expect(await screen.findByRole('meter', { name: '内存使用率' })).toBeTruthy();
  expect(screen.getByRole('meter', { name: 'Swap 使用率' })).toBeTruthy();
  for (const title of ['内存使用趋势', 'Swap 使用趋势', '内存容量趋势']) expect(screen.getByText(title)).toBeTruthy();
  expect(screen.queryByText('CPU 平均使用率')).toBeNull();
  expect(screen.queryByText('CPU 使用趋势')).toBeNull();
  const url = jest.mocked(request).mock.calls.slice(-1)[0][0];
  expect(new URL(url, 'http://localhost').searchParams.getAll('profile_metric')).toEqual(names.slice(1));
  fireEvent.click(screen.getByRole('tab', { name: 'CPU信息' }));
  expect(await screen.findByRole('meter', { name: 'CPU 平均使用率' })).toBeTruthy();
  expect(screen.getByText('CPU 使用趋势')).toBeTruthy();
  expect(screen.getByText('系统负载趋势')).toBeTruthy();
  for (const title of ['内存使用率', '内存使用趋势', 'Swap 使用率', 'Swap 使用趋势', '内存容量趋势']) expect(screen.queryByText(title)).toBeNull();
  expect(new URL(jest.mocked(request).mock.calls.slice(-1)[0][0], 'http://localhost').searchParams.getAll('profile_metric')).toEqual(['CPU 使用率']);
});

test('SSH dashboard queries its own panels even when the bound template uses raw metric names', async () => {
  const values = [[Date.now() / 1000, '42']];
  jest.mocked(request).mockImplementation(async (url) => {
    const panel = new URL(url, 'http://localhost').searchParams.get('linux_ssh_panel');
    return { dat: { metrics: panel === 'cpu' ? { 'CPU 使用率': [{ metric: { cpu: 'all' }, values }] } : {
      磁盘使用率: [{ metric: { mount: '/data' }, values }],
      磁盘总量: [{ metric: { mount: '/', }, values: [[values[0][0], '1073741824']] }, { metric: { mount: '/data' }, values: [[values[0][0], '3221225472']] }],
    } } };
  });
  const ssh = { ...data, device: { ...data.device, protocol: 'ssh' }, metrics: [{ name: 'linux_ssh_cpu_usage_ratio' }] };
  expect(supportsLinuxDashboard(ssh)).toBe(true);
  render(<LinuxDashboard data={ssh} subject={{ device_id: 'device-1' }} refresh={0} />);
  expect(screen.getByText('SSH')).toBeTruthy();
  fireEvent.click(screen.getByRole('tab', { name: 'CPU信息' }));
  expect(await screen.findByRole('meter', { name: 'CPU 平均使用率' })).toHaveAttribute('aria-valuenow', '42');
  fireEvent.click(screen.getByRole('tab', { name: '硬盘' }));
  const row = await screen.findByRole('row', { name: /\/data/ });
  expect(row).toHaveTextContent('3 GiB');
});

test('Linux SNMP uses dedicated network, process and listener queries without changing its saved profile', async () => {
  jest.mocked(request).mockResolvedValue({ dat: { metrics: {} } });
  const snmp = { ...data, device: { ...data.device, protocol: 'snmp_v2c' } };
  render(<LinuxDashboard data={snmp} subject={{ device_id: 'device-1' }} refresh={0} />);
  for (const [title, panel] of [['网络信息', 'network'], ['进程', 'process'], ['监听端口', 'ports']]) {
    fireEvent.click(screen.getByRole('tab', { name: title }));
    await waitFor(() => expect(jest.mocked(request).mock.calls.at(-1)?.[0]).toContain(`linux_snmp_panel=${panel}`));
  }
});

test('process panels rank the latest CPU and RSS separately and match by process identity', async () => {
  const now = Date.now() / 1000;
  const mib = 1024 ** 2;
  const series = (process: string, index: string, value: number, time = now) => ({ metric: { process, index }, values: [[time, String(value)]] });
  const cpu = Array.from({ length: 12 }, (_, i) => series(`worker-${i}`, String(i), i === 11 ? 59.9 : i));
  const rss = Array.from({ length: 12 }, (_, i) => series(`worker-${i}`, String(i), (12 - i) * 10 * mib));
  jest.mocked(request).mockResolvedValue({ dat: { metrics: {
    '进程 CPU 使用率': [...cpu, series('expired', '20', 1000, now - 600), series('worker-11', '21', 60)],
    '进程内存使用量': [...rss, series('worker-11', '21', 14 * mib)],
    物理内存总量: [{ metric: {}, values: [[now, String(200 * mib)]] }],
  } } });
  const snmp = { ...data, device: { ...data.device, protocol: 'snmp_v2c' } };
  render(<LinuxDashboard data={snmp} subject={{ device_id: 'device-1' }} refresh={0} />);
  fireEvent.click(screen.getByRole('tab', { name: '进程' }));
  const cpuRows = within(await screen.findByRole('list', { name: 'CPU资源占用率前十' })).getAllByRole('listitem');
  const rssRows = within(screen.getByRole('list', { name: '内存资源占用前十' })).getAllByRole('listitem');
  expect(cpuRows).toHaveLength(10);
  expect(rssRows).toHaveLength(10);
  expect(within(cpuRows[0]).getByTitle('worker-11 · PID 21')).toBeTruthy();
  expect(within(cpuRows[0]).getByLabelText('CPU 使用率')).toHaveTextContent('60%');
  expect(within(cpuRows[0]).getByLabelText('RSS')).toHaveTextContent('14 MiB');
  expect(within(cpuRows[1]).getByLabelText('RSS')).toHaveTextContent('10 MiB');
  expect(within(rssRows[0]).getByText('worker-0')).toBeTruthy();
  expect(within(rssRows[0]).getByLabelText('内存使用率')).toHaveTextContent('60%');
  expect(within(rssRows[0]).getByLabelText('RSS')).toHaveTextContent('120 MiB');
  const color = (row: HTMLElement) => (row.querySelector('.linux-dashboard-process-track > span') as HTMLElement).style.backgroundColor;
  expect(cpuRows.slice(0, 2).map(color)).toEqual(['rgb(255, 229, 143)', 'rgb(0, 205, 0)']);
  expect(rssRows.slice(0, 2).map(color)).toEqual(['rgb(255, 229, 143)', 'rgb(0, 205, 0)']);
  expect(screen.queryByText('expired')).toBeNull();
});

test('the disk table groups two-level paths and shows capacity for one mount per group', async () => {
  const mounts = [
    { mount: '/', size: 1, usage: 10 },
    { mount: '/var/lib/docker/a', size: 3, usage: 70 },
    { mount: '/var/lib', size: 2, usage: 20 },
    { mount: '/var/lib/docker/b', size: 4, usage: 90 },
    { mount: '/run/user/1001', size: 5, usage: 30 },
    { mount: '/run/user/1002', size: 6, usage: 50 },
  ];
  const values = (size: number) => [[Date.now() / 1000, String(size)]];
  jest.mocked(request).mockResolvedValue({ dat: { metrics: {
    磁盘使用率: mounts.map(({ mount, usage }) => ({ metric: { mount }, values: values(usage) })),
    磁盘总量: mounts.map(({ mount, size }) => ({ metric: { mount }, values: values(size * 1024 ** 3) })),
  } } });
  const ssh = { ...data, device: { ...data.device, protocol: 'ssh' } };
  render(<LinuxDashboard data={ssh} subject={{ device_id: 'device-1' }} refresh={0} />);
  fireEvent.click(screen.getByRole('tab', { name: '硬盘' }));
  expect(await screen.findByTitle('/')).toHaveTextContent(/^\/$/);
  const parent = screen.getByText('/var/lib', { exact: true });
  expect(parent).toHaveAttribute('title', '/var/lib\n/var/lib/docker/a\n/var/lib/docker/b');
  expect(parent.closest('tr')).toHaveTextContent('2 GiB');
  expect(parent.closest('tr')).toHaveTextContent('20%');
  const busiest = screen.getByText('/run/user', { exact: true });
  expect(busiest).toHaveAttribute('title', '/run/user/1001\n/run/user/1002');
  expect(busiest.closest('tr')).toHaveTextContent('6 GiB');
  expect(busiest.closest('tr')).toHaveTextContent('50%');
  expect(screen.getAllByRole('row')).toHaveLength(4);
});

test('the disk tab shows one trend per two-level path on a fixed percentage axis', async () => {
  const now = Math.floor(Date.now() / 1000);
  jest.mocked(request).mockResolvedValue({ dat: { metrics: {
    磁盘使用率: [
      { metric: { mount: '/var/lib/a' }, values: [[now - 30, '80'], [now, '40']] },
      { metric: { mount: '/var/lib' }, values: [[now - 30, '15'], [now, '25']] },
      { metric: { mount: '/run/user/1000' }, values: [[now - 30, '70'], [now, '30']] },
      { metric: { mount: '/run/user/1001' }, values: [[now - 30, '50'], [now, '60']] },
    ],
  } } });
  const ssh = { ...data, device: { ...data.device, protocol: 'ssh' } };
  render(<LinuxDashboard data={ssh} subject={{ device_id: 'device-1' }} refresh={0} />);
  fireEvent.click(screen.getByRole('tab', { name: '硬盘' }));
  expect(screen.getByText('主机硬盘使用趋势')).toBeTruthy();
  expect(screen.queryByText('硬盘使用率')).toBeNull();
  expect(screen.queryByLabelText('bar-chart')).toBeNull();
  const trend = await screen.findByLabelText('native-timeseries');
  expect(trend).toHaveAttribute('data-ticks', '0,20,40,60,80,100');
  expect(JSON.parse(trend.textContent!)).toEqual([
    { series: '/var/lib', time: (now - 30) * 1000, value: 15 },
    { series: '/var/lib', time: now * 1000, value: 25 },
    { series: '/run/user', time: (now - 30) * 1000, value: 70 },
    { series: '/run/user', time: now * 1000, value: 60 },
  ]);
});

test('hard drive I/O charts display hard drive labels while querying the saved metric names', async () => {
  const names = ['磁盘读取 IOPS', '磁盘写入 IOPS', '磁盘读取速率', '磁盘写入速率'];
  const sample = [{ metric: { disk_name: 'sda' }, values: [[Date.now() / 1000, '10']] }];
  jest.mocked(request).mockResolvedValue({ dat: { metrics: Object.fromEntries(names.map((name) => [name, sample])) } });
  render(<LinuxDashboard data={{ ...data, metrics: names.map((name) => ({ name })) }} subject={{ device_id: 'device-1' }} refresh={0} />);
  fireEvent.click(screen.getByRole('tab', { name: '硬盘IO' }));
  expect(screen.getByText('硬盘I/O每秒读写次数')).toBeTruthy();
  expect(screen.getByText('硬盘 I/O 每秒读写大小')).toBeTruthy();
  const labels = (await screen.findAllByLabelText('native-timeseries')).map((chart) => JSON.parse(chart.textContent!).map((point) => point.series));
  expect(labels).toEqual([['硬盘读取 IOPS · sda', '硬盘写入 IOPS · sda'], ['硬盘读取速率 · sda', '硬盘写入速率 · sda']]);
  const url = new URL(jest.mocked(request).mock.calls.at(-1)![0], 'http://localhost');
  expect(url.searchParams.getAll('profile_metric')).toEqual(names);
});
