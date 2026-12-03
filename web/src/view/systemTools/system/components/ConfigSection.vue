<template>
  <div class="config-section">
    <header class="config-section__head">
      <span v-if="icon" class="config-section__icon" aria-hidden="true">
        <el-icon><component :is="icon" /></el-icon>
      </span>
      <div class="config-section__copy">
        <strong>{{ title }}</strong>
        <p v-if="description">{{ description }}</p>
      </div>
      <span
        v-if="statusText"
        class="config-section__badge"
        :class="`is-${statusTone}`"
      >
        <i aria-hidden="true" />{{ statusText }}
      </span>
    </header>
    <div class="config-section__body">
      <slot />
    </div>
    <footer v-if="$slots.footer" class="config-section__footer">
      <slot name="footer" />
    </footer>
  </div>
</template>

<script setup>
defineProps({
  title: { type: String, required: true },
  description: { type: String, default: '' },
  icon: { type: [Object, Function, String], default: null },
  statusText: { type: String, default: '' },
  statusTone: { type: String, default: 'info' }
})
</script>

<style lang="scss" scoped>
.config-section {
  min-width: 0;
  overflow: hidden;
  border: 1px solid var(--na-border);
  border-radius: 14px;
  background: var(--na-card);
}

.config-section__head {
  display: flex;
  align-items: center;
  gap: 12px;
  padding: 14px 18px;
  border-bottom: 1px solid color-mix(in srgb, var(--na-border) 72%, transparent);
  background: color-mix(in srgb, var(--na-surface-subtle) 65%, var(--na-card));
}

.config-section__icon {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 34px;
  height: 34px;
  flex: 0 0 auto;
  border-radius: 9px;
  background: var(--na-primary-soft);
  color: var(--na-primary);
  font-size: 16px;
}

.config-section__copy {
  flex: 1 1 auto;
  min-width: 0;
}

.config-section__copy strong {
  display: block;
  color: var(--na-foreground);
  font-size: 14px;
  font-weight: 650;
  line-height: 20px;
}

.config-section__copy p {
  margin: 2px 0 0;
  color: var(--na-muted-foreground);
  font-size: 12px;
  line-height: 18px;
}

.config-section__badge {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  flex: 0 0 auto;
  height: 24px;
  padding: 0 10px;
  border-radius: 999px;
  font-size: 12px;
  font-weight: 600;
  white-space: nowrap;
}

.config-section__badge i {
  width: 6px;
  height: 6px;
  border-radius: 50%;
  background: currentcolor;
}

.config-section__badge.is-success {
  background: var(--na-success-soft);
  color: var(--na-action-success);
}

.config-section__badge.is-warning {
  background: var(--na-warning-soft);
  color: var(--na-action-warning);
}

.config-section__badge.is-info {
  background: var(--na-muted);
  color: var(--na-muted-foreground);
}

.config-section__body {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(240px, 1fr));
  gap: 4px 20px;
  padding: 16px 18px 8px;
}

.config-section__body :deep(> .el-form-item) {
  min-width: 0;
  margin-bottom: 14px;
}

.config-section__body :deep(> .config-span-full) {
  grid-column: 1 / -1;
}

.config-section__footer {
  display: flex;
  align-items: center;
  justify-content: flex-end;
  gap: 10px;
  padding: 12px 18px;
  border-top: 1px solid color-mix(in srgb, var(--na-border) 72%, transparent);
  background: color-mix(in srgb, var(--na-surface-subtle) 45%, var(--na-card));
}

@media (max-width: 640px) {
  .config-section__body {
    grid-template-columns: minmax(0, 1fr);
  }

  .config-section__head {
    flex-wrap: wrap;
  }
}
</style>
