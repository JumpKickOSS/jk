import { flushPromises, mount } from '@vue/test-utils';
import { describe, expect, it, vi } from 'vitest';
import { createI18n } from 'vue-i18n';

import en from '~/assets/locales/en.json';
import type { Forge, User } from '~/lib/api/types';

import AdminUsers from './AdminUsers.vue';

// The task's badges, read as text (the upstream commit's test also pins their hover texts, which
// the prompt leaves open).
const forges: Forge[] = [{ id: 1, type: 'github', url: 'https://github.com' }];
const users = [
  { id: 1, login: 'db-admin', forge_id: 1, admin: true, admin_env: false },
  { id: 2, login: 'env-admin', forge_id: 1, admin: true, admin_env: true },
  { id: 3, login: 'revoked', forge_id: 1, admin: false, admin_env: true, admin_revoked: true },
  { id: 4, login: 'user', forge_id: 1, admin: false, admin_env: false },
  { id: 5, login: 'not-signed-in', forge_id: 1, admin: false, admin_env: true },
] as unknown as User[];

vi.mock('~/compositions/useApiClient', () => ({
  default: () => ({
    getForges: vi.fn().mockResolvedValue(forges),
    getUsers: vi.fn().mockResolvedValue(users),
    createUser: vi.fn(),
    updateUser: vi.fn(),
    deleteUser: vi.fn(),
  }),
}));

vi.mock('~/compositions/useNotifications', () => ({
  default: () => ({ notify: vi.fn(), notifyError: vi.fn() }),
}));

const i18n = createI18n({ legacy: false, locale: 'en', messages: { en } });

describe('adminUsers badges (hidden)', () => {
  it('shows where the admin of a user comes from, one badge each', async () => {
    const wrapper = mount(AdminUsers, { global: { plugins: [i18n] } });
    await flushPromises();

    const rowText = (login: string) => {
      const span = wrapper.findAll('span').find((s) => s.text() === login);
      expect(span, `row of ${login}`).toBeDefined();
      return (span!.element.parentElement!.textContent ?? '').replace(/\s+/g, ' ');
    };
    const count = (text: string, word: string) => text.split(word).length - 1;

    const revoked = rowText('revoked');
    expect(revoked).toContain('Admin temporarily revoked');
    expect(revoked).not.toContain('Admin (env)');
    expect(count(revoked, 'Admin')).toBe(1);

    for (const login of ['env-admin', 'not-signed-in']) {
      const text = rowText(login);
      expect(text).toContain('Admin (env)');
      expect(text).not.toContain('revoked');
      expect(count(text, 'Admin')).toBe(1);
    }

    const db = rowText('db-admin');
    expect(count(db, 'Admin')).toBe(1);
    expect(db).not.toContain('(env)');

    expect(rowText('user')).not.toContain('Admin');
  });
});
