/** @jest-environment jsdom */
import React from 'react';
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { CommonStateContext } from '@/App';
import { Form, Input } from 'antd';
import { collectionRequest } from '@/services/collection';
import { RequestMethod } from '@/store/common';
import TemplateFields from './TemplateFields';
import { activeFields, connectionFields } from '@/pages/builtInComponents/catalog';
jest.mock('@/App', () => ({
  CommonStateContext: require('react').createContext({ perms: ['/collection/probe'] }),
}));

jest.mock('@/services/collection', () => ({ collectionRequest: jest.fn() }));

function FormFixture({ adapter }: { adapter: 'mysql' | 'redfish' | 'ssh' }) {
  const [form] = Form.useForm();
  return (
    <Form form={form} initialValues={{ parameters: { tls: 'verify' } }}>
      <TemplateFields form={form} adapter={adapter} fields={connectionFields(adapter)} credentials={[]} group={1} />
      <button type='button' onClick={() => form.setFieldsValue({ parameters: { tls: 'ca' } })}>
        指定 CA
      </button>
      <button type='button' onClick={() => form.setFieldsValue({ parameters: { tls: 'verify' } })}>
        默认校验
      </button>
    </Form>
  );
}

test('database controls are generated from the template, including username and a masked password', () => {
  render(<FormFixture adapter='mysql' />);
  expect(screen.getByLabelText('监控账号')).toBeTruthy();
  expect(screen.getByLabelText('监控密码').getAttribute('type')).toBe('password');
  expect(screen.queryByLabelText('团体字')).toBeNull();
});
test('conditional hardware fields appear only for their selected TLS mode', async () => {
  render(<FormFixture adapter='redfish' />);
  expect(screen.queryByLabelText('CA 文件路径')).toBeNull();
  fireEvent.click(screen.getByRole('button', { name: '指定 CA' }));
  await waitFor(() => expect(screen.getByLabelText('CA 文件路径')).toBeTruthy());
  fireEvent.click(screen.getByRole('button', { name: '默认校验' }));
  await waitFor(() => expect(screen.queryByLabelText('CA 文件路径')).toBeNull());
  expect(activeFields(connectionFields('redfish'), { tls: 'verify', ca_file: 'stale-path' }).some((f) => f.key === 'ca_file')).toBe(false);
});

test('SSH fingerprint discovery fills the field only after acceptance', async () => {
  const fingerprint = 'SHA256:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA';
  jest.mocked(collectionRequest).mockResolvedValueOnce({ id: 'probe', result: 'passed', fingerprint });
  function SSHFixture() {
    const [form] = Form.useForm();
    return (
      <Form form={form} initialValues={{ address: '192.0.2.22', port: 22, group_id: 1, collector_id: 'ssh', template_version_id: 'v1' }}>
        {['address', 'group_id', 'collector_id', 'template_version_id'].map((name) => (
          <Form.Item key={name} name={name} hidden>
            <Input />
          </Form.Item>
        ))}
        <TemplateFields form={form} adapter='ssh' fields={connectionFields('ssh')} credentials={[]} group={1} />
      </Form>
    );
  }
  render(<SSHFixture />);
  const input = screen.getByLabelText('SSH 主机指纹') as HTMLInputElement;
  fireEvent.click(screen.getByRole('button', { name: '获取指纹' }));
  expect(collectionRequest).toHaveBeenCalledWith('probes/ssh-host-key', RequestMethod.Post, {
    address: '192.0.2.22',
    port: 22,
    group_id: 1,
    collector_id: 'ssh',
    template_version_id: 'v1',
  });
  await screen.findByText(fingerprint);
  expect(input.value).toBe('');
  fireEvent.click(screen.getByRole('button', { name: /^接\s*受$/ }));
  expect(input.value).toBe(fingerprint);
});

test('collection editing alone does not grant a network probe', () => {
  render(
    <CommonStateContext.Provider value={{ perms: ['/collection/write'] } as any}>
      <FormFixture adapter='ssh' />
    </CommonStateContext.Provider>,
  );
  expect(screen.queryByRole('button', { name: '获取指纹' })).toBeNull();
  expect(screen.getByLabelText('SSH 主机指纹')).toBeTruthy();
});
