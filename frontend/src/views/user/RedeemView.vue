<template>
  <AppLayout>
    <div class="mx-auto max-w-3xl space-y-5">
      <!-- Current Balance Hero Card（Stripe / Linear 极简高对比） -->
      <div class="card p-6">
        <div class="flex flex-wrap items-center justify-between gap-4">
          <div>
            <div class="flex items-center gap-2">
              <span class="text-xs font-medium text-zinc-500 dark:text-dark-400">{{ t('redeem.currentBalance') }}</span>
              <span class="badge badge-success">{{ t('common.available') }}</span>
            </div>
            <p class="mt-2 font-mono text-3xl font-semibold tracking-tight tabular-nums text-zinc-950 dark:text-white">
              ${{ user?.balance?.toFixed(2) || '0.00' }}
            </p>
            <p class="mt-1.5 text-xs text-zinc-500 dark:text-dark-400">
              {{ t('redeem.concurrency') }}:
              <span class="font-mono font-medium tabular-nums text-zinc-800 dark:text-zinc-200">{{ user?.concurrency || 0 }}</span>
              {{ t('redeem.requests') }}
            </p>
          </div>
          <a
            v-if="redeemShopUrl"
            :href="redeemShopUrl"
            target="_blank"
            rel="noopener noreferrer"
            class="btn btn-primary btn-sm"
          >
            {{ t('redeem.purchaseCode') || '购买兑换码' }}
            <Icon name="externalLink" size="xs" />
          </a>
        </div>
      </div>

      <!-- Redeem Form -->
      <div class="card p-6">
        <form @submit.prevent="handleRedeem" class="space-y-4">
          <div>
            <label for="code" class="input-label">
              {{ t('redeem.redeemCodeLabel') }}
            </label>
            <div class="mt-1 flex flex-col gap-3 sm:flex-row">
              <div class="relative flex-1">
                <div class="pointer-events-none absolute inset-y-0 left-0 flex items-center pl-3.5">
                  <Icon name="gift" size="sm" class="text-zinc-400 dark:text-dark-500" />
                </div>
                <input
                  id="code"
                  v-model="redeemCode"
                  type="text"
                  required
                  maxlength="32"
                  :placeholder="t('redeem.redeemCodePlaceholder')"
                  :disabled="submitting"
                  class="input py-2.5 pl-10 font-mono text-sm"
                />
              </div>
              <button
                type="submit"
                :disabled="!redeemCode || submitting"
                class="btn btn-primary shrink-0 px-6 py-2.5"
              >
                <svg
                  v-if="submitting"
                  class="-ml-1 mr-1.5 h-4 w-4 animate-spin"
                  fill="none"
                  viewBox="0 0 24 24"
                >
                  <circle
                    class="opacity-25"
                    cx="12"
                    cy="12"
                    r="10"
                    stroke="currentColor"
                    stroke-width="4"
                  ></circle>
                  <path
                    class="opacity-75"
                    fill="currentColor"
                    d="M4 12a8 8 0 018-8V0C5.373 0 0 5.373 0 12h4zm2 5.291A7.962 7.962 0 014 12H0c0 3.042 1.135 5.824 3 7.938l3-2.647z"
                  ></path>
                </svg>
                <Icon v-else name="checkCircle" size="sm" />
                {{ submitting ? t('redeem.redeeming') : t('redeem.redeemButton') }}
              </button>
            </div>
            <p class="input-hint">
              {{ t('redeem.redeemCodeHint') }}
            </p>
          </div>
        </form>
      </div>

      <!-- Success Message -->
      <transition name="fade">
        <div
          v-if="redeemResult"
          class="card border-emerald-200/90 bg-emerald-50/70 p-5 dark:border-emerald-800/50 dark:bg-emerald-950/30"
        >
          <div class="flex items-start gap-3.5">
            <Icon name="checkCircle" size="md" class="mt-0.5 shrink-0 text-emerald-600 dark:text-emerald-400" />
            <div class="flex-1 text-sm">
              <h3 class="font-semibold text-emerald-900 dark:text-emerald-200">
                {{ t('redeem.redeemSuccess') }}
              </h3>
              <p class="mt-1 text-emerald-800/90 dark:text-emerald-300/90">{{ redeemResult.message }}</p>
              <div class="mt-2.5 flex flex-wrap gap-x-5 gap-y-1 font-mono text-xs tabular-nums text-emerald-800 dark:text-emerald-300">
                <span v-if="redeemResult.type === 'balance'" class="font-semibold">
                  {{ t('redeem.added') }}: +${{ redeemResult.value.toFixed(2) }}
                </span>
                <span v-else-if="redeemResult.type === 'concurrency'" class="font-semibold">
                  {{ t('redeem.added') }}: +{{ redeemResult.value }} {{ t('redeem.concurrentRequests') }}
                </span>
                <span v-else-if="redeemResult.type === 'subscription'" class="font-semibold">
                  {{ t('redeem.subscriptionAssigned') }}
                  <span v-if="redeemResult.group_name"> · {{ redeemResult.group_name }}</span>
                  <span v-if="redeemResult.validity_days">
                    ({{ t('redeem.subscriptionDays', { days: redeemResult.validity_days }) }})
                  </span>
                </span>
                <span v-if="redeemResult.new_balance !== undefined">
                  {{ t('redeem.newBalance') }}: <strong>${{ redeemResult.new_balance.toFixed(2) }}</strong>
                </span>
                <span v-if="redeemResult.new_concurrency !== undefined">
                  {{ t('redeem.newConcurrency') }}: <strong>{{ redeemResult.new_concurrency }} {{ t('redeem.requests') }}</strong>
                </span>
              </div>
            </div>
          </div>
        </div>
      </transition>

      <!-- Error Message -->
      <transition name="fade">
        <div
          v-if="errorMessage"
          class="card border-red-200/90 bg-red-50/70 p-5 dark:border-red-800/50 dark:bg-red-950/30"
        >
          <div class="flex items-start gap-3.5">
            <Icon name="exclamationCircle" size="md" class="mt-0.5 shrink-0 text-red-600 dark:text-red-400" />
            <div class="flex-1 text-sm">
              <h3 class="font-semibold text-red-900 dark:text-red-200">
                {{ t('redeem.redeemFailed') }}
              </h3>
              <p class="mt-1 text-red-700 dark:text-red-300">{{ errorMessage }}</p>
            </div>
          </div>
        </div>
      </transition>

      <!-- Information Card -->
      <div class="card bg-zinc-50/60 p-5 dark:bg-dark-900/60">
        <div class="flex items-start gap-3">
          <Icon name="infoCircle" size="sm" class="mt-0.5 shrink-0 text-zinc-500 dark:text-dark-400" />
          <div class="flex-1">
            <h3 class="text-xs font-semibold uppercase tracking-wider text-zinc-600 dark:text-dark-300">
              {{ t('redeem.aboutCodes') }}
            </h3>
            <ul class="mt-2 list-inside list-disc space-y-1 text-xs leading-relaxed text-zinc-600 dark:text-dark-400">
              <li>{{ t('redeem.codeRule1') }}</li>
              <li>{{ t('redeem.codeRule2') }}</li>
              <li>
                {{ t('redeem.codeRule3') }}
                <span
                  v-if="contactInfo"
                  class="ml-1 inline-flex items-center rounded bg-zinc-200/80 px-1.5 py-0.5 font-mono text-[11px] font-medium text-zinc-800 dark:bg-dark-800 dark:text-zinc-200"
                >
                  {{ contactInfo }}
                </span>
              </li>
              <li>{{ t('redeem.codeRule4') }}</li>
            </ul>
          </div>
        </div>
      </div>

      <!-- Recent Activity -->
      <div class="card overflow-hidden">
        <div class="flex items-center justify-between border-b border-zinc-200/80 px-5 py-3.5 dark:border-dark-800">
          <h2 class="text-sm font-semibold tracking-tight text-zinc-950 dark:text-white">
            {{ t('redeem.recentActivity') }}
          </h2>
          <span class="font-mono text-xs tabular-nums text-zinc-400 dark:text-dark-500">
            {{ t('common.total') }}: {{ historyTotal }}
          </span>
        </div>
        <div>
          <!-- Loading State -->
          <div v-if="loadingHistory" class="flex items-center justify-center py-10">
            <svg class="h-5 w-5 animate-spin text-zinc-400" fill="none" viewBox="0 0 24 24">
              <circle class="opacity-25" cx="12" cy="12" r="10" stroke="currentColor" stroke-width="4"></circle>
              <path class="opacity-75" fill="currentColor" d="M4 12a8 8 0 018-8V0C5.373 0 0 5.373 0 12h4zm2 5.291A7.962 7.962 0 014 12H0c0 3.042 1.135 5.824 3 7.938l3-2.647z"></path>
            </svg>
          </div>

          <!-- History List -->
          <div v-else-if="history.length > 0" class="divide-y divide-zinc-100 dark:divide-dark-800">
            <div
              v-for="item in history"
              :key="item.id"
              class="flex items-center justify-between gap-4 px-5 py-3.5 transition-colors hover:bg-zinc-50/80 dark:hover:bg-dark-800/40"
            >
              <div class="flex min-w-0 items-center gap-3.5">
                <div class="flex h-8 w-8 shrink-0 items-center justify-center rounded-lg border border-zinc-200/90 bg-zinc-50 dark:border-dark-700 dark:bg-dark-800">
                  <Icon
                    v-if="isBalanceType(item.type)"
                    name="dollar"
                    size="sm"
                    :class="item.value >= 0 ? 'text-emerald-600 dark:text-emerald-400' : 'text-red-600 dark:text-red-400'"
                  />
                  <Icon
                    v-else-if="isSubscriptionType(item.type)"
                    name="badge"
                    size="sm"
                    class="text-primary-600 dark:text-primary-400"
                  />
                  <Icon
                    v-else
                    name="bolt"
                    size="sm"
                    class="text-zinc-600 dark:text-zinc-300"
                  />
                </div>
                <div class="min-w-0">
                  <p class="truncate text-sm font-medium text-zinc-950 dark:text-white">
                    {{ getHistoryItemTitle(item) }}
                  </p>
                  <p class="font-mono text-[11px] tabular-nums text-zinc-400 dark:text-dark-500">
                    {{ formatDateTime(item.used_at) }}
                  </p>
                </div>
              </div>
              <div class="shrink-0 text-right">
                <p
                  :class="[
                    'font-mono text-sm font-semibold tabular-nums',
                    isBalanceType(item.type)
                      ? item.value >= 0
                        ? 'text-emerald-600 dark:text-emerald-400'
                        : 'text-red-600 dark:text-red-400'
                      : 'text-zinc-900 dark:text-zinc-100'
                  ]"
                >
                  {{ formatHistoryValue(item) }}
                </p>
                <p
                  v-if="!isAdminAdjustment(item.type)"
                  class="font-mono text-[11px] text-zinc-400 dark:text-dark-500"
                >
                  {{ item.code.slice(0, 8) }}...
                </p>
                <p v-else class="text-[11px] text-zinc-400 dark:text-dark-500">
                  {{ t('redeem.adminAdjustment') }}
                </p>
                <p
                  v-if="item.notes"
                  class="mt-0.5 max-w-[200px] truncate text-[11px] italic text-zinc-500 dark:text-dark-400"
                  :title="item.notes"
                >
                  {{ item.notes }}
                </p>
              </div>
            </div>
          </div>

          <!-- Empty State -->
          <div v-else class="empty-state py-10">
            <div class="mb-3 flex h-12 w-12 items-center justify-center rounded-xl border border-zinc-200/90 bg-zinc-50 dark:border-dark-700 dark:bg-dark-800">
              <Icon name="clock" size="md" class="text-zinc-400 dark:text-dark-500" />
            </div>
            <p class="text-xs text-zinc-500 dark:text-dark-400">
              {{ t('redeem.historyWillAppear') }}
            </p>
          </div>

          <!-- Pagination Footer -->
          <div class="flex flex-wrap items-center justify-between gap-3 border-t border-zinc-200/80 bg-zinc-50/60 px-5 py-3 text-xs text-zinc-500 dark:border-dark-800 dark:bg-dark-950/40 dark:text-dark-400">
            <span>{{ t('common.total') }}: {{ historyTotal }} {{ t('pagination.results') }}</span>
            <div class="flex items-center gap-2">
              <label class="flex items-center gap-1.5">
                <span>{{ t('pagination.perPage') }}</span>
                <select
                  v-model="historyPageSize"
                  class="input w-16 py-1 text-xs"
                  :disabled="loadingHistory || submitting"
                  @change="fetchHistory(1)"
                >
                  <option v-for="size in [20, 50, 100]" :key="size" :value="size">{{ size }}</option>
                </select>
              </label>
              <button
                class="btn btn-secondary btn-sm"
                :disabled="loadingHistory || submitting || historyPage <= 1"
                @click="fetchHistory(historyPage - 1)"
              >{{ t('pagination.previous') }}</button>
              <button
                class="btn btn-secondary btn-sm"
                :disabled="loadingHistory || submitting || historyPage * historyPageSize >= historyTotal"
                @click="fetchHistory(historyPage + 1)"
              >{{ t('pagination.next') }}</button>
            </div>
          </div>
        </div>
      </div>
    </div>
  </AppLayout>
