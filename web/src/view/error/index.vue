<template>
  <main class="na-error-page">
    <AmbientCanvas preset="aurora" intensity="subtle" />
    <section class="na-error-card">
      <img src="../../assets/404.png" alt="页面不存在" />
      <h1>页面不存在或暂无权限</h1>
      <p>
        常见问题为当前角色未分配该路由，如需使用请前往角色管理进行配置。
      </p>
      <el-button type="primary" @click="toDashboard">返回工作台</el-button>
    </section>
  </main>
</template>

<script setup>
import { useUserStore } from '@/pinia/modules/user'
import { useRouter } from 'vue-router'
import { emitter } from '@/utils/bus'
import AmbientCanvas from '@/components/three/AmbientCanvas.vue'

defineOptions({
  name: 'Error'
})

const userStore = useUserStore()
const router = useRouter()
const toDashboard = () => {
  try {
    router.push({ name: userStore.userInfo.authority.defaultRouter })
  } catch {
    emitter.emit('show-error', {
      code: '401',
      message: '检测到其他用户修改了路由权限，请重新登录',
      fn: () => {
        userStore.ClearStorage()
        router.push({ name: 'Login', replace: true })
      }
    })
  }
}
</script>

<style scoped lang="scss">
.na-error-page {
  position: relative;
  display: grid;
  place-items: center;
  width: 100%;
  min-height: 100%;
  overflow: hidden;
  padding: 24px;
  background: var(--na-background);
  color: var(--na-foreground);
}

.na-error-card {
  position: relative;
  z-index: 1;
  display: flex;
  align-items: center;
  flex-direction: column;
  width: min(100%, 560px);
  padding: 40px 36px;
  border: 1px solid var(--na-glass-border);
  border-radius: var(--na-radius-lg);
  background: var(--na-glass-bg);
  backdrop-filter: blur(16px);
  box-shadow: var(--na-shadow-md);
  text-align: center;
}

.na-error-card img { width: min(100%, 240px); margin-bottom: 20px; }
.na-error-card h1 { margin: 0; font-size: 22px; font-weight: 660; letter-spacing: -.015em; }
.na-error-card p { max-width: 440px; margin: 10px 0 24px; color: var(--na-muted-foreground); font-size: 13px; line-height: 1.7; }
</style>
