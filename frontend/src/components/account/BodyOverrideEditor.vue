<template>
  <section class="space-y-3 border-t border-gray-200 pt-4 dark:border-dark-600" data-testid="body-override-editor">
    <label class="flex cursor-pointer items-center justify-between gap-4">
      <span>
        <span class="input-label mb-0">{{ t('admin.accounts.bodyOverride.title') }}</span>
        <span class="mt-1 block text-xs text-gray-500 dark:text-gray-400">{{ t('admin.accounts.bodyOverride.hint') }}</span>
      </span>
      <input
        type="checkbox"
        :checked="enabled"
        :aria-label="t('admin.accounts.bodyOverride.title')"
        class="h-4 w-4 rounded border-gray-300 text-primary-600 focus:ring-primary-500"
        @change="emit('update:enabled', ($event.target as HTMLInputElement).checked)"
      />
    </label>
    <template v-if="enabled">
      <p class="rounded-lg bg-blue-50 p-3 text-xs text-blue-700 dark:bg-blue-900/20 dark:text-blue-300">
        {{ t('admin.accounts.bodyOverride.clientHint') }}
      </p>
      <label class="block">
        <span class="input-label">{{ t('admin.accounts.bodyOverride.jsonLabel') }}</span>
        <textarea
          :value="value"
          rows="9"
          spellcheck="false"
          class="input w-full font-mono text-sm"
          :aria-label="t('admin.accounts.bodyOverride.jsonLabel')"
          placeholder='{"system": [{"type": "text", "text": "额外的系统说明"}]}'
          @input="emit('update:value', ($event.target as HTMLTextAreaElement).value)"
        />
      </label>
      <p v-if="invalid" role="alert" class="text-xs text-red-600 dark:text-red-400">{{ t('admin.accounts.bodyOverride.invalid') }}</p>
      <p class="text-xs text-gray-500 dark:text-gray-400">{{ t('admin.accounts.bodyOverride.mergeHint') }}</p>
      <p class="text-xs text-gray-500 dark:text-gray-400">{{ t('admin.accounts.bodyOverride.sessionHint') }}</p>
    </template>
  </section>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { parseBodyOverride } from './bodyOverride'

const props = defineProps<{ enabled: boolean; value: string }>()
const emit = defineEmits<{
  (e: 'update:enabled', value: boolean): void
  (e: 'update:value', value: string): void
}>()
const { t } = useI18n()
const invalid = computed(() => {
  try { parseBodyOverride(props.value); return false } catch { return true }
})
</script>
