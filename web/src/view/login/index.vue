<template>
  <div
    id="userLayout"
    class="na-auth-page"
  >
    <section
      class="na-auth-visual"
      :aria-label="`${brandingStore.systemName}登录背景`"
    >
      <div class="na-auth-visual-base" aria-hidden="true">
        <span class="base-glow base-glow--primary" />
        <span class="base-glow base-glow--cyan" />
        <span class="base-glow base-glow--violet" />
        <span class="base-grid" />
        <span class="base-orbit base-orbit--outer" />
        <span class="base-orbit base-orbit--inner" />
        <span class="base-horizon" />
      </div>
      <img
        v-if="activeBackgroundUrl"
        ref="bgImageRef"
        :src="activeBackgroundUrl"
        alt=""
        class="na-auth-bg-image"
        :class="{ 'is-loaded': backgroundLoaded }"
        @load="handleBackgroundLoad"
        @error="handleBackgroundError"
      />
      <WaterRippleCanvas
        ref="waterRippleRef"
        :image-el="bgImageRef"
        :image-version="backgroundVersion"
        :ready="backgroundLoaded"
      />
      <div class="na-auth-bg-scrim" aria-hidden="true" />
      <a class="na-auth-brand" href="#/login" :aria-label="`${brandingStore.systemName}登录页`">
        <Logo :size="2" />
        <span>{{ brandingStore.systemName }}</span>
      </a>
    </section>

    <main
      ref="authMainRef"
      class="na-auth-main"
      @pointerdown="handleMainRipple"
    >
      <div class="na-main-ripple-layer" aria-hidden="true">
        <span
          v-for="ripple in mainRipples"
          :key="ripple.id"
          class="na-surface-ripple"
          :style="{ left: `${ripple.x}px`, top: `${ripple.y}px` }"
          @animationend="removeMainRipple(ripple.id)"
        />
      </div>
      <div class="na-auth-panel-shell">
        <div class="na-auth-panel-aura" aria-hidden="true" />
        <section class="na-auth-panel" aria-labelledby="login-title">
          <div class="na-auth-panel-inner">
            <div class="na-auth-heading">
              <span class="na-auth-logo">
                <Logo :size="2.5" />
              </span>
              <h1 id="login-title">登录{{ brandingStore.systemName }}</h1>
            </div>
            <el-form
              ref="loginForm"
              :model="loginFormData"
              :rules="rules"
              :validate-on-rule-change="false"
              label-position="top"
              class="na-auth-form"
              @keyup.enter="submitForm"
            >
              <el-form-item label="用户名或邮箱" prop="username">
                <el-input
                  v-model="loginFormData.username"
                  size="large"
                  placeholder="请输入用户名或邮箱"
                  autocomplete="username"
                />
              </el-form-item>
              <el-form-item label="密码" prop="password">
                <el-input
                  v-model="loginFormData.password"
                  show-password
                  size="large"
                  type="password"
                  placeholder="请输入密码"
                  autocomplete="current-password"
                />
              </el-form-item>
              <el-form-item
                v-if="loginFormData.openCaptcha"
                label="验证码"
                prop="captcha"
              >
                <div class="na-captcha-row">
                  <el-input
                    v-model="loginFormData.captcha"
                    placeholder="请输入验证码"
                    size="large"
                    inputmode="numeric"
                    :maxlength="captchaRequiredLength"
                    autocomplete="off"
                  />
                  <button type="button" class="na-captcha" aria-label="刷新验证码" @click="loginVerify()">
                    <img
                      v-if="picPath"
                      :src="picPath"
                      alt="登录验证码"
                    />
                  </button>
                </div>
              </el-form-item>
              <el-form-item class="na-submit-item">
                <el-button
                  class="na-login-button"
                  type="primary"
                  size="large"
                  :loading="submitting"
                  @pointerdown="handleButtonRipple"
                  @click="submitForm"
                >
                  <span class="na-btn-ripple-layer" aria-hidden="true">
                    <span
                      v-for="ripple in buttonRipples"
                      :key="ripple.id"
                      class="na-btn-ripple"
                      :style="{ left: `${ripple.x}px`, top: `${ripple.y}px`, width: `${ripple.size}px`, height: `${ripple.size}px` }"
                      @animationend="removeButtonRipple(ripple.id)"
                    />
                  </span>
                  <span class="na-btn-label">登录</span>
                </el-button>
              </el-form-item>
              <el-form-item v-if="isDev">
                <el-button
                  class="na-login-button"
                  size="large"
                  @click="checkInit"
                >前往初始化</el-button>
              </el-form-item>
            </el-form>
          </div>
        </section>
      </div>
    </main>
  </div>
