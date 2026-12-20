/** @jest-environment jsdom */
import React from 'react';
import request from '@/utils/request';
jest.mock('@/utils/request', () => ({ __esModule: true, default: jest.fn() }));
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import DeviceEditor from './DeviceEditor';
import { blankDevice } from './model';
import { api, catalog, resetMock, saveAsset } from './testApi';
jest.mock('./api', () => require('./testApi'));
beforeAll(() => {
  window.matchMedia = jest.fn().mockImplementation(() => ({ matches: false, addListener: jest.fn(), removeListener: jest.fn() }));
  const original = window.getComputedStyle;
  window.getComputedStyle = (e) => original(e);
});
beforeEach(() => {
  resetMock();
  jest.clearAllMocks();
});
it('selects the exact material, fills canonical identity and saves its stable ID with the asset', async () => {
  const draft = { ...blankDevice, customer: '医院', room: '北院7号楼11F', rack: '5号柜', rackId: 'rack', uStart: 1, uEnd: 1, disks: [] };
  render(<DeviceEditor editor={{ mode: 'add', device: draft }} devices={[]} catalog={catalog} onClose={jest.fn()} onSaved={async () => {}} />);
  const dialog = screen.getByRole('dialog');
  await waitFor(() => expect(within(dialog).getByLabelText('客户信息')).toHaveProperty('value', '医院'));
  fireEvent.change(within(dialog).getByLabelText('序列号'), { target: { value: 'MATERIAL-001' } });
  fireEvent.mouseDown(within(dialog).getByLabelText('设备素材型号'));
  fireEvent.click(await screen.findByText('Dell 戴尔 PowerEdge R750 · 2U'));
  expect(within(dialog).getByLabelText('厂商')).toHaveProperty('value', 'Dell');
  expect(within(dialog).getByLabelText('型号')).toHaveProperty('value', 'PowerEdge R750');
  expect(within(dialog).getByLabelText('结束 U 位')).toHaveProperty('value', '2');
  fireEvent.click(within(dialog).getByRole('button', { name: '保存设备' }));
  await waitFor(() =>
    expect(saveAsset).toHaveBeenCalledWith(
      expect.objectContaining({ serial: 'MATERIAL-001', vendor: 'Dell', model: 'PowerEdge R750', assetMaterialId: 'dell-r750', uStart: 1, uEnd: 2 }),
      true,
    ),
  );
});

it('confirms a versioned device deletion and refreshes the inventory', async () => {
  const onClose = jest.fn();
  const onSaved = jest.fn(async () => {});
  render(
    <DeviceEditor
      editor={{ mode: 'view', device: { ...blankDevice, id: 'device', version: 7, serial: 'DELETE-7', disks: [] } }}
      devices={[]}
      catalog={catalog}
      onClose={onClose}
      onSaved={onSaved}
      canDelete
    />,
  );
  fireEvent.click(screen.getByRole('button', { name: '删除设备' }));
  expect(api).not.toHaveBeenCalledWith('delete', 'POST', expect.anything());
  fireEvent.click(await screen.findByRole('button', { name: '确认删除' }));
  await waitFor(() => expect(api).toHaveBeenCalledWith('delete', 'POST', [{ id: 'device', version: 7 }]));
  expect(onClose).toHaveBeenCalledTimes(1);
  expect(onSaved).toHaveBeenCalledTimes(1);
});

it('saves an imported device without changing its recorded U height to match artwork', async () => {
  const device = {
    ...blankDevice,
    id: 'imported',
    serial: 'IMPORTED-2U',
    room: '北院7号楼11F',
    rack: '5号柜',
    rackId: 'rack',
    vendor: 'Dell',
    model: 'R650',
    uStart: 9,
    uEnd: 10,
  };
  render(<DeviceEditor editor={{ mode: 'edit', device }} devices={[device]} catalog={catalog} onClose={jest.fn()} onSaved={async () => {}} />);
  const dialog = screen.getByRole('dialog');
  expect(within(dialog).getByLabelText('序列号')).toHaveValue(device.serial);
  fireEvent.change(within(dialog).getByLabelText('备注'), { target: { value: '已核对原 U 位' } });
  fireEvent.click(within(dialog).getByRole('button', { name: '保存设备' }));
  await waitFor(() => expect(saveAsset).toHaveBeenCalledWith(expect.objectContaining({ uStart: 9, uEnd: 10, note: '已核对原 U 位' }), false));
});
it('keeps the device open and shows a stale-version rejection', async () => {
  const onClose = jest.fn();
  render(
    <DeviceEditor
      editor={{ mode: 'view', device: { ...blankDevice, id: 'device', version: 1, disks: [] } }}
      devices={[]}
      catalog={catalog}
      onClose={onClose}
      onSaved={async () => {}}
      canDelete
    />,
  );
  fireEvent.click(screen.getByRole('button', { name: '删除设备' }));
  api.mockRejectedValueOnce(new Error('设备已修改，请刷新'));
  fireEvent.click(await screen.findByRole('button', { name: '确认删除' }));
  await screen.findByText('设备已修改，请刷新');
  expect(onClose).not.toHaveBeenCalled();
});
it('disables deletion for users without the delete grant', () => {
  render(
    <DeviceEditor
      editor={{ mode: 'view', device: { ...blankDevice, id: 'device', version: 1, disks: [] } }}
      devices={[]}
      catalog={catalog}
      onClose={jest.fn()}
      onSaved={async () => {}}
      canDelete={false}
    />,
  );
  expect(screen.getByRole('button', { name: '删除设备' })).toBeDisabled();
});

