<template>
  <div @click="load">{{ title }} {{ api.getRepo(2) }}</div>
</template>

<script setup lang="ts">
import { computed } from 'vue';
import { api } from '~/lib/api';

const props = defineProps<{ id: number }>();
const title = computed(() => api.getRepo(props.id));
function load(): void {
  api.getRepo(props.id);
}
</script>