</template>

<script setup>
import { captcha } from '@/api/user'
import { checkDB } from '@/api/initdb'
import { computed, nextTick, onMounted, reactive, ref } from 'vue'
import { ElMessage } from 'element-plus'
import { useRouter } from 'vue-router'
import { useUserStore } from '@/pinia/modules/user'
import { useBrandingStore } from '@/pinia'
import Logo from '@/components/logo/index.vue'
import WaterRippleCanvas from './components/WaterRippleCanvas.vue'
import { isDev } from '@/utils/env.js'
import { getCurrentLoginBackground } from '@/api/systemSettings'
import defaultBackground from '@/assets/login_background.jpg'

defineOptions({
  name: 'Login'
})

const BG_CACHE_KEY = 'maa_login_background_cache_v1'
const BG_EXPIRY_BUFFER_MS = 5 * 60 * 1000

const router = useRouter()
const brandingStore = useBrandingStore()

const extractMediaKey = (url) => {
  if (!url) return ''
  try {
    const parsed = new URL(url, window.location.origin)
    return parsed.searchParams.get('key') || parsed.pathname
  } catch {
    return url
  }
}

const extractTokenExpiryMs = (url) => {
  try {
    const parsed = new URL(url, window.location.origin)
    const token = parsed.searchParams.get('token')
    if (!token) return Date.now() + 30 * 60 * 1000
    const parts = token.split('.')
    if (parts.length < 2) return Date.now() + 30 * 60 * 1000
    const base64 = parts[1].replace(/-/g, '+').replace(/_/g, '/')
    const payload = JSON.parse(atob(base64))
    if (payload?.exp) return Number(payload.exp) * 1000
  } catch {
    // Fallback to short TTL if token is opaque
  }
  return Date.now() + 30 * 60 * 1000
}

const readCachedBackground = () => {
  try {
    const raw = window.localStorage.getItem(BG_CACHE_KEY)
    if (!raw) return null
    const parsed = JSON.parse(raw)
    if (parsed?.url && Number(parsed.expiresAt || 0) > Date.now() + BG_EXPIRY_BUFFER_MS) {
      return parsed
    }
  } catch {
    // Ignore storage errors
  }
  return null
}

const writeCachedBackground = (url) => {
  try {
    if (!url) {
      window.localStorage.removeItem(BG_CACHE_KEY)
      return
    }
    window.localStorage.setItem(
      BG_CACHE_KEY,
      JSON.stringify({
        key: extractMediaKey(url),
        url,
        expiresAt: extractTokenExpiryMs(url)
      })
    )
  } catch {
    // Ignore storage quota errors
  }
}

const cachedBg = readCachedBackground()
const loginBackgroundUrl = ref(cachedBg?.url || '')
const latestServerBackgroundUrl = ref('')
const useDefaultFallback = ref(false)
const backgroundLoaded = ref(false)
const backgroundVersion = ref(0)
const bgImageRef = ref(null)
const waterRippleRef = ref(null)
const authMainRef = ref(null)

let rippleSeed = 0
const mainRipples = ref([])
const buttonRipples = ref([])

const isReducedMotion = () =>
  typeof window !== 'undefined' &&
  typeof window.matchMedia === 'function' &&
  window.matchMedia('(prefers-reduced-motion: reduce)').matches

const handleMainRipple = (event) => {
  if (isReducedMotion()) return
  const mainEl = authMainRef.value
  if (!mainEl) return
  if (event.target?.closest?.('.na-auth-panel-shell')) return

  const rect = mainEl.getBoundingClientRect()
  const id = ++rippleSeed
  mainRipples.value.push({
    id,
    x: event.clientX - rect.left,
    y: event.clientY - rect.top
  })
  if (mainRipples.value.length > 8) {
    mainRipples.value.shift()
  }
}

