/** @jest-environment jsdom */
import { canVisit } from '@/routers/permissions';

describe('gateway navigation', () => {
  afterEach(() => {
    document.head.querySelector('meta[name="nightingale-managed-session"]')?.remove();
    jest.resetModules();
  });

  it.each([true, false])('keeps links refreshable without changing permissions (remote = %s)', (remote) => {
    if (remote) {
      const marker = document.createElement('meta');
      marker.name = 'nightingale-managed-session';
      document.head.appendChild(marker);
    }
    const { executionListPath, embeddedDetailPath } = require('./managedSite');
    expect(executionListPath).toBe(remote ? '/event-pipeline-executions' : '/event-pipelines-executions');
    expect(embeddedDetailPath).toBe(remote ? '/embedded-products' : '/embedded-product');
    expect(canVisit(executionListPath, ['/event-pipelines'], true)).toBe(false);
    expect(canVisit(executionListPath, ['/event-pipelines-executions'], true)).toBe(true);
    expect(canVisit(embeddedDetailPath + '/2', [], true)).toBe(false);
    expect(canVisit(embeddedDetailPath + '/2', ['/embedded-products'], true)).toBe(true);
  });
});
