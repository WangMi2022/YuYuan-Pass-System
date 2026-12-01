<template>
  <div
    id="userLayout"
    class="na-auth-page"
  >
    <section
      class="na-auth-visual"
      :class="{ 'has-custom-bg': Boolean(loginBackgroundUrl) }"
      :style="loginPageStyle"
      :aria-label="`${brandingStore.systemName}登录视觉区`"
    >
      <LoginScene :overlay-mode="Boolean(loginBackgroundUrl)" />
      <a class="na-auth-brand" href="#/login" :aria-label="`${brandingStore.systemName}登录页`">
        <Logo :size="2" />
        <span>{{ brandingStore.systemName }}</span>
      </a>
      <div v-if="!loginBackgroundUrl" class="na-auth-showcase">
        <h2>企业资产与运营协同中心</h2>
        <p>将资产全生命周期台账、智能票据复核、文档协作与权限审计统一于同一条可追溯业务链路。</p>
        <div class="na-auth-pillars" aria-label="核心模块">
          <span>资产全生命周期</span>
          <span>发票识别与复核</span>
          <span>受控智能分析</span>
        </div>
      </div>
    </section>

    <main class="na-auth-main">
      <section class="na-auth-panel" aria-labelledby="login-title">
        <div>
          <div class="na-auth-heading">
            <span class="na-auth-logo">
              <Logo :size="2.5" />
            </span>
            <h1 id="login-title">登录{{ brandingStore.systemName }}</h1>
            <p v-if="brandingStore.subtitle" class="na-auth-subtitle">{{ brandingStore.subtitle }}</p>
            <p>使用用户名或绑定邮箱继续访问工作台</p>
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
                @click="submitForm"
              >登录</el-button>
            </el-form-item>
            <el-form-item v-if="isDev">
              <el-button
                class="na-login-button"
                size="large"
                @click="checkInit"
              >前往初始化</el-button>
            </el-form-item>
          </el-form>
          <p class="na-auth-security">
            登录会话采用 JWT 鉴权，账号权限由系统角色统一控制。
          </p>
        </div>
      </section>
    </main>
  </div>
</template>

<script setup>
import { captcha } from '@/api/user'
import { checkDB } from '@/api/initdb'
import { computed, onMounted, reactive, ref } from 'vue'
import { ElMessage } from 'element-plus'
import { useRouter } from 'vue-router'
import { useUserStore } from '@/pinia/modules/user'
import { useBrandingStore } from '@/pinia'
import Logo from '@/components/logo/index.vue'
import LoginScene from '@/components/three/LoginScene.vue'
import { isDev } from '@/utils/env.js'
import { getCurrentLoginBackground } from '@/api/systemSettings'

defineOptions({
  name: 'Login'
})

const router = useRouter()
const brandingStore = useBrandingStore()
const loginBackgroundUrl = ref('')
const loginPageStyle = computed(() => {
  if (!loginBackgroundUrl.value) return {}
  return {
    '--na-login-background-image': `url(${JSON.stringify(loginBackgroundUrl.value)})`
  }
})

const isImageReachable = (url) => new Promise((resolve) => {
  if (!url) {
    resolve(false)
    return
  }
  const image = new Image()
  image.onload = () => resolve(true)
  image.onerror = () => resolve(false)
  image.src = url
})

const loadLoginBackground = async () => {
  try {
    const res = await getCurrentLoginBackground()
    const url = res.code === 0 ? (res.data?.url || '') : ''
    loginBackgroundUrl.value = await isImageReachable(url) ? url : ''
  } catch {
    loginBackgroundUrl.value = ''
  }
}