const removeMainRipple = (id) => {
  mainRipples.value = mainRipples.value.filter((item) => item.id !== id)
}

const handleButtonRipple = (event) => {
  if (isReducedMotion()) return
  const btnEl = event.currentTarget
  if (!btnEl) return
  const rect = btnEl.getBoundingClientRect()
  const size = Math.max(rect.width, rect.height) * 1.4
  const id = ++rippleSeed
  buttonRipples.value.push({
    id,
    x: event.clientX - rect.left,
    y: event.clientY - rect.top,
    size
  })
  if (buttonRipples.value.length > 6) {
    buttonRipples.value.shift()
  }
  waterRippleRef.value?.triggerDrop(0.86, 0.5, 3.4, 0.34)
}

const removeButtonRipple = (id) => {
  buttonRipples.value = buttonRipples.value.filter((item) => item.id !== id)
}

const activeBackgroundUrl = computed(() => {
  if (loginBackgroundUrl.value) return loginBackgroundUrl.value
  if (useDefaultFallback.value) return defaultBackground
  return ''
})

const handleBackgroundLoad = () => {
  backgroundLoaded.value = true
  backgroundVersion.value += 1
}

const handleBackgroundError = () => {
  // If a cached signed URL expired or broke, retry once with the fresh server URL.
  if (
    latestServerBackgroundUrl.value &&
    loginBackgroundUrl.value !== latestServerBackgroundUrl.value
  ) {
    backgroundLoaded.value = false
    loginBackgroundUrl.value = latestServerBackgroundUrl.value
    writeCachedBackground(latestServerBackgroundUrl.value)
    return
  }
  writeCachedBackground('')
  loginBackgroundUrl.value = ''
  useDefaultFallback.value = true
}

const loadLoginBackground = async () => {
  try {
    const res = await getCurrentLoginBackground()
    const url = res.code === 0 ? (res.data?.url || '') : ''
    latestServerBackgroundUrl.value = url
    if (!url) {
      writeCachedBackground('')
      loginBackgroundUrl.value = ''
      useDefaultFallback.value = true
      return
    }
    const freshKey = extractMediaKey(url)
    const currentKey = extractMediaKey(loginBackgroundUrl.value)
    // Only swap URL when no background is set yet or admin switched to a different uploaded image.
    if (!loginBackgroundUrl.value || freshKey !== currentKey) {
      backgroundLoaded.value = false
      loginBackgroundUrl.value = url
      useDefaultFallback.value = false
      writeCachedBackground(url)
    }
  } catch {
    if (!loginBackgroundUrl.value) {
      useDefaultFallback.value = true
    }
  }
}

onMounted(() => {
  loadLoginBackground()
  brandingStore.loadBranding()
  nextTick(() => {
    const imgEl = bgImageRef.value
    if (imgEl && imgEl.complete && imgEl.naturalWidth > 0 && !backgroundLoaded.value) {
      handleBackgroundLoad()
    }
  })
})

const captchaRequiredLength = ref(6)

const checkUsername = (rule, value, callback) => {
  const identifier = String(value || '').trim()
  if (!identifier) {
    return callback(new Error('请输入用户名或邮箱'))
  }
  callback()
}

const checkPassword = (rule, value, callback) => {
  if (value.length < 6) {
    return callback(new Error('请输入正确的密码'))
  } else {
    callback()
  }
}

const checkCaptcha = (rule, value, callback) => {
  if (!loginFormData.openCaptcha) {
    return callback()
  }
  const sanitizedValue = (value || '').replace(/\s+/g, '')
  if (!sanitizedValue) {
    return callback(new Error('请输入验证码'))
  }
  if (!/^\d+$/.test(sanitizedValue)) {
    return callback(new Error('验证码须为数字'))
  }
  if (sanitizedValue.length !== captchaRequiredLength.value) {
    return callback(
      new Error(`请输入${captchaRequiredLength.value}位数字验证码`)
    )
  }
  if (sanitizedValue !== value) {
    loginFormData.captcha = sanitizedValue
  }
  callback()
}