</template>

<script setup lang="ts">
import { ref, computed, onMounted } from 'vue'
import { useI18n } from 'vue-i18n'
import { useAuthStore } from '@/stores/auth'
import { useAppStore } from '@/stores/app'
import { useSubscriptionStore } from '@/stores/subscriptions'
import { redeemAPI, authAPI, type RedeemHistoryItem } from '@/api'
import AppLayout from '@/components/layout/AppLayout.vue'
import Icon from '@/components/icons/Icon.vue'
import { formatDateTime } from '@/utils/format'
import { resolveRedeemShopUrl } from '@/utils/redeemShop'

const { t } = useI18n()
const authStore = useAuthStore()
const appStore = useAppStore()
const subscriptionStore = useSubscriptionStore()

const user = computed(() => authStore.user)

const redeemCode = ref('')
const submitting = ref(false)
const redeemResult = ref<{
  message: string
  type: string
  value: number
  new_balance?: number
  new_concurrency?: number
  group_name?: string
  validity_days?: number
} | null>(null)
const errorMessage = ref('')

// History data
const history = ref<RedeemHistoryItem[]>([])
const loadingHistory = ref(false)
const historyPage = ref(1)
const historyPageSize = ref(20)
const historyTotal = ref(0)
let historyRequest = 0
let loadedHistoryPageSize = 20
const contactInfo = ref('')
const redeemShopUrl = ref('')