it('opens API assets whose optional disk list is absent', async () => {
  const device = JSON.parse('{"id":"minimal","serial":"MINIMAL-1","version":1,"customer":"API"}');
  render(<DeviceEditor editor={{ mode: 'view', device }} devices={[]} catalog={catalog} onClose={jest.fn()} onSaved={async () => {}} canDelete />);
  const modal = screen.getByRole('dialog');
  await waitFor(() => expect(within(modal).getByLabelText('序列号')).toHaveValue('MINIMAL-1'));
  expect(within(modal).getByText('暂无硬盘信息')).toBeInTheDocument();
  expect(within(modal).getByRole('button', { name: '删除设备' })).toBeEnabled();
});

const hardwareMatch = { dat: {
  status: 'matched', name: 'Monitored server', model: 'ProLiant DL360 Gen9',
  hardware: { cpuModel: 'Xeon', cpuCount: 2, memory: '128 GiB', powerCount: 2, memoryNote: 'DDR4', os: 'Linux' },
} };
function addServer() {
  render(<DeviceEditor editor={{ mode: 'add', device: { ...blankDevice, customer: 'Example' } }} devices={[]} catalog={catalog} onClose={jest.fn()} onSaved={async () => {}} />);
  return within(screen.getByRole('dialog'));
}

it('looks up a trimmed serial and saves the monitored hardware even when save is clicked immediately', async () => {
  jest.mocked(request).mockResolvedValueOnce(hardwareMatch);
  const dialog = addServer();
  fireEvent.change(dialog.getByLabelText('序列号'), { target: { value: ' sn+001 ' } });
  fireEvent.click(dialog.getByRole('button', { name: '保存设备' }));
  await waitFor(() => expect(saveAsset).toHaveBeenCalledWith(expect.objectContaining({
    serial: 'sn+001', ...hardwareMatch.dat.hardware, monitored: true, alertEnabled: false,
  }), true), { timeout: 2500 });
  expect(request).toHaveBeenCalledWith('/api/n9e/collection/hardware-by-serial?serial=SN%2B001', expect.anything());
});

it('preserves manual edits and removes only auto-filled fields on a different serial', async () => {
  jest.mocked(request).mockResolvedValueOnce(hardwareMatch).mockResolvedValueOnce({ dat: { status: 'ambiguous' } });
  const dialog = addServer();
  fireEvent.change(dialog.getByLabelText('系统版本'), { target: { value: 'Manual OS' } });
  fireEvent.change(dialog.getByLabelText('序列号'), { target: { value: 'sn1' } });
  await dialog.findByText(/已匹配监控设备/);
  expect(dialog.getByLabelText('CPU 数量')).toHaveValue('2');
  expect(dialog.getByLabelText('系统版本')).toHaveValue('Manual OS');
  expect(dialog.getAllByRole('radio', { name: '是' })[0]).toBeChecked();
  fireEvent.change(dialog.getByLabelText('内存容量'), { target: { value: 'Manual RAM' } });
  fireEvent.change(dialog.getByLabelText('序列号'), { target: { value: 'sn2' } });
  await dialog.findByText(/多台监控设备/);
  expect(dialog.getByLabelText('CPU 数量')).toHaveValue('');
  expect(dialog.getByLabelText('CPU 型号')).toHaveValue('');
  expect(dialog.getByLabelText('内存容量')).toHaveValue('Manual RAM');
  expect(dialog.getAllByRole('radio', { name: '否' })[0]).toBeChecked();
});

it('ignores a late response for a previous serial', async () => {
  let reply: (result: typeof hardwareMatch) => void;
  jest.mocked(request).mockImplementationOnce(() => new Promise((resolve) => { reply = resolve; })).mockResolvedValueOnce({ dat: { status: 'missing' } });
  const dialog = addServer();
  fireEvent.change(dialog.getByLabelText('序列号'), { target: { value: 'OLD' } });
  await dialog.findByText(/正在按序列号/);
  fireEvent.change(dialog.getByLabelText('序列号'), { target: { value: 'NEW' } });
  reply!(hardwareMatch);
  await dialog.findByText(/未匹配到/);
  expect(dialog.getByLabelText('CPU 型号')).toHaveValue('');
  expect(dialog.getAllByRole('radio', { name: '否' })[0]).toBeChecked();
});
