<template>
  <div class="relative min-h-screen bg-[#F6F8FD] dark:bg-dark-950">
    <!-- 浅色模式顶部极淡冰蓝/香芋紫环境光晕（深色模式隐藏，保持原版炭黑） -->
    <div class="dragonfly-light-ambient pointer-events-none fixed inset-0 z-0 dark:hidden"></div>

    <!-- Sidebar -->
    <AppSidebar />

    <!-- Main Content Area -->
    <div
      class="relative z-10 min-h-screen transition-all duration-200"
      :class="[sidebarCollapsed ? 'lg:ml-[72px]' : 'lg:ml-64']"
    >
      <!-- Top Sticky Area: 站点滚动公告条 + 顶部导航栏 -->
      <div class="sticky top-0 z-30">
        <SiteMarqueeBanner />
        <AppHeader />
      </div>

      <!-- Main Content -->
      <main class="mx-auto max-w-[1480px] p-4 md:p-6 lg:px-8 lg:py-7">
        <slot />
      </main>
    </div>
  </div>
</template>

<script setup lang="ts">
import '@/styles/onboarding.css'
import { computed, onMounted } from 'vue'
import { useAppStore } from '@/stores'
import { useAuthStore } from '@/stores/auth'
import { useOnboardingTour } from '@/composables/useOnboardingTour'
import { useOnboardingStore } from '@/stores/onboarding'
import AppSidebar from './AppSidebar.vue'
import AppHeader from './AppHeader.vue'
import SiteMarqueeBanner from './SiteMarqueeBanner.vue'

const appStore = useAppStore()
const authStore = useAuthStore()
const sidebarCollapsed = computed(() => appStore.sidebarCollapsed)
const isAdmin = computed(() => authStore.user?.role === 'admin')

const { replayTour } = useOnboardingTour({
  storageKey: isAdmin.value ? 'admin_guide' : 'user_guide',
  autoStart: true
})

const onboardingStore = useOnboardingStore()

onMounted(() => {
  onboardingStore.setReplayCallback(replayTour)
})

defineExpose({ replayTour })
</script>
