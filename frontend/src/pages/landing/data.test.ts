import request from '@/utils/request';
import { getAlertOverview } from './data';

jest.mock('@/utils/request', () => jest.fn());
jest.mock('@/store/common', () => ({ RequestMethod: { Get: 'GET' } }));
const get = request as jest.Mock;
const signal = new AbortController().signal;

afterEach(() => { get.mockReset(); });

it('uses the scoped landing summary for a remote employee, including an actual empty result', async () => {
  const empty = { total: 0, critical: 0, events: [], trend: [] };
  get.mockResolvedValue({ dat: empty });
  await expect(getAlertOverview(7, 1, true, true, signal)).resolves.toEqual(empty);
  expect(get).toHaveBeenCalledTimes(1);
  expect(get).toHaveBeenCalledWith('/api/n9e/landing/alerts', expect.objectContaining({ params: { bgid: 7, hours: 1 } }));
});

it.each([403, 404, 503])('never converts a remote %i into an empty list', async (status) => {
  get.mockRejectedValueOnce({ status }).mockResolvedValue({ dat: { list: [], total: 0 } });
  await expect(getAlertOverview(7, 1, true, true, signal)).rejects.toEqual({ status });
  expect(get).toHaveBeenCalledTimes(1);
});

it('rejects a malformed summary instead of rendering zero alerts', async () => {
  get.mockResolvedValue({ dat: {} });
  await expect(getAlertOverview(undefined, 1, true, true, signal)).rejects.toThrow('Invalid alert summary');
});

it('preserves the LAN grace fallback for a forbidden summary', async () => {
  get.mockRejectedValueOnce({ status: 403 }).mockResolvedValue({ dat: { list: [], total: 0 } });
  await expect(getAlertOverview(7, 1, false, true, signal)).resolves.toMatchObject({ total: 0, trend: null });
  expect(get).toHaveBeenCalledTimes(3);
});
