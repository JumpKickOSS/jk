import { Collapsible } from '@kobalte/core/collapsible';

/** Stands where the screens will: enough to show that the build, the embedding and the tests work. */
export default function Home() {
  return (
    <main class="mx-auto max-w-xl p-8 font-mono">
      <h1 class="text-2xl font-bold">JumpKick</h1>
      <Collapsible class="mt-4">
        <Collapsible.Trigger class="cursor-pointer underline">What is this page?</Collapsible.Trigger>
        <Collapsible.Content>
          The new dashboard, not finished. The one in use is at <a class="underline" href="/">/</a>.
        </Collapsible.Content>
      </Collapsible>
    </main>
  );
}
