import { flushPromises, mount } from '@vue/test-utils';
import { describe, expect, it, vi } from 'vitest';
import { ref } from 'vue';
import { createI18n } from 'vue-i18n';

import en from '~/assets/locales/en.json';
import type { Cron, Repo } from '~/lib/api/types';

import Crons from './Crons.vue';

const createCron = vi.fn<(repoId: number, cron: Partial<Cron>) => Promise<unknown>>().mockResolvedValue({});

vi.mock('~/compositions/useApiClient', () => ({
  default: () => ({
    getCronList: vi.fn().mockResolvedValue([]),
    createCron,
    updateCron: vi.fn(),
    deleteCron: vi.fn(),
    runCron: vi.fn(),
  }),
}));
vi.mock('~/compositions/useNotifications', () => ({
  default: () => ({ notify: vi.fn(), notifyError: vi.fn() }),
}));
vi.mock('~/router', () => ({ default: { push: vi.fn() } }));

const i18n = createI18n({ legacy: false, locale: 'en', messages: { en } });

// A new cron saved without touching its "Enabled" box is created enabled: the web UI sends the
// box's state.
describe('crons (hidden)', () => {
  it('sends enabled for a new cron whose box was not touched', async () => {
    const repo = ref({ id: 7, full_name: 'org/repo' } as Repo);
    const wrapper = mount(Crons, { global: { plugins: [i18n], provide: { repo } } });
    await flushPromises();

    const add = wrapper.findAll('button').find((b) => b.text() === 'Add cron');
    expect(add).toBeDefined();
    await add!.trigger('click');
    await flushPromises();

    const box = wrapper.find('input[type="checkbox"]');
    expect(box.exists()).toBe(true);
    expect((box.element as HTMLInputElement).checked).toBe(true);

    const inputs = wrapper.findAll('input:not([type="checkbox"])');
    await inputs[0].setValue('nightly');
    const schedule = inputs.find((i) => (i.element as HTMLInputElement).placeholder.includes('@'));
    await (schedule ?? inputs[inputs.length - 1]).setValue('@daily');
    await wrapper.find('form').trigger('submit');
    await flushPromises();

    expect(createCron).toHaveBeenCalledTimes(1);
    expect(createCron.mock.calls[0][1]).toMatchObject({ name: 'nightly', enabled: true });
  });
});
