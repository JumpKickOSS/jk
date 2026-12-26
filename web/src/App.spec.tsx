import { memoryHistory } from '@solidjs/router';
import { fireEvent, render, screen } from '@solidjs/testing-library';
import { expect, it } from 'vitest';
import { createApp } from './App';

it('shows the page for any route, its explanation folded', async () => {
  const App = createApp(memoryHistory('/project/x'));
  render(() => <App />);
  expect(await screen.findByRole('heading', { name: 'JumpKick' })).toBeVisible();
  expect(screen.queryByText(/not finished/)).toBeNull();
  fireEvent.click(screen.getByRole('button', { name: 'What is this page?' }));
  expect(await screen.findByText(/not finished/)).toBeVisible();
});
