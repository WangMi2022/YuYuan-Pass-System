<template>
  <header class="na-page-header" :aria-labelledby="headingId">
    <div class="na-page-header__copy">
      <div class="na-page-header__title-row">
        <h1 :id="headingId" class="na-page-title">{{ title }}</h1>
        <span
          v-if="statusText"
          class="na-live-pill"
          :class="statusToneClass"
          aria-live="polite"
        >
          <i aria-hidden="true" />
          {{ statusText }}
        </span>
        <slot name="badge" />
      </div>
      <p v-if="description || $slots.description" class="na-page-description">
        <slot name="description">{{ description }}</slot>
      </p>
    </div>
    <div v-if="$slots.actions" class="na-page-actions">
      <slot name="actions" />
    </div>
  </header>
</template>

<script setup>
import { computed, useId } from 'vue'

defineOptions({ name: 'AppPageHeader' })

const props = defineProps({
  title: { type: String, required: true },
  titleId: { type: String, default: '' },
  description: { type: String, default: '' },
  statusText: { type: String, default: '' },
  statusTone: { type: String, default: 'success' }
})

const generatedId = useId()
const headingId = computed(() => props.titleId || `page-title-${generatedId}`)
const statusToneClass = computed(() => {
  if (!props.statusTone || props.statusTone === 'success') return ''
  return `is-${props.statusTone}`
})
</script>

<style scoped lang="scss">
.na-page-header__copy {
  min-width: 0;
}

.na-page-header__title-row {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 10px;
}
</style>
