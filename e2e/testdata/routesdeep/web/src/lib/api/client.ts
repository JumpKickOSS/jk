export default class ApiClient {
  server: string;

  constructor(server: string) {
    this.server = server;
  }

  private async _request(method: string, path: string, data?: unknown): Promise<unknown> {
    const res = await fetch(`${this.server}${path}`, { method, body: data === undefined ? undefined : JSON.stringify(data) });
    return res.json();
  }

  async _get(path: string) {
    return this._request('GET', path);
  }

  async _delete(path: string) {
    return this._request('DELETE', path);
  }
}
