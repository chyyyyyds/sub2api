<template>
  <div
    v-if="visible"
    class="site-marquee-banner relative flex h-9 w-full items-center overflow-hidden border-b border-[#243168] bg-gradient-to-r from-[#243168] via-[#314285] to-[#484996] text-xs font-medium text-[#EEF3FF] shadow-sm dark:border-indigo-400/20 dark:from-indigo-600/95 dark:via-primary-600/95 dark:to-violet-600/95 dark:text-white"
    role="region"
    :aria-label="t('common.siteAnnouncement')"
  >
    <!-- 滚动轨道容器：鼠标悬停或键盘聚焦时暂停滚动 -->
    <div class="site-marquee-viewport flex-1 overflow-hidden">
      <div
        class="site-marquee-track flex w-max items-center"
        :style="{ '--marquee-duration': `${animationDurationSeconds}s` }"
      >
        <!-- 双份无缝衔接循环 -->
        <div
          v-for="copyIndex in 2"
          :key="copyIndex"
          class="flex shrink-0 items-center"
          :aria-hidden="copyIndex === 2 ? 'true' : undefined"
        >
          <span
            v-for="(item, idx) in repeatedItems"
            :key="`${copyIndex}-${idx}`"
            class="mx-6 inline-flex items-center gap-2 whitespace-nowrap"
          >
            <span class="h-1.5 w-1.5 shrink-0 rounded-full bg-[#72E67E] shadow-[0_0_6px_rgba(114,230,126,0.75)] dark:bg-amber-300 dark:shadow-[0_0_6px_rgba(252,211,77,0.75)]"></span>
            <button
              v-if="item.copyValue"
              type="button"
              class="cursor-pointer rounded px-0.5 text-left text-white/95 underline decoration-white/60 underline-offset-4 transition-colors hover:text-white hover:decoration-white focus:outline-none focus-visible:ring-1 focus-visible:ring-white/80"
              :title="t('common.clickToCopyValue', { value: item.copyValue })"
              @click="handleCopy(item.copyValue)"
            >
              {{ formatDisplayText(item) }}
            </button>
            <span v-else class="text-white/90">
              {{ item.text }}
            </span>
          </span>
        </div>
      </div>
    </div>

    <!-- 关闭按钮（当前会话内隐藏，公告文案变更时自动重新展示） -->
    <button
      type="button"
      class="relative z-10 mr-2 flex h-6 w-6 shrink-0 items-center justify-center rounded-md text-white/75 transition-colors hover:bg-white/15 hover:text-white"
      :title="t('common.close')"
      :aria-label="t('common.close')"
      @click="dismiss"
    >
      <svg class="h-3.5 w-3.5" fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="2">
        <path stroke-linecap="round" stroke-linejoin="round" d="M6 18L18 6M6 6l12 12" />
      </svg>
    </button>
  </div>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useAppStore } from '@/stores'
import { useClipboard } from '@/composables/useClipboard'
import { formatMarqueeDisplayText, parseSiteMarqueeItems, type SiteMarqueeItem } from '@/utils/siteMarquee'

const DISMISS_STORAGE_KEY = 'sub2api:site-marquee-dismissed'

const { t } = useI18n()
const appStore = useAppStore()
const { copyToClipboard } = useClipboard()

const rawText = computed(() => (appStore.siteMarqueeText || '').trim())
const items = computed(() => parseSiteMarqueeItems(rawText.value))

// 当配置条数较少时在单轨内重复铺满，避免超宽屏下出现大片空白间隔
const repeatedItems = computed(() => {
  const base = items.value
  if (base.length === 0) return []
  const totalChars = base.reduce((sum, item) => sum + item.text.length, 0)
  const repeatCount = totalChars < 30 ? 4 : totalChars < 70 ? 2 : 1
  const result = []
  for (let i = 0; i < repeatCount; i++) {
    result.push(...base)
  }
  return result
})

// 按文案长度自适应滚动时长，保证阅读速度匀速自然
const animationDurationSeconds = computed(() => {
  const totalChars = repeatedItems.value.reduce((sum, item) => sum + item.text.length, 0)
  return Math.max(20, Math.min(65, Math.round(totalChars * 0.36)))
})

function isTextDismissed(text: string): boolean {
  if (!text || typeof sessionStorage === 'undefined') return false
  try {
    return sessionStorage.getItem(DISMISS_STORAGE_KEY) === text
  } catch {
    return false
  }
}

const dismissed = ref<boolean>(isTextDismissed(rawText.value))

watch(rawText, (next) => {
  dismissed.value = isTextDismissed(next)
})

const visible = computed(() => items.value.length > 0 && !dismissed.value)

function dismiss() {
  dismissed.value = true
  if (typeof sessionStorage !== 'undefined' && rawText.value) {
    try {
      sessionStorage.setItem(DISMISS_STORAGE_KEY, rawText.value)
    } catch {
      // 忽略浏览器隐私模式存储异常
    }
  }
}

function formatDisplayText(item: SiteMarqueeItem): string {
  return formatMarqueeDisplayText(item, t('common.clickToCopySuffix'))
}

async function handleCopy(value: string) {
  await copyToClipboard(value, t('common.copiedValue', { value }))
}
</script>

<style scoped>
.site-marquee-viewport {
  mask-image: linear-gradient(to right, transparent 0%, black 24px, black calc(100% - 24px), transparent 100%);
  -webkit-mask-image: linear-gradient(
    to right,
    transparent 0%,
    black 24px,
    black calc(100% - 24px),
    transparent 100%
  );
}

.site-marquee-track {
  animation: site-marquee-scroll var(--marquee-duration, 28s) linear infinite;
  will-change: transform;
}

/* 鼠标悬停或键盘聚焦在公告条任意位置时立即暂停滚动，便于阅读与点击复制 */
.site-marquee-banner:hover .site-marquee-track,
.site-marquee-banner:focus-within .site-marquee-track {
  animation-play-state: paused;
}

@keyframes site-marquee-scroll {
  0% {
    transform: translate3d(0, 0, 0);
  }
  100% {
    transform: translate3d(-50%, 0, 0);
  }
}

@media (prefers-reduced-motion: reduce) {
  .site-marquee-track {
    animation: none;
  }
}
</style>
