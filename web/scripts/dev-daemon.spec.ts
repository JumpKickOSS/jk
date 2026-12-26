import { expect, it } from 'vitest';
import { originFor } from './dev-daemon';

it('passes the page of this server on as jkd’s own, and no other', () => {
  expect(originFor('http://localhost:5173', 'localhost:5173')).toBe('http://127.0.0.1:8945');
  expect(originFor('https://evil.example', 'localhost:5173')).toBe('https://evil.example');
  expect(originFor('null', 'localhost:5173')).toBe('null');
  expect(originFor(undefined, 'localhost:5173')).toBeUndefined();
});
