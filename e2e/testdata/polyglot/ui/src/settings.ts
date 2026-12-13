// The UI's settings, from the environment.
export interface Settings {
  apiUrl: string;
  timeoutMs: number;
}

export function settings(env: NodeJS.ProcessEnv = process.env): Settings {
  const timeoutMs = Number(env.INV_REQUEST_TIMEOUT_MS ?? "3000");
  if (!Number.isInteger(timeoutMs)) {
    throw new Error(`INV_REQUEST_TIMEOUT_MS: ${timeoutMs} is not a number`);
  }
  return { apiUrl: env.INV_API_URL ?? "http://localhost:8090", timeoutMs };
}
