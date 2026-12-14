import { flushPromises, mount } from '@vue/test-utils';
import { describe, expect, it, vi } from 'vitest';
import { createI18n } from 'vue-i18n';

import en from '~/assets/locales/en.json';
import type { Forge, User } from '~/lib/api/types';

import AdminUsers from './admin/AdminUsers.vue';
import Login from './Login.vue';

// A forge with a name and one without, as the forge list returns them.
const forges = [
  { id: 1, type: 'github', url: 'https://github.com', name: 'Acme GitHub' },
  { id: 2, type: 'gitea', url: 'https://gitea.example.com' },
] as unknown as Forge[];

vi.mock('~/compositions/useApiClient', () => ({
  default: () => ({
    getForges: vi.fn().mockResolvedValue(forges),
    getUsers: vi.fn().mockResolvedValue([
      { id: 1, login: 'ada', forge_id: 1, admin: false },
      { id: 2, login: 'bob', forge_id: 2, admin: false },
    ] as unknown as User[]),
    createUser: vi.fn(),
    updateUser: vi.fn(),
    deleteUser: vi.fn(),
  }),
}));
vi.mock('~/compositions/useAuthentication', () => ({
  default: () => ({ authenticate: vi.fn(), isAuthenticated: false, user: null }),
}));
vi.mock('~/compositions/useNotifications', () => ({
  default: () => ({ notify: vi.fn(), notifyError: vi.fn() }),
}));
vi.mock('vue-router', () => ({
  useRoute: () => ({ query: {}, params: {} }),
  useRouter: () => ({ push: vi.fn(), replace: vi.fn() }),
}));

const i18n = createI18n({ legacy: false, locale: 'en', messages: { en } });

describe('forge display name (hidden)', () => {
  it('the login page shows a forge by its name, else by its host', async () => {
    const wrapper = mount(Login, { global: { plugins: [i18n] } });
    await flushPromises();
    const buttons = wrapper.findAll('button').map((b) => b.text().trim());
    expect(buttons).toContain('Acme GitHub');
    expect(buttons).toContain('gitea.example.com');
    expect(buttons).not.toContain('github.com');
  });

  it('the admin user list shows a user forge by its name, else by its host', async () => {
    const wrapper = mount(AdminUsers, { global: { plugins: [i18n] } });
    await flushPromises();
    const rowText = (login: string) => {
      const span = wrapper.findAll('span').find((s) => s.text() === login);
      expect(span, `row of ${login}`).toBeDefined();
      return span!.element.parentElement!.textContent ?? '';
    };
    expect(rowText('ada')).toContain('Acme GitHub');
    expect(rowText('bob')).toContain('gitea.example.com');
  });
});
