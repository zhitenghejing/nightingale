/** @jest-environment jsdom */
import React from 'react';
import { render, screen, fireEvent } from '@testing-library/react';
import { Form } from 'antd';
import FormCpt from './index';
import { putItem } from '../../../services';
jest.mock('react-i18next', () => ({ useTranslation: () => ({ t: (key) => key }) }));
jest.mock('../../../services', () => ({ putItem: jest.fn() }));
jest.mock('./ContentItem', () => ({ __esModule: true, default: ({ readOnly }) => <span>{readOnly ? 'locked editor' : 'editable editor'}</span> }));
jest.mock('./ContentKeyFormModal', () => ({ __esModule: true, default: jest.fn() }));
jest.mock('./PreviewModal', () => ({ __esModule: true, default: ({ visible }) => (visible ? <span>preview open</span> : null) }));
function Fixture({ readOnly }) {
  const [form] = Form.useForm();
  React.useEffect(() => {
    form.setFieldsValue({ content: [{ key: 'text', value: 'hello' }] });
  }, []);
  return <FormCpt form={form} readOnly={readOnly} item={{ id: 1 } as any} contentRef={{ current: [] }} onSave={jest.fn()} />;
}
test('read-only template blocks save and content additions while preserving preview', () => {
  render(<Fixture readOnly />);
  expect((screen.getByRole('button', { name: 'common:btn.save' }) as HTMLButtonElement).disabled).toBe(true);
  expect(screen.getByText('locked editor')).toBeTruthy();
  expect(screen.queryByText('content.add_title')).toBeNull();
  fireEvent.click(screen.getByRole('button', { name: 'common:btn.save' }));
  expect(putItem).not.toHaveBeenCalled();
  fireEvent.click(screen.getByRole('button', { name: 'content.preview' }));
  expect(screen.getByText('preview open')).toBeTruthy();
});
test('authorized editor can save and add content', () => {
  render(<Fixture readOnly={false} />);
  expect((screen.getByRole('button', { name: 'common:btn.save' }) as HTMLButtonElement).disabled).toBe(false);
  expect(screen.getByText('editable editor')).toBeTruthy();
  expect(screen.getByText('content.add_title')).toBeTruthy();
});
