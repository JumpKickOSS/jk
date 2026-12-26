import { useParams, useSearchParams } from '@solidjs/router';
import { Show } from 'solid-js';
import { positive } from '../core/routes';
import { Unfinished } from './Unfinished';

/** A project's newest run, or the one its address names. */
export default function Project() {
  const params = useParams<{ id: string; build?: string }>();
  const [query] = useSearchParams<{ dir?: string }>();
  return (
    <Unfinished title="Project">
      <p>Project {params.id}</p>
      <Show when={positive(params.build)}>{(build) => <p>Run #{build()}</p>}</Show>
      <Show when={query.dir}>{(dir) => <p>Checkout {dir()}</p>}</Show>
    </Unfinished>
  );
}
