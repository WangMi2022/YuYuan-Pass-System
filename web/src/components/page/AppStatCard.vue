<template>
  <component
    :is="actionable ? 'button' : 'article'"
    class="na-stat-card"
    :class="[`is-${tone}`, { 'is-actionable': actionable }]"
    :type="actionable ? 'button' : undefined"
    :aria-label="actionable ? (actionLabel || label) : undefined"
    @click="actionable ? $emit('click', $event) : undefined"
  >
    <div class="na-stat-card__main">
      <div class="na-stat-card__body">
        <span class="na-stat-card__label">{{ label }}</span>
        <strong class="na-stat-card__value">
          <slot name="value">{{ value }}</slot>
        </strong>
        <small v-if="hint || $slots.hint" class="na-stat-card__hint">
          <slot name="hint">{{ hint }}</slot>
        </small>
      </div>
      <span v-if="icon || $slots.icon" class="na-stat-card__icon" aria-hidden="true">
        <slot name="icon">
          <el-icon><component :is="icon" /></el-icon>
        </slot>
      </span>
    </div>
    <div v-if="progress !== null" class="na-stat-card__progress" aria-hidden="true">
      <i :style="{ width: `${clampedProgress}%`, background: progressColor || undefined }" />
    </div>
  </component>
</template>

<script setup>
import { computed } from 'vue'

defineOptions({ name: 'AppStatCard' })

const props = defineProps({
  label: { type: String, required: true },
  value: { type: [String, Number], default: '—' },
  hint: { type: String, default: '' },
  icon: { type: [Object, Function], default: null },
  tone: { type: String, default: 'primary' },
  progress: { type: Number, default: null },
  progressColor: { type: String, default: '' },
  actionable: { type: Boolean, default: false },
  actionLabel: { type: String, default: '' }
})

defineEmits(['click'])

const clampedProgress = computed(() => {
  const numeric = Number(props.progress)
  if (!Number.isFinite(numeric)) return 0
  return Math.min(100, Math.max(0, numeric))
})
</script>

<style scoped lang="scss">
.na-stat-card {
  --stat-accent: var(--na-primary);
  --stat-soft: var(--na-primary-soft);

  position: relative;
  display: flex;
  flex-direction: column;
  justify-content: space-between;
  gap: 12px;
  min-width: 0;
  padding: 16px 18px;
  border: 1px solid var(--na-border);
  border-radius: var(--na-radius);
  background: var(--na-card);
  color: var(--na-foreground);
  box-shadow: var(--na-shadow-sm);
  text-align: left;
  transition:
    transform var(--na-duration-base) var(--na-ease-out),
    border-color var(--na-duration-base) var(--na-ease-out),
    box-shadow var(--na-duration-base) var(--na-ease-out);

  &.is-success {
    --stat-accent: var(--na-success);
    --stat-soft: var(--na-success-soft);
  }
  &.is-warning {
    --stat-accent: var(--na-warning);
    --stat-soft: var(--na-warning-soft);
  }
  &.is-danger {
    --stat-accent: var(--na-danger);
    --stat-soft: var(--na-danger-soft);
  }
  &.is-info {
    --stat-accent: var(--na-info);
    --stat-soft: var(--na-info-soft);
  }
  &.is-neutral {
    --stat-accent: var(--na-muted-foreground);
    --stat-soft: var(--na-muted);
  }
}

button.na-stat-card {
  width: 100%;
  font: inherit;
}

.na-stat-card.is-actionable {
  cursor: pointer;

  &:hover {
    transform: translateY(-2px);
    border-color: color-mix(in srgb, var(--stat-accent) 42%, var(--na-border));
    box-shadow: 0 10px 24px -8px color-mix(in srgb, var(--stat-accent) 22%, transparent);
  }

  &:active {
    transform: translateY(0);
  }
}

.na-stat-card__main {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 12px;
  min-width: 0;
}

.na-stat-card__body {
  display: flex;
  flex: 1;
  min-width: 0;
  flex-direction: column;
  gap: 4px;
}

.na-stat-card__label {
  color: var(--na-muted-foreground);
  font-size: 12px;
  font-weight: 550;
}

.na-stat-card__value {
  color: var(--na-foreground);
  font-size: 24px;
  font-weight: 700;
  font-variant-numeric: tabular-nums;
  letter-spacing: -0.02em;
  line-height: 1.2;
}

.na-stat-card__hint {
  overflow: hidden;
  color: var(--na-muted-foreground);
  font-size: 11.5px;
  line-height: 1.4;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.na-stat-card__icon {
  display: grid;
  flex: 0 0 40px;
  width: 40px;
  height: 40px;
  place-items: center;
  border: 1px solid color-mix(in srgb, var(--stat-accent) 18%, transparent);
  border-radius: 10px;
  background: var(--stat-soft);
  color: var(--stat-accent);
  font-size: 19px;
}

.na-stat-card__progress {
  height: 5px;
  overflow: hidden;
  border-radius: 999px;
  background: var(--na-muted);

  > i {
    display: block;
    height: 100%;
    border-radius: inherit;
    background: var(--stat-accent);
    transition: width 420ms var(--na-ease-out);
  }
}
</style>