const loginVerify = async () => {
  try {
    const ele = await captcha()
    captchaRequiredLength.value = Number(ele.data?.captchaLength) || 0
    picPath.value = ele.data?.picPath || ''
    loginFormData.captcha = ''
    loginFormData.captchaId = ele.data?.captchaId || ''
    loginFormData.openCaptcha = Boolean(ele.data?.openCaptcha)
  } catch {
    loginFormData.captcha = ''
    loginFormData.captchaId = ''
    loginFormData.openCaptcha = false
    picPath.value = ''
  }
}
loginVerify()

const loginForm = ref(null)
const submitting = ref(false)
const picPath = ref('')
const loginFormData = reactive({
  username: 'admin',
  password: '',
  captcha: '',
  captchaId: '',
  openCaptcha: false
})
const rules = reactive({
  username: [{ validator: checkUsername, trigger: 'blur' }],
  password: [{ validator: checkPassword, trigger: 'blur' }],
  captcha: [{ validator: checkCaptcha, trigger: 'blur' }]
})

const userStore = useUserStore()
const login = async () => {
  return await userStore.LoginIn(loginFormData)
}

const submitForm = () => {
  loginForm.value.validate(async (v) => {
    if (!v) {
      ElMessage({
        type: 'error',
        message: '请正确填写登录信息',
        showClose: true,
        grouping: true
      })
      return false
    }

    submitting.value = true
    const flag = await login()
    submitting.value = false

    if (!flag) {
      await loginVerify()
      return false
    }

    return true
  })
}

const checkInit = async () => {
  const res = await checkDB()
  if (res.code === 0) {
    if (res.data?.needInit) {
      userStore.NeedInit()
      await router.push({ name: 'Init' })
    } else {
      ElMessage({
        type: 'info',
        message: '已配置数据库信息，无法初始化'
      })
    }
  }
}
</script>

<style scoped lang="scss">
.na-auth-page {
  display: grid;
  grid-template-columns: minmax(0, 1fr) clamp(500px, 38vw, 640px);
  width: 100%;
  height: 100%;
  overflow: hidden;
  background: var(--na-background);
  color: var(--na-foreground);
}

.na-auth-visual {
  position: relative;
  min-width: 0;
  min-height: 0;
  overflow: hidden;
  background-color: #0b0d13;
}

