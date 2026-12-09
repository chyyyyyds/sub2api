<template>
  <div class="grid grid-cols-2 gap-4 lg:grid-cols-4">
    <div class="card card-hover p-4 sm:p-5">
      <div class="flex items-center justify-between">
        <p class="text-xs font-medium text-zinc-500 dark:text-dark-400">{{ t('usage.totalRequests') }}</p>
        <Icon name="document" size="sm" class="text-zinc-400 dark:text-dark-500" />
      </div>
      <p class="mt-2.5 truncate font-mono text-2xl font-semibold tracking-tight tabular-nums text-zinc-950 dark:text-white">
        {{ stats?.total_requests?.toLocaleString() || '0' }}
      </p>
      <p class="mt-1.5 text-xs text-zinc-600 dark:text-dark-400">{{ t('usage.inSelectedRange') }}</p>
    </div>

    <div class="card card-hover p-4 sm:p-5">
      <div class="flex items-center justify-between">
        <p class="text-xs font-medium text-zinc-500 dark:text-dark-400">{{ t('usage.totalTokens') }}</p>
        <Icon name="cube" size="sm" class="text-zinc-400 dark:text-dark-500" />
      </div>
      <p class="mt-2.5 truncate font-mono text-2xl font-semibold tracking-tight tabular-nums text-zinc-950 dark:text-white">
        {{ formatTokens(stats?.total_tokens || 0) }}
      </p>
      <p class="mt-1.5 flex flex-wrap items-center gap-x-1 font-mono text-[11px] tabular-nums text-zinc-500 dark:text-dark-400">
        <span>{{ t('usage.in') }}: {{ formatTokens(stats?.total_input_tokens || 0) }}</span>
        <span>·</span>
        <span>{{ t('usage.out') }}: {{ formatTokens(stats?.total_output_tokens || 0) }}</span>
        <span>·</span>
        <HelpTooltip width-class="w-56">
          <template #trigger>
            <span class="inline-flex cursor-help items-center gap-0.5 underline decoration-zinc-300 decoration-dotted underline-offset-2 dark:decoration-dark-600">
              <span>{{ cacheLabel() }}: {{ formatTokens(stats?.total_cache_tokens || 0) }}</span>
            </span>
          </template>
          <span class="mb-2 block font-sans font-medium">{{ cacheDetailLabel() }}</span>
          <span class="flex items-center justify-between gap-3 text-zinc-300">
            <span class="font-sans">{{ t('usage.cacheCreationTokensLabel') }}</span>
            <span class="tabular-nums">{{ formatTokens(stats?.total_cache_creation_tokens || 0) }}</span>
          </span>
          <span class="mt-1 flex items-center justify-between gap-3 text-zinc-300">
            <span class="font-sans">{{ t('usage.cacheReadTokensLabel') }}</span>
            <span class="tabular-nums">{{ formatTokens(stats?.total_cache_read_tokens || 0) }}</span>
          </span>
        </HelpTooltip>
      </p>
    </div>

    <div class="card card-hover p-4 sm:p-5">
      <div class="flex items-center justify-between">
        <p class="text-xs font-medium text-zinc-500 dark:text-dark-400">{{ t('usage.totalCost') }}</p>
        <Icon name="dollar" size="sm" class="text-zinc-400 dark:text-dark-500" />
      </div>
      <p class="mt-2.5 truncate font-mono text-2xl font-semibold tracking-tight tabular-nums text-zinc-950 dark:text-white">
        ${{ (stats?.total_actual_cost || 0).toFixed(4) }}
      </p>
      <p class="mt-1.5 truncate font-mono text-[11px] tabular-nums text-zinc-500 dark:text-dark-400">
        <template v-if="showAccountCost && totalAccountCost != null">
          <span class="text-amber-600 dark:text-amber-400">{{ t('usage.accountCost') }} ${{ totalAccountCost.toFixed(4) }}</span>
          <span> · </span>
        </template>
        <span>
          {{ t('usage.standardCost') }}
          <span :class="{ 'line-through': strikeStandardCost }">${{ (stats?.total_cost || 0).toFixed(4) }}</span>
        </span>
      </p>
    </div>

    <div class="card card-hover p-4 sm:p-5">
      <div class="flex items-center justify-between">
        <p class="text-xs font-medium text-zinc-500 dark:text-dark-400">{{ t('usage.avgDuration') }}</p>
        <Icon name="clock" size="sm" class="text-zinc-400 dark:text-dark-500" />
      </div>
      <p class="mt-2.5 truncate font-mono text-2xl font-semibold tracking-tight tabular-nums text-zinc-950 dark:text-white">
        {{ formatDuration(stats?.average_duration_ms || 0) }}
      </p>
      <p class="mt-1.5 text-xs text-zinc-600 dark:text-dark-400">{{ t('usage.inSelectedRange') }}</p>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import type { AdminUsageStatsResponse } from '@/api/admin/usage'
import type { UsageStatsResponse } from '@/types'
import Icon from '@/components/icons/Icon.vue'
import HelpTooltip from '@/components/common/HelpTooltip.vue'

const props = withDefaults(defineProps<{
  stats: (AdminUsageStatsResponse | UsageStatsResponse) | null
  showAccountCost?: boolean
  strikeStandardCost?: boolean
}>(), {
  showAccountCost: true,
  strikeStandardCost: false,
})

const { t } = useI18n()

const totalAccountCost = computed(() => {
  const stats = props.stats as (AdminUsageStatsResponse & { total_account_cost?: number }) | null
  return stats?.total_account_cost ?? null
})
const showAccountCost = computed(() => props.showAccountCost)
const strikeStandardCost = computed(() => props.strikeStandardCost)

const formatDuration = (ms: number) =>
  ms < 1000 ? `${ms.toFixed(0)}ms` : `${(ms / 1000).toFixed(2)}s`

const formatTokens = (value: number) => {
  if (value >= 1e9) return (value / 1e9).toFixed(2) + 'B'
  if (value >= 1e6) return (value / 1e6).toFixed(2) + 'M'
  if (value >= 1e3) return (value / 1e3).toFixed(2) + 'K'
  return value.toLocaleString()
}

const cacheLabel = () => t('usage.cacheTotal')
const cacheDetailLabel = () => t('usage.cacheBreakdown')
</script>
