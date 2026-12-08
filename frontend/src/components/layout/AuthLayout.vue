<template>
  <div class="relative flex min-h-screen flex-col items-center justify-center bg-[#FAFAFA] px-4 py-10 dark:bg-dark-950">
    <!-- 极淡克制点阵纹理，避免廉价彩色大光球 -->
    <div
      class="pointer-events-none absolute inset-0 bg-[radial-gradient(#d4d4d8_1px,transparent_1px)] [background-size:24px_24px] opacity-40 dark:bg-[radial-gradient(#27272a_1px,transparent_1px)] dark:opacity-50"
    ></div>

    <!-- 主容器 -->
    <div class="relative z-10 w-full max-w-[420px]">
      <!-- 品牌标识 -->
      <div class="mb-7 text-center">
        <template v-if="settingsLoaded">
          <div
            class="mb-4 inline-flex h-12 w-12 items-center justify-center overflow-hidden rounded-xl border border-zinc-200/90 bg-white shadow-card dark:border-dark-700 dark:bg-dark-900"
          >
            <img :src="siteLogo || '/logo.svg'" alt="Logo" class="h-8 w-8 object-contain" />
          </div>
          <h1 class="text-2xl font-semibold tracking-tight text-zinc-950 dark:text-white">
            {{ siteName }}
          </h1>
          <p class="mt-1.5 text-sm text-zinc-500 dark:text-dark-400">
            {{ siteSubtitle }}
          </p>
        </template>
      </div>

      <!-- 极简高质感卡片容器 -->
      <div class="rounded-xl border border-zinc-200/90 bg-white p-7 shadow-card dark:border-dark-700 dark:bg-dark-900">
        <slot />
      </div>

      <!-- 底部链接 -->
      <div class="mt-5 text-center text-sm text-zinc-600 dark:text-dark-400">
        <slot name="footer" />
      </div>

      <!-- 版权 -->
      <div class="mt-7 text-center text-xs text-zinc-400 dark:text-dark-500">
        &copy; {{ currentYear }} {{ siteName }}. All rights reserved.
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted } from 'vue'
import { useAppStore } from '@/stores'
import { sanitizeUrl } from '@/utils/url'

const appStore = useAppStore()

const siteName = computed(() => appStore.siteName || 'Sub2API')
const siteLogo = computed(() => sanitizeUrl(appStore.siteLogo || '', { allowRelative: true, allowDataUrl: true }))
const siteSubtitle = computed(() => appStore.cachedPublicSettings?.site_subtitle || 'Subscription to API Conversion Platform')
const settingsLoaded = computed(() => appStore.publicSettingsLoaded)

const currentYear = computed(() => new Date().getFullYear())

onMounted(() => {
  appStore.fetchPublicSettings()
})
</script>
