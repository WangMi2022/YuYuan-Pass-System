<template>
  <section class="na-filter-bar" :aria-label="label">
    <slot />
  </section>
</template>

<script setup>
defineOptions({ name: 'AppFilterBar' })

defineProps({
  label: { type: String, default: '筛选条件' }
})
</script>