// Helper functions for history display
const isBalanceType = (type: string) => {
  return type === 'balance' || type === 'admin_balance'
}

const isSubscriptionType = (type: string) => {
  return type === 'subscription'
}

const isAdminAdjustment = (type: string) => {
  return type === 'admin_balance' || type === 'admin_concurrency'
}

const getHistoryItemTitle = (item: RedeemHistoryItem) => {
  if (item.type === 'balance') {
    return t('redeem.balanceAddedRedeem')
  } else if (item.type === 'admin_balance') {
    return item.value >= 0 ? t('redeem.balanceAddedAdmin') : t('redeem.balanceDeductedAdmin')
  } else if (item.type === 'concurrency') {
    return t('redeem.concurrencyAddedRedeem')
  } else if (item.type === 'admin_concurrency') {
    return item.value >= 0 ? t('redeem.concurrencyAddedAdmin') : t('redeem.concurrencyReducedAdmin')
  } else if (item.type === 'subscription') {
    return t('redeem.subscriptionAssigned')
  }
  return t('common.unknown')
}

const formatHistoryValue = (item: RedeemHistoryItem) => {
  if (isBalanceType(item.type)) {
    const sign = item.value >= 0 ? '+' : ''
    return `${sign}$${item.value.toFixed(2)}`
  } else if (isSubscriptionType(item.type)) {
    // 订阅类型显示有效天数和分组名称
    const days = item.validity_days || Math.round(item.value)
    const groupName = item.group?.name || ''
    return groupName ? `${days}${t('redeem.days')} - ${groupName}` : `${days}${t('redeem.days')}`
  } else {
    const sign = item.value >= 0 ? '+' : ''
    return `${sign}${item.value} ${t('redeem.requests')}`
  }
}

