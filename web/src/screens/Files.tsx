import { useParams, useSearchParams } from '@solidjs/router';
import { Show } from 'solid-js';
import { filePlace, placeLabel, type Query } from '../core/routes';
import { Unfinished } from './Unfinished';

/** A project's files, and the place in one of them that its address names. */
export default function Files() {
  const params = useParams<{ id: string; path?: string }>();
  const [query] = useSearchParams<Query>();
  const place = () => filePlace(params.path, query);
  return (
    <Unfinished title="Files">
      <p>Project {params.id}</p>
      <Show when={place().path}>
        <p>{placeLabel(place())}</p>
      </Show>
      <Show when={place().note}>{(note) => <p class="whitespace-pre-wrap text-error">{note()}</p>}</Show>
    </Unfinished>
  );
}
