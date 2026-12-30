<script setup lang="ts">
withDefaults(defineProps<{ name: string; size?: number }>(), { size: 16 })

const paths: Record<string, string[]> = {
  github: ['M8 0C3.58 0 0 3.58 0 8c0 3.54 2.29 6.53 5.47 7.59.4.07.55-.17.55-.38 0-.19-.01-.82-.01-1.49-2.01.37-2.53-.49-2.69-.94-.09-.23-.48-.94-.82-1.13-.28-.15-.68-.52-.01-.53.63-.01 1.08.58 1.23.82.72 1.21 1.87.87 2.33.66.07-.52.28-.87.51-1.07-1.78-.2-3.64-.89-3.64-3.95 0-.87.31-1.59.82-2.15-.08-.2-.36-1.02.08-2.12 0 0 .67-.21 2.2.82a7.65 7.65 0 0 1 2-.27c.68 0 1.36.09 2 .27 1.53-1.04 2.2-.82 2.2-.82.44 1.1.16 1.92.08 2.12.51.56.82 1.27.82 2.15 0 3.07-1.87 3.75-3.65 3.95.29.25.54.73.54 1.48 0 1.07-.01 1.93-.01 2.2 0 .21.15.46.55.38A8.013 8.013 0 0 0 16 8c0-4.42-3.58-8-8-8z'],
  grid: ['M3 3h7v7H3z M14 3h7v7h-7z M3 14h7v7H3z M14 14h7v7h-7z'],
  folder: ['M3 7V5a2 2 0 0 1 2-2h5l2 3h7a2 2 0 0 1 2 2v11a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V7Z'],
  copy: ['M9 9h12v12H9z M15 9V3H3v12h6'],
  plus: ['M12 5v14 M5 12h14'],
  settings: ['m9 3-1 3-3 1-2 3 2 2-1 3 2 3 3-1 3 2 3-2 3 1 2-3-1-3 2-2-2-3-3-1-1-3H9Z', 'M15 12a3 3 0 1 1-6 0 3 3 0 0 1 6 0Z'],
  search: ['M16 10a6 6 0 1 1-12 0 6 6 0 0 1 12 0Z M15 15l6 6'],
  upload: ['M12 16V3 M7 8l5-5 5 5 M4 15v5a1 1 0 0 0 1 1h14a1 1 0 0 0 1-1v-5'],
  'chevron-down': ['m6 9 6 6 6-6'],
  'more-vertical': ['M13 5a1 1 0 1 1-2 0 1 1 0 0 1 2 0Z M13 12a1 1 0 1 1-2 0 1 1 0 0 1 2 0Z M13 19a1 1 0 1 1-2 0 1 1 0 0 1 2 0Z'],
  'external-link': ['M14 3h7v7 M21 3 10 14 M10 3H5a2 2 0 0 0-2 2v14a2 2 0 0 0 2 2h14a2 2 0 0 0 2-2v-5'],
  play: ['m7 4 14 8-14 8V4Z'],
  square: ['M5 5h14v14H5z'],
  refresh: ['M20 7v5h-5 M4 17v-5h5 M6 7a7 7 0 0 1 12-1l2 3 M4 15l2 3a7 7 0 0 0 12-1'],
  log: ['M5 3h14v18H5z M9 7h6 M9 11h6 M9 15h4'],
  trash: ['M3 6h18 M9 6V3h6v3 M5 6l1 15h12l1-15 M10 10v7 M14 10v7'],
  edit: ['m15 4 5 5 M4 20l5-1L21 7a2 2 0 0 0-4-4L5 15l-1 5Z'],
  palette: ['M12 3a9 9 0 0 0 0 18h1a2 2 0 0 0 2-2c0-1-1-1-1-2a2 2 0 0 1 2-2h2a3 3 0 0 0 3-3 9 9 0 0 0-9-9Z', 'M7 10h.01 M9 6h.01 M14 6h.01 M18 10h.01'],
  grip: ['M5 5h.01 M12 5h.01 M19 5h.01 M5 12h.01 M12 12h.01 M19 12h.01 M5 19h.01 M12 19h.01 M19 19h.01'],
  server: ['M3 3h18v7H3z M3 14h18v7H3z M7 6.5h.01 M7 17.5h.01 M12 6.5h5 M12 17.5h5'],
  globe: ['M21 12a9 9 0 1 1-18 0 9 9 0 0 1 18 0Z M3 12h18 M12 3c-5 5-5 13 0 18 5-5 5-13 0-18Z'],
  link: ['M10 14l4-4 M9 8l3-3a5 5 0 0 1 7 7l-3 3 M8 9l-3 3a5 5 0 0 0 7 7l3-3'],
  flask: ['M9 3h6 M10 3v6L4 18q-1.5 3 2 3h12q3.5 0 2-3l-6-9V3 M7 14h10'],
  book: ['M12 6Q8 3 2 5v14q6-2 10 1 4-3 10-1V5q-6-2-10 1v14'],
  code: ['M7 7l-5 5 5 5 M17 7l5 5-5 5 M14 4l-4 16'],
  activity: ['M2 12h5l3-9 4 18 3-9h5'],
  database: ['M20 6c0 2-3.6 3-8 3S4 8 4 6s3.6-3 8-3 8 1 8 3Z M4 6v12c0 2 3.6 3 8 3s8-1 8-3V6 M4 12c0 2 3.6 3 8 3s8-1 8-3'],
  help: ['M21 12a9 9 0 1 1-18 0 9 9 0 0 1 18 0Z M9 9a3 3 0 1 1 5 2c-1 1-2 1-2 3 M12 17h.01'],
  close: ['m6 6 12 12 M18 6 6 18'],
  check: ['m5 12 4 4L19 6'],
  'check-circle': ['M21 12a9 9 0 1 1-18 0 9 9 0 0 1 18 0Z M8 12l3 3 5-6'],
  'alert-circle': ['M21 12a9 9 0 1 1-18 0 9 9 0 0 1 18 0Z M12 7v6 M12 17h.01'],
  'arrow-right': ['M4 12h16 M14 6l6 6-6 6'],
}
</script>

<template>
  <svg class="ui-icon" :width="size" :height="size" :viewBox="name === 'github' ? '0 0 16 16' : '0 0 24 24'" :fill="name === 'github' ? 'currentColor' : 'none'" :stroke="name === 'github' ? 'none' : 'currentColor'" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true" focusable="false">
    <path v-for="(path, index) in paths[name] || paths.help" :key="index" :d="path" />
  </svg>
</template>

<style scoped>
.ui-icon { display: inline-block; flex: 0 0 auto; vertical-align: middle; }
</style>
