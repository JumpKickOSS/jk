export class ApiClient {
  getRepo(id: number): string {
    return `repo ${id}`;
  }
}

export const api = new ApiClient();
