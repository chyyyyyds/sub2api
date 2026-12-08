<template>
  <div class="card overflow-hidden">
    <div class="flex items-center justify-between border-b border-zinc-200/80 px-5 py-3.5 dark:border-dark-800">
      <h2 class="text-sm font-semibold tracking-tight text-zinc-950 dark:text-white">{{ t('dashboard.recentUsage') }}</h2>
      <span class="badge badge-gray">{{ t('dashboard.last7Days') }}</span>
    </div>
    <div>
      <div v-if="loading" class="flex items-center justify-center py-12">
        <LoadingSpinner size="md" />
      </div>
      <div v-else-if="data.length === 0" class="py-8">
        <EmptyState :title="t('dashboard.noUsageRecords')" :description="t('dashboard.startUsingApi')" />
      </div>
      <template v-else>
        <div class="divide-y divide-zinc-100 dark:divide-dark-800">
          <div
            v-for="log in data"
            :key="log.id"
            class="flex items-center justify-between gap-4 px-5 py-3 transition-colors hover:bg-zinc-50/80 dark:hover:bg-dark-800/40"
          >
            <div class="flex min-w-0 items-center gap-3">
              <div class="flex h-8 w-8 shrink-0 items-center justify-center rounded-lg border border-zinc-200/90 bg-zinc-50 text-zinc-600 dark:border-dark-700 dark:bg-dark-800 dark:text-zinc-300">
                <Icon name="beaker" size="sm" />
              </div>
              <div class="min-w-0">
                <p class="truncate text-sm font-medium text-zinc-950 dark:text-white">{{ log.model }}</p>
                <p class="font-mono text-[11px] tabular-nums text-zinc-400 dark:text-dark-500">{{ formatDateTime(log.created_at) }}</p>
              </div>
            </div>
            <div class="shrink-0 text-right">
              <p class="font-mono text-sm font-medium tabular-nums">
                <span class="text-zinc-950 dark:text-white" :title="t('dashboard.actual')">${{ formatCost(log.actual_cost) }}</span>
                <span class="ml-1 text-xs font-normal text-zinc-400 dark:text-dark-500" :title="t('dashboard.standard')">/ ${{ formatCost(log.total_cost) }}</span>
              </p>
              <p class="font-mono text-[11px] tabular-nums text-zinc-500 dark:text-dark-400">{{ (log.input_tokens + log.output_tokens).toLocaleString() }} tokens</p>
            </div>
          </div>
        </div>

        <router-link
          to="/usage"
          class="flex items-center justify-center gap-1.5 border-t border-zinc-200/80 py-3 text-xs font-medium text-zinc-600 transition-colors hover:bg-zinc-50 hover:text-zinc-950 dark:border-dark-800 dark:text-dark-400 dark:hover:bg-dark-800/50 dark:hover:text-white"
        >
          {{ t('dashboard.viewAllUsage') }}
          <Icon name="arrowRight" size="xs" />
        </router-link>
      </template>
    </div>
  </div>
</template>

<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import LoadingSpinner from '@/components/common/LoadingSpinner.vue'
import EmptyState from '@/components/common/EmptyState.vue'
import Icon from '@/components/icons/Icon.vue'
import { formatDateTime } from '@/utils/format'
import type { UsageLog } from '@/types'

defineProps<{
  data: UsageLog[]
  loading: boolean
}>()
const { t } = useI18n()
const formatCost = (c: number) => c.toFixed(4)
</script>