const fetchHistory = async (page = 1) => {
  const request = ++historyRequest
  const pageSize = historyPageSize.value
  loadingHistory.value = true
  try {
    const result = await redeemAPI.getHistory(page, pageSize)
    if (request !== historyRequest) return
    history.value = result.items
    historyTotal.value = result.total
    historyPage.value = page
    historyPageSize.value = pageSize
    loadedHistoryPageSize = pageSize
  } catch (error) {
    if (request !== historyRequest) return
    historyPageSize.value = loadedHistoryPageSize
    appStore.showError(t('redeem.historyLoadFailed'))
    console.error('Failed to fetch history:', error)
  } finally {
    if (request === historyRequest) loadingHistory.value = false
  }
}

const handleRedeem = async () => {
  if (!redeemCode.value.trim()) {
    appStore.showError(t('redeem.pleaseEnterCode'))
    return
  }

  submitting.value = true
  errorMessage.value = ''
  redeemResult.value = null

  try {
    const result = await redeemAPI.redeem(redeemCode.value.trim())

    redeemResult.value = result

    // Refresh user data to get updated balance/concurrency
    try {
      await authStore.refreshUser()
    } catch (error) {
      console.error('Failed to refresh user after redeem:', error)
      appStore.showWarning(t('redeem.userRefreshFailed'))
    }

    // If subscription type, immediately refresh subscription status
    if (result.type === 'subscription') {
      try {
        await subscriptionStore.fetchActiveSubscriptions(true) // force refresh
      } catch (error) {
        console.error('Failed to refresh subscriptions after redeem:', error)
        appStore.showWarning(t('redeem.subscriptionRefreshFailed'))
      }
    }

    // Clear the input
    redeemCode.value = ''

    // Refresh history
    await fetchHistory()

    // Show success toast
    appStore.showSuccess(t('redeem.codeRedeemSuccess'))
  } catch (error: any) {
    errorMessage.value = error.response?.data?.detail || t('redeem.failedToRedeem')

    appStore.showError(t('redeem.redeemFailed'))
  } finally {
    submitting.value = false
  }
}

onMounted(async () => {
  fetchHistory()
  try {
    const settings = await authAPI.getPublicSettings()
    contactInfo.value = settings.contact_info || ''
    redeemShopUrl.value = resolveRedeemShopUrl(settings)
  } catch (error) {
    console.error('Failed to load contact info:', error)
  }
})
</script>

<style scoped>
.fade-enter-active,
.fade-leave-active {
  transition: all 0.3s ease;
}

.fade-enter-from,
.fade-leave-to {
  opacity: 0;
  transform: translateY(-8px);
}
</style>
