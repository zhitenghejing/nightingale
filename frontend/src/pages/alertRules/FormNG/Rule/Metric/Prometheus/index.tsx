import React, { useContext, useRef, useState } from 'react';
import { Alert, Form, Space, Tooltip, Radio, Row, Col, Button } from 'antd';
import { QuestionCircleOutlined, PlusOutlined } from '@ant-design/icons';
import { Trans, useTranslation } from 'react-i18next';
import _ from 'lodash';
import { useRequest } from 'ahooks';

import PromQLInputNG from '@/components/PromQLInputNG';
import { getAlertTemplates } from '@/pages/builtInComponents/catalog';
import Inhibit from '@/pages/alertRules/Form/components/Inhibit';
import { FormStateContext } from '@/pages/alertRules/FormNG';
import RadioCard from '@/pages/alertRules/FormNG/components/RadioCard';
import FormItemLabel from '@/pages/alertRules/FormNG/components/FormItemLabel';

import { IS_PLUS } from '@/utils/constant';
import { AiButton } from '@/components/AiChatNG/FlashAiButton';
import { buildPageFrom, getExplorerPrompts } from '@/components/AiChatNG/recommend';

import SimpleQuery from './SimpleQuery';
import { prepareTemplates } from './ruleTemplates';
import GraphPreview from './GraphPreview';
import PrometheusV2 from './PrometheusV2';
import VariablesConfig from './VariablesConfig';
import ChildVariablesConfigs from './VariablesConfig/ChildVariablesConfigs';
import AdvancedSettings from './components/AdvancedSettings';
import './style.less';

