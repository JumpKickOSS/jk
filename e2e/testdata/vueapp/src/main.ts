import RepoCard from './components/RepoCard.vue';
import { api } from './lib/api';

export const card = RepoCard;
export const first = api.getRepo(1);