/* 背景图就绪前的品牌底图：深空渐变 + 主题色光晕 + 细网格与轨道线 */
.na-auth-visual-base {
  position: absolute;
  inset: 0;
  z-index: 0;
  overflow: hidden;
  background:
    radial-gradient(120% 90% at 18% 12%, rgb(109 93 251 / 20%), transparent 55%),
    radial-gradient(110% 80% at 85% 88%, rgb(14 165 233 / 13%), transparent 58%),
    linear-gradient(158deg, #101427 0%, #0c0f1d 46%, #0a0c16 100%);
}

.base-glow {
  position: absolute;
  border-radius: 50%;
  filter: blur(72px);
  opacity: 0.5;
  will-change: transform;
}

.base-glow--primary {
  top: -14%;
  left: -10%;
  width: 56%;
  aspect-ratio: 1;
  background: radial-gradient(circle, color-mix(in srgb, var(--na-primary) 52%, transparent), transparent 68%);
  animation: auth-base-drift-a 16s ease-in-out infinite alternate;
}

.base-glow--cyan {
  right: -16%;
  bottom: -18%;
  width: 62%;
  aspect-ratio: 1;
  background: radial-gradient(circle, rgb(56 189 248 / 30%), transparent 66%);
  animation: auth-base-drift-b 20s ease-in-out infinite alternate;
}

.base-glow--violet {
  top: 38%;
  left: 34%;
  width: 40%;
  aspect-ratio: 1;
  background: radial-gradient(circle, rgb(168 85 247 / 22%), transparent 64%);
  animation: auth-base-drift-a 24s ease-in-out infinite alternate-reverse;
}

.base-grid {
  position: absolute;
  inset: 0;
  background-image:
    linear-gradient(rgb(148 163 184 / 7%) 1px, transparent 1px),
    linear-gradient(90deg, rgb(148 163 184 / 7%) 1px, transparent 1px);
  background-size: 56px 56px;
  mask-image: radial-gradient(90% 80% at 50% 42%, #000 30%, transparent 78%);
  -webkit-mask-image: radial-gradient(90% 80% at 50% 42%, #000 30%, transparent 78%);
}

.base-orbit {
  position: absolute;
  top: 50%;
  left: 50%;
  border: 1px solid rgb(148 163 184 / 14%);
  border-radius: 50%;
  transform: translate(-50%, -50%);
}

.base-orbit--outer {
  width: min(78%, 720px);
  aspect-ratio: 1;
  border-style: dashed;
  animation: auth-base-spin 90s linear infinite;
}

.base-orbit--inner {
  width: min(52%, 470px);
  aspect-ratio: 1;
  border-color: color-mix(in srgb, var(--na-primary) 26%, transparent);
  box-shadow: 0 0 42px -18px color-mix(in srgb, var(--na-primary) 55%, transparent) inset;
}

.base-orbit--inner::after {
  content: '';
  position: absolute;
  top: -4px;
  left: 50%;
  width: 8px;
  height: 8px;
  border-radius: 50%;
  background: color-mix(in srgb, var(--na-primary) 82%, #fff);
  box-shadow: 0 0 14px 2px color-mix(in srgb, var(--na-primary) 65%, transparent);
}

.base-orbit--inner {
  animation: auth-base-spin 42s linear infinite reverse;
}

.base-horizon {
  position: absolute;
  inset: auto 0 0;
  height: 34%;
  background: linear-gradient(to top, rgb(8 10 18 / 78%), transparent);
}

@keyframes auth-base-drift-a {
  from { transform: translate3d(0, 0, 0) scale(1); }
  to { transform: translate3d(5%, 7%, 0) scale(1.12); }
}

@keyframes auth-base-drift-b {
  from { transform: translate3d(0, 0, 0) scale(1.06); }
  to { transform: translate3d(-6%, -5%, 0) scale(0.94); }
}

@keyframes auth-base-spin {
  from { transform: translate(-50%, -50%) rotate(0deg); }
  to { transform: translate(-50%, -50%) rotate(360deg); }
}

@media (prefers-reduced-motion: reduce) {
  .base-glow,
  .base-orbit {
    animation: none;
  }
}

.na-auth-bg-image {
  position: absolute;
  inset: 0;
  z-index: 1;
  width: 100%;
  height: 100%;
  object-fit: cover;
  object-position: center;
  opacity: 0;
  transition: opacity 420ms ease;

  &.is-loaded {
    opacity: 1;
  }
}

.na-auth-bg-scrim {
  position: absolute;
  z-index: 2;
  inset: 0;
  background: linear-gradient(rgb(9 9 11 / 10%), rgb(9 9 11 / 24%));
  pointer-events: none;
}

.na-auth-brand {
  position: absolute;
  z-index: 3;
  top: 24px;
  left: 26px;
  display: inline-flex;
  align-items: center;
  gap: 10px;
  padding: 7px 14px 7px 9px;
  border: 1px solid rgb(255 255 255 / 20%);
  border-radius: 13px;
  background: rgb(15 23 42 / 48%);
  backdrop-filter: blur(12px) saturate(150%);
  -webkit-backdrop-filter: blur(12px) saturate(150%);
  box-shadow: 0 8px 24px rgb(15 23 42 / 22%);
  color: #fff;
  font-size: 15px;
  font-weight: 650;
  letter-spacing: -.01em;
  text-shadow: 0 1px 3px rgb(0 0 0 / 35%);
}

.na-auth-brand-image { width: 32px; height: 32px; border-radius: 8px; object-fit: contain; }

.na-auth-main {
  position: relative;
  overflow: hidden;
  display: flex;
  align-items: center;
  justify-content: center;
  width: 100%;
  height: 100%;
  min-width: 0;
  padding: 48px 44px;
  border-left: 1px solid var(--na-border);
  background: var(--na-background);
}

.na-main-ripple-layer {
  position: absolute;
  inset: 0;
  z-index: 0;
  overflow: hidden;
  pointer-events: none;
}

.na-surface-ripple {
  position: absolute;
  width: 176px;
  height: 176px;
  border: 1px solid color-mix(in srgb, var(--na-primary) 32%, transparent);
  border-radius: 999px;
  box-shadow:
    0 0 0 8px color-mix(in srgb, var(--na-primary) 7%, transparent),
    inset 0 0 12px color-mix(in srgb, var(--na-primary) 10%, transparent);
  opacity: 0;
  transform: translate(-50%, -50%) scale(0.16);
  animation: auth-surface-ripple 820ms cubic-bezier(0.16, 1, 0.3, 1) forwards;
  will-change: transform, opacity;
}

@keyframes auth-surface-ripple {
  0% {
    opacity: 0.48;
    transform: translate(-50%, -50%) scale(0.16);
  }
  65% {
    opacity: 0.2;
  }
  100% {
    opacity: 0;
    transform: translate(-50%, -50%) scale(1.12);
  }
}

.na-auth-panel-shell {
  position: relative;
  z-index: 1;
  width: min(100%, 500px);
  border-radius: 24px;
  isolation: isolate;
}

.na-auth-panel-aura {
  position: absolute;
  inset: -4px;
  z-index: 0;
  overflow: hidden;
  border-radius: 26px;
  opacity: 0.42;
  filter: blur(20px);
  pointer-events: none;
  transition: opacity 280ms ease, filter 280ms ease;

  &::before {
    position: absolute;
    top: 50%;
    left: 50%;
    width: 220%;
    aspect-ratio: 1;
    background: conic-gradient(
      from 0deg,
      var(--na-primary) 0deg,
      #38bdf8 55deg,
      #10b981 115deg,
      #f59e0b 175deg,
      #f43f5e 235deg,
      #a855f7 300deg,
      var(--na-primary) 360deg
    );
    content: '';
    transform: translate(-50%, -50%) rotate(0deg);
    animation: auth-stream-spin 6.5s linear infinite;
    will-change: transform;
  }
}

.na-auth-panel-shell:hover .na-auth-panel-aura,
.na-auth-panel-shell:focus-within .na-auth-panel-aura {
  opacity: 0.68;
  filter: blur(24px);
}

:global(html.dark) .na-auth-panel-aura {
  opacity: 0.56;
}

:global(html.dark) .na-auth-panel-shell:hover .na-auth-panel-aura,
:global(html.dark) .na-auth-panel-shell:focus-within .na-auth-panel-aura {
  opacity: 0.82;
}

.na-auth-panel {
  position: relative;
  z-index: 1;
  width: 100%;
  overflow: hidden;
  padding: 2.5px;
  border-radius: 22px;
  background: color-mix(in srgb, var(--na-border) 60%, transparent);
  box-shadow: var(--na-shadow-md);

  /* Primary prismatic flowing light ribbon */
  &::before {
    position: absolute;
    top: 50%;
    left: 50%;
    z-index: 0;
    width: 220%;
    aspect-ratio: 1;
    background: conic-gradient(
      from 0deg,
      transparent 0deg,
      var(--na-primary) 32deg,
      #38bdf8 86deg,
      #34d399 140deg,
      transparent 176deg,
      transparent 192deg,
      #f59e0b 228deg,
      #f43f5e 282deg,
      #a855f7 334deg,
      transparent 360deg
    );
    content: '';
    transform: translate(-50%, -50%) rotate(0deg);
    animation: auth-stream-spin 5.4s linear infinite;
    will-change: transform;
  }

  /* Secondary counter-flowing specular highlight */
  &::after {
    position: absolute;
    top: 50%;
    left: 50%;
    z-index: 0;
    width: 220%;
    aspect-ratio: 1;
    background: conic-gradient(
      from 180deg,
      transparent 0deg,
      rgb(255 255 255 / 72%) 14deg,
      transparent 44deg,
      transparent 180deg,
      rgb(255 255 255 / 62%) 196deg,
      transparent 224deg,
      transparent 360deg
    );
    content: '';
    opacity: 0.72;
    transform: translate(-50%, -50%) rotate(0deg);
    animation: auth-stream-spin 5.4s linear infinite;
    will-change: transform;
  }
}

.na-auth-panel-inner {
  position: relative;
  z-index: 1;
  padding: 44px 42px 38px;
  border-radius: 19.5px;
  background: var(--na-card);
}

@keyframes auth-stream-spin {
  from {
    transform: translate(-50%, -50%) rotate(0deg);
  }
  to {
    transform: translate(-50%, -50%) rotate(360deg);
  }
}

.na-auth-heading { margin-bottom: 32px; text-align: center; }

.na-auth-logo {
  display: grid;
  place-items: center;
  width: 58px;
  height: 58px;
  margin: 0 auto 18px;
  border: 1px solid var(--na-border);
  border-radius: 15px;
  background: var(--na-card);
  box-shadow: var(--na-shadow-sm);
}

.na-auth-logo > img { width: 40px; height: 40px; object-fit: contain; }
.na-auth-heading h1 { margin: 0; color: var(--na-foreground); font-size: 25px; font-weight: 680; letter-spacing: -.025em; }
.na-auth-heading p { margin: 8px 0 0; color: var(--na-muted-foreground); font-size: 13px; }
.na-auth-form :deep(.el-form-item) { margin-bottom: 22px; }
.na-auth-form :deep(.el-form-item__label) { padding-bottom: 8px; font-size: 13.5px; }
.na-auth-form :deep(.el-input__wrapper) { min-height: 48px; }
.na-auth-form :deep(.el-input__inner) { font-size: 14px; }
.na-captcha-row { display: grid; grid-template-columns: 1fr 140px; gap: 12px; width: 100%; }
.na-captcha {
  overflow: hidden;
  height: 48px;
  padding: 0;
  border: 1px solid var(--na-input);
  border-radius: var(--na-radius-sm);
  background: var(--na-muted);
}
.na-captcha img { width: 100%; height: 100%; object-fit: cover; }
.na-submit-item { margin-top: 10px; margin-bottom: 0 !important; }
.na-login-button {
  position: relative;
  overflow: hidden;
  width: 100%;
  min-height: 48px;
  font-size: 15px;
}

.na-btn-ripple-layer {
  position: absolute;
  inset: 0;
  z-index: 0;
  overflow: hidden;
  border-radius: inherit;
  pointer-events: none;
}

.na-btn-ripple {
  position: absolute;
  border-radius: 999px;
  background: radial-gradient(
    circle,
    rgb(255 255 255 / 44%) 0%,
    rgb(255 255 255 / 22%) 46%,
    rgb(255 255 255 / 0%) 72%
  );
  opacity: 0;
  transform: translate(-50%, -50%) scale(0.08);
  animation: auth-btn-ripple 680ms cubic-bezier(0.16, 1, 0.3, 1) forwards;
  will-change: transform, opacity;
}

.na-btn-label {
  position: relative;
  z-index: 1;
}

@keyframes auth-btn-ripple {
  0% {
    opacity: 0.9;
    transform: translate(-50%, -50%) scale(0.08);
  }
  100% {
    opacity: 0;
    transform: translate(-50%, -50%) scale(1.18);
  }
}

@media (max-width: 1100px) {
  .na-auth-page {
    grid-template-columns: minmax(0, 1fr) clamp(460px, 44vw, 540px);
  }
  .na-auth-main { padding: 36px 30px; }
  .na-auth-panel-inner { padding: 36px 32px 30px; }
}

@media (max-width: 800px) {
  .na-auth-page {
    grid-template-columns: minmax(0, 1fr);
    grid-template-rows: clamp(150px, 26vh, 190px) minmax(0, 1fr);
    height: auto;
    min-height: 100%;
    overflow-x: hidden;
    overflow-y: auto;
  }
  .na-auth-brand { top: 20px; left: 20px; }
  .na-auth-main {
    min-height: calc(100vh - 190px);
    height: auto;
    padding: 28px 20px;
    border-top: 1px solid var(--na-border);
    border-left: 0;
  }
  .na-auth-panel-inner { padding: 28px 22px 24px; }
}

@media (max-width: 480px) {
  .na-auth-main { padding: 22px 14px; }
  .na-auth-panel-inner { padding: 24px 18px 20px; }
  .na-captcha-row { grid-template-columns: 1fr 112px; }
}

@media (prefers-reduced-motion: reduce) {
  .na-auth-panel-aura::before,
  .na-auth-panel::before,
  .na-auth-panel::after,
  .na-surface-ripple,
  .na-btn-ripple {
    animation: none !important;
  }
}
</style>
