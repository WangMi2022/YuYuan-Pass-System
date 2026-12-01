<template>
  <section class="na-sidebar-tip" aria-label="工作区快捷提示">
    <div class="na-sidebar-tip__head">
      <span class="na-sidebar-tip__badge" aria-hidden="true">
        <svg viewBox="0 0 20 20" fill="none">
          <circle cx="10" cy="10" r="7.2" stroke="currentColor" stroke-width="1.5" opacity=".32" />
          <circle cx="10" cy="10" r="3.4" stroke="currentColor" stroke-width="1.6" />
          <circle cx="10" cy="2.8" r="1.4" fill="currentColor" />
        </svg>
      </span>
      <strong>资产管理小贴士</strong>
    </div>
    <p>定期核对资产状态，按 <kbd>Ctrl K</kbd> 快速直达模块。</p>
  </section>
</template>

<script setup>
defineOptions({ name: 'SidebarTipCard' })
</script>

<style scoped lang="scss">
.na-sidebar-tip {
  position: absolute;
  right: 10px;
  bottom: 52px;
  left: 10px;
  padding: 11px 12px;
  border: 1px solid color-mix(in srgb, var(--na-primary) 18%, var(--sidebar-line));
  border-radius: var(--na-radius-sm);
  background: color-mix(in srgb, var(--na-primary) 6%, var(--sidebar-shell));
  color: var(--sidebar-text-strong);
}

.na-sidebar-tip__head {
  display: flex;
  align-items: center;
  gap: 7px;
}

.na-sidebar-tip__badge {
  display: grid;
  flex: 0 0 22px;
  width: 22px;
  height: 22px;
  place-items: center;
  border-radius: 6px;
  background: var(--na-primary-soft);
  color: var(--na-primary);

  svg {
    width: 14px;
    height: 14px;
  }
}

.na-sidebar-tip strong {
  font-size: 11.5px;
  font-weight: 650;
  line-height: 1.3;
}

.na-sidebar-tip p {
  margin: 6px 0 0;
  color: var(--sidebar-text);
  font-size: 10.5px;
  line-height: 1.5;
}

.na-sidebar-tip kbd {
  display: inline-block;
  padding: 0 4px;
  border: 1px solid var(--sidebar-line);
  border-radius: 4px;
  background: var(--na-card);
  color: var(--na-foreground);
  font: 600 9.5px/1.4 var(--na-font-mono);
}

@media (max-height: 680px) {
  .na-sidebar-tip { display: none; }
}
</style>
