import { useCanOperate } from '@/components/AuthorizationWrapper';
import React, { useEffect, useState } from 'react';
import { Button, Form, Input, Space, Typography } from 'antd';
import type { FormInstance, InputProps } from 'antd';
import { collectionRequest, Probe } from '@/services/collection';
import { RequestMethod } from '@/store/common';

export default function SSHHostKeyField({ deviceForm, ...input }: InputProps & { deviceForm: FormInstance }) {
  const can = useCanOperate();
  const address = Form.useWatch('address', deviceForm);
  const port = Form.useWatch('port', deviceForm);
  const group = Form.useWatch('group_id', deviceForm);
  const collector = Form.useWatch('collector_id', deviceForm);
  const template = Form.useWatch('template_version_id', deviceForm);
  const endpoint = JSON.stringify([address, port, group, collector, template]);
  const [lookup, setLookup] = useState<{ endpoint: string; probe?: Probe; message?: string }>();
  const current = lookup?.endpoint === endpoint ? lookup : undefined;
  const probe = current?.probe;
  const waiting = !!current && !current.message && !probe?.result;
  const fingerprint = probe?.result === 'passed' ? probe.fingerprint : undefined;

  useEffect(() => {
    if (!probe || probe.result) return;
    let active = true;
    let timer: number;
    async function poll() {
      try {
        const status: Probe = await collectionRequest(`probes/${probe!.id}`);
        if (!active) return;
        if (!status.result && Date.now() / 1000 > status.deadline + 5) {
          setLookup({ endpoint, message: '指纹获取超时，请确认采集器在线并可访问该设备。' });
        } else if (status.result) {
          setLookup({ endpoint, probe: status });
        } else {
          timer = window.setTimeout(poll, 1500);
        }
      } catch (error) {
        if (active) setLookup({ endpoint, message: error instanceof Error ? error.message : '获取指纹失败，请重试。' });
      }
    }
    timer = window.setTimeout(poll, 1000);
    return () => {
      active = false;
      window.clearTimeout(timer);
    };
  }, [endpoint, probe?.id, probe?.result]);

  async function discover() {
    setLookup({ endpoint });
    try {
      const result: Probe = await collectionRequest('probes/ssh-host-key', RequestMethod.Post, {
        address: String(address).trim(),
        port,
        group_id: group,
        collector_id: collector,
        template_version_id: template,
      });
      setLookup((previous) => (previous?.endpoint === endpoint ? { endpoint, probe: result } : previous));
    } catch (error) {
      setLookup((previous) => (previous?.endpoint === endpoint ? { endpoint, message: error instanceof Error ? error.message : '获取指纹失败，请重试。' } : previous));
    }
  }

  return (
    <>
      <Input
        {...input}
        addonAfter={
          can('/collection/probe') ? (
            <Button type='link' size='small' loading={waiting} disabled={input.disabled || !address || !port || !group || !collector || !template} onClick={discover}>
              获取指纹
            </Button>
          ) : null
        }
      />
      {fingerprint && (
        <Space wrap style={{ maxWidth: '100%' }}>
          <Typography.Text code style={{ overflowWrap: 'anywhere' }}>
            {fingerprint}
          </Typography.Text>
          <Button
            size='small'
            disabled={input.disabled}
            onClick={() => {
              deviceForm.setFields([{ name: ['parameters', 'host_key'], value: fingerprint, errors: [] }]);
              setLookup(undefined);
            }}
          >
            接受
          </Button>
          <Typography.Text type='secondary'>请核对目标主机的指纹后接受。</Typography.Text>
        </Space>
      )}
      {(current?.message || (probe?.result && !fingerprint)) && (
        <Typography.Text type='danger'>{current?.message || '未能获取 SSH 指纹，请检查设备地址、端口和采集器连通性。'}</Typography.Text>
      )}
    </>
  );
}