export default function index(props: { datasourceCate: string; datasourceValue: number }) {
  const { datasourceValue } = props;
  const { t } = useTranslation('alertRules');
  const { i18n } = useTranslation();
  const { disabled, updateAllowedLeave } = useContext(FormStateContext);
  const form = Form.useFormInstance();
  const ruleConfigVersion = Form.useWatch(['rule_config', 'version']);
  const catalog = useRequest(async () => prepareTemplates(await getAlertTemplates()), { ready: ruleConfigVersion !== 'v2' });
  const [templateRevisions, setTemplateRevisions] = useState<Record<number, number>>({});

  function onTemplateApplied(key: number) {
    // 只重建被替换的编辑器，避免 Monaco 在外部写入时恢复失效的光标位置。
    setTemplateRevisions((prev) => ({ ...prev, [key]: (prev[key] || 0) + 1 }));
    updateAllowedLeave();
  }

  // Prometheus v1/v2 版本切换草稿
  const versionDraftRef = useRef<{
    v1?: any[]; // queries (v1 格式：prom_ql, severity, var_config 等)
    v2?: { queries: any[]; triggers: any[] }; // queries + triggers (v2 格式)
  }>({});

  return (
    <>
      {IS_PLUS && (
        <Form.Item
          label={
            <Space>
              {t('ruleConfigPromVersion')}
              <Tooltip
                title={
                  <Trans
                    ns='alertRules'
                    i18nKey='ruleConfigPromVersion_tip'
                    components={{
                      br: <br />,
                    }}
                  />
                }
              >
                <QuestionCircleOutlined />
              </Tooltip>
            </Space>
          }
          name={['rule_config', 'version']}
          initialValue='v1'
        >
          <Radio.Group
            disabled={disabled}
            className='!grid grid-cols-1 md:grid-cols-2 gap-3 w-full'
            onChange={(e) => {
              const targetVersion = e.target.value;
              if (ruleConfigVersion === targetVersion) return;

              const rule_config = form.getFieldValue('rule_config');

              // 保存当前版本草稿
              if (ruleConfigVersion === 'v1') {
                versionDraftRef.current.v1 = _.cloneDeep(rule_config.queries);
              } else if (ruleConfigVersion === 'v2') {
                versionDraftRef.current.v2 = {
                  queries: _.cloneDeep(rule_config.queries),
                  triggers: _.cloneDeep(rule_config.triggers),
                };
              }

              // 构建目标版本的值
              const newRuleConfig = { ...rule_config };

              if (targetVersion === 'v2') {
                if (versionDraftRef.current.v2) {
                  newRuleConfig.queries = versionDraftRef.current.v2.queries;
                  newRuleConfig.triggers = versionDraftRef.current.v2.triggers;
                } else {
                  newRuleConfig.queries = [
                    {
                      ref: 'A',
                      query: '',
                    },
                  ];
                  newRuleConfig.triggers = [
                    {
                      mode: 0,
                      expressions: [
                        {
                          ref: 'A',
                          comparisonOperator: '>',
                          value: 0,
                          logicalOperator: '&&',
                        },
                      ],
                      severity: 2,
                    },
                  ];
                }
              } else {
                // targetVersion === 'v1'
                if (versionDraftRef.current.v1) {
                  newRuleConfig.queries = versionDraftRef.current.v1;
                } else {
                  newRuleConfig.queries = [
                    {
                      prom_ql: '',
                      severity: 2,
                    },
                  ];
                }
                newRuleConfig.triggers = undefined;
              }

              form.setFieldsValue({ rule_config: newRuleConfig });
            }}
          >
            <RadioCard value='v1' disabled={disabled} label={t('ruleConfigPromVersion_v1')} description={t('ruleConfigPromVersion_v1_description')} />
            <RadioCard value='v2' disabled={disabled} label={t('ruleConfigPromVersion_v2')} description={t('ruleConfigPromVersion_v2_description')} />
          </Radio.Group>
        </Form.Item>
      )}
      {ruleConfigVersion === 'v2' ? (
        <PrometheusV2 {...props} />
      ) : (
        <Form.List name={['rule_config', 'queries']}>
          {(fields, { add, remove }) => (
            <div>
              {catalog.error && (
                <Alert
                  type='warning'
                  message='加载采集模板失败，可在高级设置中手写 PromQL。'
                  action={
                    <Button size='small' onClick={catalog.refresh}>
                      重试
                    </Button>
                  }
                />
              )}
              {!catalog.error && !catalog.loading && !catalog.data?.length && <Alert type='info' message='暂无可用模板，可在高级设置中手写 PromQL。' />}
              {fields.length > 1 && (
                <FormItemLabel>
                  <Space>
                    <span>{t('form_ng.queries_and_threshold')}</span>
                    <Inhibit triggersKey='queries' />
                  </Space>
                </FormItemLabel>
              )}
              <div>
                {fields.map((field) => (
                  <div key={field.key} className='metric-query-card'>
                    {fields.length > 1 && (
                      <div className='flex items-center justify-between mb-2'>
                        <b>查询 {field.name + 1}</b>
                        {!disabled && (
                          <Button type='link' danger size='small' onClick={() => remove(field.name)}>
                            移除查询
                          </Button>
                        )}
                      </div>
                    )}
                    <SimpleQuery field={field} disabled={disabled} multiple={fields.length > 1} templates={catalog.data || []} onChanged={() => onTemplateApplied(field.key)}>
                      <VariablesConfig prefixName={['rule_config', 'queries']} field={field} />
                      <Row gutter={8} wrap={false}>
                        <Col flex='auto' className='min-w-0'>
                          <Form.Item
                            {...field}
                            name={[field.name, 'prom_ql']}
                            validateTrigger={['onBlur']}
                            trigger='onChange'
                            rules={[{ required: true, whitespace: true, message: t('promQLInput:required') }]}
                          >
                            <PromQLInputNG
                              key={templateRevisions[field.key] || 0}
                              readOnly={disabled}
                              datasourceValue={datasourceValue}
                              showBuiltinMetrics
                              durationVariablesCompletion={false}
                            />
                          </Form.Item>
                        </Col>
                        <Col flex='none'>
                          <AiButton
                            queryPageFrom={buildPageFrom({
                              param: {
                                datasource_type: 'prometheus',
                                datasource_id: datasourceValue,
                              },
                            })}
                            queryAction={{
                              key: 'query_generator',
                              param: {
                                datasource_type: 'prometheus',
                                datasource_id: datasourceValue,
                              },
                            }}
                            promptList={getExplorerPrompts(i18n.language)}
                            onExecuteQueryForQueryContent={(promql) => {
                              const ruleConfig = form.getFieldValue('rule_config') || {};
                              const queries = [...(ruleConfig.queries || [])];
                              const queryFieldName = ruleConfigVersion === 'v2' ? 'query' : 'prom_ql';

                              if (!queries[field.name]) {
                                return;
                              }

                              queries[field.name] = {
                                ...queries[field.name],
                                [queryFieldName]: promql,
                              };

                              form.setFieldsValue({
                                rule_config: {
                                  ...ruleConfig,
                                  queries,
                                },
                              });
                              onTemplateApplied(field.key);
                            }}
                          />
                        </Col>
                      </Row>
                      <ChildVariablesConfigs
                        topPrefixName={['rule_config', 'queries']}
                        topField={field}
                        prefixName={['rule_config', 'queries', field.name, 'var_config', 'child_var_configs']}
                        level={1}
                      />
                      {IS_PLUS && <AdvancedSettings field={field} />}
                      <div className='mt-4'>
                        <GraphPreview form={form} fieldName={field.name} />
                      </div>
                    </SimpleQuery>
                  </div>
                ))}
              </div>
              <Button
                className='w-full'
                type='dashed'
                onClick={() =>
                  add({
                    prom_ql: '',
                    severity: 2,
                  })
                }
                icon={<PlusOutlined />}
              >
                添加查询与阈值
              </Button>
            </div>
          )}
        </Form.List>
      )}
    </>
  );
}
