<template>
  <div class="space-y-4">
    <!-- Date Range Filter -->
    <div class="card px-4 py-3">
      <div class="flex flex-wrap items-center gap-3">
        <div class="flex items-center gap-2">
          <span class="text-xs font-medium text-zinc-500 dark:text-dark-400">{{ t('dashboard.timeRange') }}</span>
          <DateRangePicker :start-date="startDate" :end-date="endDate" @update:startDate="$emit('update:startDate', $event)" @update:endDate="$emit('update:endDate', $event)" @change="$emit('dateRangeChange', $event)" />
        </div>
        <button @click="$emit('refresh')" :disabled="loading" class="btn btn-secondary btn-sm">
          {{ t('common.refresh') }}
        </button>
        <div class="ml-auto flex items-center gap-2">
          <span class="text-xs font-medium text-zinc-500 dark:text-dark-400">{{ t('dashboard.granularity') }}</span>
          <div class="w-28">
            <Select :model-value="granularity" :options="[{value:'day', label:t('dashboard.day')}, {value:'hour', label:t('dashboard.hour')}]" @update:model-value="$emit('update:granularity', $event)" @change="$emit('granularityChange')" />
          </div>
        </div>
      </div>
    </div>

    <!-- Charts Grid -->
    <div class="grid grid-cols-1 gap-5 lg:grid-cols-2">
      <!-- Model Distribution Chart -->
      <div class="card relative overflow-hidden p-5">
        <div v-if="loading" class="absolute inset-0 z-10 flex items-center justify-center bg-white/60 backdrop-blur-xs dark:bg-dark-900/60">
          <LoadingSpinner size="md" />
        </div>
        <h3 class="mb-4 text-sm font-semibold tracking-tight text-[#1C2446] dark:text-white">{{ t('dashboard.modelDistribution') }}</h3>
        <div v-if="modelData" class="flex flex-col items-center gap-5 sm:flex-row sm:gap-6">
          <div class="h-44 w-44 shrink-0">
            <Doughnut :data="modelData" :options="doughnutOptions" />
          </div>
          <div class="max-h-48 w-full min-w-0 flex-1 overflow-auto">
            <table class="w-full text-xs">
              <thead>
                <tr class="text-zinc-400 dark:text-dark-500">
                  <th class="pb-2 text-left font-medium">{{ t('dashboard.model') }}</th>
                  <th class="pb-2 text-right font-medium">{{ t('dashboard.requests') }}</th>
                  <th class="pb-2 text-right font-medium">{{ t('dashboard.tokens') }}</th>
                  <th class="pb-2 text-right font-medium">{{ t('dashboard.actual') }}</th>
                  <th class="pb-2 text-right font-medium">{{ t('dashboard.standard') }}</th>
                </tr>
              </thead>
              <tbody>
                <tr v-for="model in models" :key="model.model" class="border-t border-zinc-100 dark:border-dark-800">
                  <td class="max-w-[110px] truncate py-2 font-medium text-zinc-900 dark:text-zinc-100" :title="model.model">{{ model.model }}</td>
                  <td class="py-2 text-right font-mono tabular-nums text-zinc-600 dark:text-dark-400">{{ formatNumber(model.requests) }}</td>
                  <td class="py-2 text-right font-mono tabular-nums text-zinc-600 dark:text-dark-400">{{ formatTokens(model.total_tokens) }}</td>
                  <td class="py-2 text-right font-mono font-medium tabular-nums text-zinc-950 dark:text-white">${{ formatCost(model.actual_cost) }}</td>
                  <td class="py-2 text-right font-mono tabular-nums text-zinc-400 dark:text-dark-500">${{ formatCost(model.cost) }}</td>
                </tr>
              </tbody>
            </table>
          </div>
        </div>
        <div v-else class="flex h-44 items-center justify-center text-xs text-zinc-400 dark:text-dark-500">
          {{ t('dashboard.noDataAvailable') }}
        </div>
      </div>

      <!-- Token Usage Trend Chart -->
      <TokenUsageTrend :trend-data="trend" :loading="loading" />
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import LoadingSpinner from '@/components/common/LoadingSpinner.vue'
import DateRangePicker from '@/components/common/DateRangePicker.vue'
import Select from '@/components/common/Select.vue'
import { Doughnut } from 'vue-chartjs'
import TokenUsageTrend from '@/components/charts/TokenUsageTrend.vue'
import {
  DARK_ORIGINAL_CHART_PALETTE,
  DRAGONFLY_LIGHT_CHART_PALETTE,
  useIsDarkMode
} from '@/composables/useThemeMode'
import type { TrendDataPoint, ModelStat } from '@/types'
import { formatCostFixed as formatCost, formatNumberLocaleString as formatNumber, formatTokensK as formatTokens } from '@/utils/format'
import { Chart as ChartJS, CategoryScale, LinearScale, PointElement, LineElement, ArcElement, Title, Tooltip, Legend, Filler } from 'chart.js'
ChartJS.register(CategoryScale, LinearScale, PointElement, LineElement, ArcElement, Title, Tooltip, Legend, Filler)

const props = defineProps<{ loading: boolean, startDate: string, endDate: string, granularity: string, trend: TrendDataPoint[], models: ModelStat[] }>()
defineEmits(['update:startDate', 'update:endDate', 'update:granularity', 'dateRangeChange', 'granularityChange', 'refresh'])
const { t } = useI18n()
const isDarkMode = useIsDarkMode()

const modelData = computed(() => !props.models?.length ? null : {
  labels: props.models.map((m: ModelStat) => m.model),
  datasets: [{
    data: props.models.map((m: ModelStat) => m.total_tokens),
    backgroundColor: isDarkMode.value
      ? DARK_ORIGINAL_CHART_PALETTE.slice(0, Math.max(8, props.models.length))
      : DRAGONFLY_LIGHT_CHART_PALETTE.slice(0, Math.max(8, props.models.length)),
    borderWidth: 0
  }]
})

const doughnutOptions = {
  responsive: true,
  maintainAspectRatio: false,
  cutout: '68%',
  plugins: {
    legend: { display: false },
    tooltip: {
      callbacks: {
        label: (context: any) => `${context.label}: ${formatTokens(context.parsed)} tokens`
      }
    }
  }
}
</script>