onMounted(() => {
  loadLoginBackground()
  brandingStore.loadBranding()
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
        showClose: true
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
  grid-template-columns: minmax(0, 1fr) clamp(440px, 34vw, 520px);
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
  background:
    radial-gradient(circle at 26% 24%, color-mix(in srgb, var(--na-primary) 34%, transparent), transparent 52%),
    radial-gradient(circle at 76% 78%, color-mix(in srgb, var(--na-chart-2) 26%, transparent), transparent 48%),
    linear-gradient(145deg, #0b1020 0%, #11182d 52%, #0d1224 100%);
}

.na-auth-visual.has-custom-bg {
  background-color: #0b0d13;
  background-image: linear-gradient(rgb(11 13 19 / 18%), rgb(11 13 19 / 34%)), var(--na-login-background-image);
  background-position: center;
  background-size: cover;
}

.na-auth-brand {
  position: absolute;
  z-index: 2;
  top: 28px;
  left: 32px;
  display: inline-flex;
  align-items: center;
  gap: 10px;
  padding: 7px 14px 7px 9px;
  border: 1px solid rgb(255 255 255 / 14%);
  border-radius: var(--na-radius);
  background: rgb(15 23 42 / 36%);
  backdrop-filter: blur(12px);
  color: #fff;
  font-size: 15px;
  font-weight: 650;
  letter-spacing: -.01em;
  text-decoration: none;
  transition: background-color 180ms ease, border-color 180ms ease;

  &:hover {
    border-color: rgb(255 255 255 / 26%);
    background: rgb(15 23 42 / 52%);
  }
}

.na-auth-showcase {
  position: absolute;
  z-index: 2;
  right: 40px;
  bottom: 36px;
  left: 40px;
  max-width: 540px;
  padding: 20px 24px;
  border: 1px solid rgb(255 255 255 / 12%);
  border-radius: var(--na-radius-lg);
  background: rgb(11 16 32 / 54%);
  backdrop-filter: blur(14px);
  color: #f8fafc;

  h2 {
    margin: 0;
    font-size: 20px;
    font-weight: 680;
    letter-spacing: -.015em;
  }

  p {
    margin: 8px 0 0;
    color: rgb(226 232 240 / 82%);
    font-size: 13px;
    line-height: 1.6;
  }
}

.na-auth-pillars {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
  margin-top: 14px;

  span {
    padding: 4px 10px;
    border: 1px solid rgb(255 255 255 / 14%);
    border-radius: var(--na-radius-pill);
    background: rgb(255 255 255 / 7%);
    color: rgb(241 245 249 / 92%);
    font-size: 11.5px;
    font-weight: 550;
  }
}

.na-auth-main {
  display: flex;
  align-items: center;
  justify-content: center;
  width: 100%;
  height: 100%;
  min-width: 0;
  padding: 56px 48px;
  border-left: 1px solid var(--na-border);
  background: var(--na-card);
}

.na-auth-panel {
  width: min(100%, 396px);
}

.na-auth-heading {
  margin-bottom: 30px;
  text-align: center;
}

.na-auth-logo {
  display: grid;
  place-items: center;
  width: 56px;
  height: 56px;
  margin: 0 auto 18px;
  border: 1px solid var(--na-border);
  border-radius: 14px;
  background: color-mix(in srgb, var(--na-primary) 5%, var(--na-card));
  box-shadow: var(--na-shadow-sm);
}

.na-auth-logo > img { width: 36px; height: 36px; object-fit: contain; }
.na-auth-heading h1 { margin: 0; color: var(--na-foreground); font-size: 24px; font-weight: 680; letter-spacing: -.025em; }
.na-auth-subtitle {
  margin: 6px 0 0 !important;
  color: var(--na-primary) !important;
  font-size: 11px !important;
  font-weight: 650;
  letter-spacing: .12em;
}
.na-auth-heading p { margin: 8px 0 0; color: var(--na-muted-foreground); font-size: 13px; }
.na-auth-form :deep(.el-form-item) { margin-bottom: 20px; }
.na-auth-form :deep(.el-form-item__label) { padding-bottom: 7px; }
.na-auth-form :deep(.el-input__wrapper) { min-height: 44px; }
.na-captcha-row { display: grid; grid-template-columns: 1fr 128px; gap: 10px; width: 100%; }
.na-captcha {
  overflow: hidden;
  height: 44px;
  padding: 0;
  border: 1px solid var(--na-input);
  border-radius: var(--na-radius-sm);
  background: var(--na-muted);
}
.na-captcha img { width: 100%; height: 100%; object-fit: cover; }
.na-submit-item { margin-top: 4px; margin-bottom: 14px !important; }
.na-login-button { width: 100%; min-height: 44px; }
.na-auth-security { margin: 8px 0 0; color: var(--na-muted-foreground); font-size: 11.5px; line-height: 1.6; text-align: center; }

@media (max-width: 800px) {
  .na-auth-page {
    grid-template-columns: minmax(0, 1fr);
    grid-template-rows: clamp(180px, 28vh, 220px) minmax(0, 1fr);
    height: auto;
    min-height: 100%;
    overflow-x: hidden;
    overflow-y: auto;
  }
  .na-auth-brand { top: 18px; left: 18px; }
  .na-auth-showcase { display: none; }
  .na-auth-main {
    min-height: calc(100vh - 200px);
    height: auto;
    padding: 36px 24px;
    border-top: 1px solid var(--na-border);
    border-left: 0;
  }
}

@media (max-width: 480px) {
  .na-auth-main { padding: 30px 20px; }
  .na-captcha-row { grid-template-columns: 1fr 112px; }
}
</style>
