const runtimeSettings = {
  name: 'Config', path: 'runtime-config', component: 'view/systemTools/system/system.vue',
  meta: { title: '运行配置', icon: 'setting' }
}
const user = {
  ID: 1, uuid: 'smoke-user', userName: 'smoke-user', nickName: '回归账号',
  authorityId: 888, authority: { authorityId: 888, authorityName: '回归角色', defaultRouter: 'Config' }
}
const origin = 'http://127.0.0.1:4179'

export async function mockApplication(page, handlers = {}, menus = [runtimeSettings]) {
  await page.route('**/*', async (route) => {
    const url = new URL(route.request().url())
    if (url.origin !== origin) return route.abort()
    if (!url.pathname.startsWith('/api/')) return route.continue()
    const path = url.pathname.slice(4)
    const fixtureUser = { ...user, authority: { ...user.authority, defaultRouter: menus[0].name } }
    const fixtures = {
      '/init/checkdb': { needInit: false },
      '/base/captcha': { openCaptcha: false },
      '/base/login': { user: fixtureUser, token: 'synthetic-session-token' },
      '/user/getUserInfo': { userInfo: fixtureUser },
      '/menu/getMenu': { menus }
    }
    const ok = (data = {}) => route.fulfill({ json: { code: 0, data, msg: '' } })
    if (handlers[path]) return handlers[path](route, ok)
    return ok(fixtures[path])
  })
}

export async function login(page) {
  await page.goto('/#/login')
  await page.getByPlaceholder('请输入用户名或邮箱').fill('smoke-user')
  await page.getByPlaceholder('请输入密码').fill('synthetic-password')
  await page.getByRole('button', { name: '登录', exact: true }).click()
}
