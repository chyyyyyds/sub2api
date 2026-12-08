<template>
  <div class="card overflow-hidden">
    <div class="border-b border-zinc-200/80 px-5 py-3.5 dark:border-dark-800">
      <h2 class="text-sm font-semibold tracking-tight text-zinc-950 dark:text-white">{{ t('dashboard.quickActions') }}</h2>
    </div>
    <div class="divide-y divide-zinc-100 dark:divide-dark-800">
      <button
        @click="router.push('/keys')"
        class="group flex w-full items-center gap-3.5 px-5 py-3.5 text-left transition-colors hover:bg-zinc-50/80 dark:hover:bg-dark-800/40"
      >
        <div class="flex h-9 w-9 shrink-0 items-center justify-center rounded-lg border border-zinc-200/90 bg-zinc-50 text-zinc-700 transition-colors group-hover:border-zinc-300 group-hover:bg-white dark:border-dark-700 dark:bg-dark-800 dark:text-zinc-200">
          <Icon name="key" size="sm" />
        </div>
        <div class="min-w-0 flex-1">
          <p class="text-sm font-medium text-zinc-950 dark:text-white">{{ t('dashboard.createApiKey') }}</p>
          <p class="truncate text-xs text-zinc-500 dark:text-dark-400">{{ t('dashboard.generateNewKey') }}</p>
        </div>
        <Icon
          name="chevronRight"
          size="sm"
          class="text-zinc-300 transition-all group-hover:translate-x-0.5 group-hover:text-zinc-700 dark:text-dark-600 dark:group-hover:text-zinc-200"
        />
      </button>

      <button
        @click="router.push('/usage')"
        class="group flex w-full items-center gap-3.5 px-5 py-3.5 text-left transition-colors hover:bg-zinc-50/80 dark:hover:bg-dark-800/40"
      >
        <div class="flex h-9 w-9 shrink-0 items-center justify-center rounded-lg border border-zinc-200/90 bg-zinc-50 text-zinc-700 transition-colors group-hover:border-zinc-300 group-hover:bg-white dark:border-dark-700 dark:bg-dark-800 dark:text-zinc-200">
          <Icon name="chart" size="sm" />
        </div>
        <div class="min-w-0 flex-1">
          <p class="text-sm font-medium text-zinc-950 dark:text-white">{{ t('dashboard.viewUsage') }}</p>
          <p class="truncate text-xs text-zinc-500 dark:text-dark-400">{{ t('dashboard.checkDetailedLogs') }}</p>
        </div>
        <Icon
          name="chevronRight"
          size="sm"
          class="text-zinc-300 transition-all group-hover:translate-x-0.5 group-hover:text-zinc-700 dark:text-dark-600 dark:group-hover:text-zinc-200"
        />
      </button>

      <button
        v-if="canUseBatchImage"
        @click="router.push('/batch-image')"
        class="group flex w-full items-center gap-3.5 px-5 py-3.5 text-left transition-colors hover:bg-zinc-50/80 dark:hover:bg-dark-800/40"
      >
        <div class="flex h-9 w-9 shrink-0 items-center justify-center rounded-lg border border-zinc-200/90 bg-zinc-50 text-zinc-700 transition-colors group-hover:border-zinc-300 group-hover:bg-white dark:border-dark-700 dark:bg-dark-800 dark:text-zinc-200">
          <Icon name="sparkles" size="sm" />
        </div>
        <div class="min-w-0 flex-1">
          <p class="text-sm font-medium text-zinc-950 dark:text-white">{{ t('dashboard.batchImageAgent') }}</p>
          <p class="truncate text-xs text-zinc-500 dark:text-dark-400">{{ t('dashboard.batchImageAgentDesc') }}</p>
        </div>
        <Icon
          name="chevronRight"
          size="sm"
          class="text-zinc-300 transition-all group-hover:translate-x-0.5 group-hover:text-zinc-700 dark:text-dark-600 dark:group-hover:text-zinc-200"
        />
      </button>

      <button
        @click="router.push('/redeem')"
        class="group flex w-full items-center gap-3.5 px-5 py-3.5 text-left transition-colors hover:bg-zinc-50/80 dark:hover:bg-dark-800/40"
      >
        <div class="flex h-9 w-9 shrink-0 items-center justify-center rounded-lg border border-zinc-200/90 bg-zinc-50 text-zinc-700 transition-colors group-hover:border-zinc-300 group-hover:bg-white dark:border-dark-700 dark:bg-dark-800 dark:text-zinc-200">
          <Icon name="gift" size="sm" />
        </div>
        <div class="min-w-0 flex-1">
          <p class="text-sm font-medium text-zinc-950 dark:text-white">{{ t('dashboard.redeemCode') }}</p>
          <p class="truncate text-xs text-zinc-500 dark:text-dark-400">{{ t('dashboard.addBalanceWithCode') }}</p>
        </div>
        <Icon
          name="chevronRight"
          size="sm"
          class="text-zinc-300 transition-all group-hover:translate-x-0.5 group-hover:text-zinc-700 dark:text-dark-600 dark:group-hover:text-zinc-200"
        />
      </button>
    </div>
  </div>
</template>

<script setup lang="ts">
import { onMounted } from 'vue'
import { useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import Icon from '@/components/icons/Icon.vue'
import { useBatchImageAccess } from '@/composables/useBatchImageAccess'
const router = useRouter()
const { t } = useI18n()
const { canUseBatchImage, refreshBatchImageAccess } = useBatchImageAccess()

onMounted(() => {
  void refreshBatchImageAccess()
})
</script>
