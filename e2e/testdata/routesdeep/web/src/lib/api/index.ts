import ApiClient from './client';

export default class DeepClient extends ApiClient {
  async getRepo(repoId: number) {
    return this._get(`/api/repos/${repoId}`);
  }

  async getCronList(repoId: number) {
    return this._get(`/api/repos/${repoId}/cron`);
  }

  async deleteCron(repoId: number, cronId: number) {
    return this._delete(`/api/repos/${repoId}/cron/${cronId}`);
  }
}
