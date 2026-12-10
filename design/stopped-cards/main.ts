import { createApp } from 'vue'
import { createPinia } from 'pinia'
import Gallery from './Gallery.vue'
import '../../src/styles.css'

// Local examples emit events only; no backend connection or project mutations.
createApp(Gallery).use(createPinia()).mount('#app')
