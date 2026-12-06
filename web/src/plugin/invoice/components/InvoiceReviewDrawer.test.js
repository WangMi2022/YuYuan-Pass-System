import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import test from 'node:test'
import { babelParse, compileScript, parse } from '@vue/compiler-sfc'
import * as Vue from 'vue'

const descriptor = parse(readFileSync(new URL('./InvoiceReviewDrawer.vue', import.meta.url), 'utf8')).descriptor
const compiled = compileScript(descriptor, { id: 'invoice-review-test', inlineTemplate: true }).content
const imports = babelParse(compiled, { sourceType: 'module' }).program.body.filter((statement) => statement.type === 'ImportDeclaration')
let drawerSource = compiled
for (const declaration of [...imports].reverse()) drawerSource = drawerSource.slice(0, declaration.start) + drawerSource.slice(declaration.end)

const deferred = () => {
  let resolve
  const promise = new Promise((done) => { resolve = done })
  return { promise, resolve }
}
const settle = async () => { await new Promise(setImmediate); await Vue.nextTick() }
const ok = (data) => ({ code: 0, data })
const leaf = (tag = 'div') => ({ setup: (_, { slots }) => () => Vue.h(tag, slots.default?.()) })

// Mount the production script and template; only replace network dependencies and the Element Plus widgets.
function mountReview(context, { updateInvoice, confirmInvoice, validate = async () => true }) {
  const node = (type, text = '') => ({ type, text, props: {}, children: [], parent: null })
  const remove = (child) => {
    if (child.parent) child.parent.children.splice(child.parent.children.indexOf(child), 1)
    child.parent = null
  }
  const renderer = Vue.createRenderer({
    createElement: node,
    createText: (text) => node('#text', text),
    createComment: (text) => node('#comment', text),
    setText: (child, text) => { child.text = text },
    setElementText: (child, text) => { child.text = text; child.children = [] },
    patchProp: (child, key, _, value) => { child.props[key] = value },
    parentNode: (child) => child.parent,
    nextSibling: (child) => child.parent?.children[child.parent.children.indexOf(child) + 1] || null,
    remove,
    insert: (child, parent, anchor) => {
      remove(child)
      const index = anchor ? parent.children.indexOf(anchor) : -1
      parent.children.splice(index < 0 ? parent.children.length : index, 0, child)
      child.parent = parent
    }
  })
  const updates = []
  const confirms = []
  const events = []
  const notices = []
  const detail = []
  const errors = []
  const api = {
    getInvoiceCapabilities: async () => ok({ verificationEnabled: false }),
    getInvoiceCategoryOptions: async () => ok([]),
    getInvoiceVerificationHistory: async () => ok([]),
    getInvoiceDetail: async ({ id }) => {
      const invoice = { ID: id, status: 'pending_review', fileName: `Invoice ${id}, session ${detail.length + 1}` }
      detail.push(invoice)
      return ok(invoice)
    },
    updateInvoice: (payload) => {
      updates.push(payload)
      return updateInvoice ? updateInvoice(payload, updates.length) : Promise.resolve(ok(payload))
    },
    confirmInvoice: (payload) => {
      confirms.push(payload)
      return confirmInvoice ? confirmInvoice(payload) : Promise.resolve(ok({ ID: payload.id, status: 'confirmed' }))
    }
  }
  const modules = {
    vue: Vue,
    'element-plus': {
      ElMessage: Object.fromEntries(['success', 'warning', 'error'].map((kind) => [kind, (message) => notices.push({ kind, message })])),
      ElMessageBox: { confirm: async () => true }
    },
    '@/plugin/invoice/api/invoice': api,
    '@/plugin/invoice/utils/invoice': {
      centsToYuan: (amount) => Number(amount || 0) / 100,
      yuanToCents: (amount) => Math.round(Number(amount || 0) * 100),
      invoiceFileUrl: (id) => `/test/invoices/${id}`
    },
    '@/pinia/modules/app': { useAppStore: () => ({}) },
    '@/pinia/modules/user': { useUserStore: () => ({ userInfo: { authorityId: 888 } }) }
  }
  const bindings = imports.flatMap((declaration) => declaration.specifiers.map((specifier) => {
    const source = declaration.source.value
    const name = specifier.imported?.name || 'default'
    const value = source.endsWith('.vue') || source === '@element-plus/icons-vue' ? leaf('span') : modules[source][name]
    return [specifier.local.name, value]
  }))
  const Drawer = new Function(...bindings.map(([name]) => name), drawerSource.replace('export default', 'return'))(...bindings.map(([, value]) => value))

  const root = node('root')
  const visible = Vue.ref(false)
  const invoiceId = Vue.ref(0)
  const app = renderer.createApp({ render: () => Vue.h(Drawer, {
    modelValue: visible.value,
    invoiceId: invoiceId.value,
    'onUpdate:modelValue': (value) => { visible.value = value },
    onSaved: (invoice) => events.push(['saved', invoice.ID]),
    onConfirmed: (invoice) => events.push(['confirmed', invoice.ID])
  }) })
  app.config.errorHandler = (error) => errors.push(error)
  for (const name of new Set(Array.from(descriptor.template.content.matchAll(/<(el-[\w-]+)/g), ([, tag]) => tag))) {
    app.component(name, {
      'el-drawer': {
        props: ['modelValue'],
        setup: (props, { slots }) => () => props.modelValue ? Vue.h('section', [slots.header?.(), slots.default?.(), slots.footer?.()]) : null
      },
      'el-dialog': { render: () => null },
      'el-form': {
        setup: (_, { expose, slots }) => {
          expose({ validate, clearValidate: () => {} })
          return () => Vue.h('form', slots.default?.())
        }
      },
      'el-button': leaf('button')
    }[name] || leaf())
  }
  app.directive('loading', {})
  app.mount(root)
  context.after(() => app.unmount())

  const find = (child, predicate) => predicate(child) ? child : child.children.map((nested) => find(nested, predicate)).find(Boolean)
  const text = (child) => child.text + child.children.map(text).join('')
  const button = (label) => {
    const result = find(root, (child) => child.type === 'button' && text(child).trim() === label)
    assert.ok(result, `Expected visible button ${label}`)
    return result
  }
  const click = (label) => {
    const target = button(label)
    assert.ok(!target.props.disabled, `${label} should be enabled`)
    return target.props.onClick()
  }
  return {
    detail, updates, confirms, events, notices, errors,
    isOpen: () => visible.value,
    heading: () => text(find(root, (child) => child.type === 'small')),
    open: async (id) => { invoiceId.value = id; visible.value = true; await settle() },
    close: async () => { click('关闭'); await settle() },
    save: () => click('保存并确认'),
    isConfirming: () => button('保存并确认').props.loading
  }
}

for (const nextId of [2, 1]) {
  test(`a delayed save does not confirm or change the drawer after opening invoice ${nextId}`, async (context) => {
    const response = deferred()
    const drawer = mountReview(context, { updateInvoice: () => response.promise })
    await drawer.open(1)
    const attempt = drawer.save()
    await settle()
    assert.deepEqual(drawer.updates.map(({ ID }) => ID), [1])

    if (nextId === 1) await drawer.close()
    await drawer.open(nextId)
    response.resolve(ok({ ID: 1, fileName: 'Old save response' }))
    await attempt
    await settle()

    assert.deepEqual(drawer.confirms, [])
    assert.deepEqual(drawer.events, [])
    assert.deepEqual(drawer.notices, [])
    assert.deepEqual(drawer.errors, [])
    assert.equal(drawer.isOpen(), true)
    assert.equal(drawer.heading(), `Invoice ${nextId}, session 2`)
    assert.equal(drawer.isConfirming(), false)
  })
}

test('closing before Vue flushes a resolved save suppresses the old response', async (context) => {
  const response = deferred()
  const drawer = mountReview(context, { updateInvoice: () => response.promise })
  await drawer.open(1)
  const attempt = drawer.save()
  await settle()

  response.resolve(ok({ ID: 1 }))
  const closing = drawer.close()
  await Promise.all([attempt, closing])

  assert.deepEqual(drawer.confirms, [])
  assert.deepEqual(drawer.events, [])
  assert.deepEqual(drawer.notices, [])
  assert.equal(drawer.isOpen(), false)
})

test('validation that finishes after reopening the drawer cannot save either session', async (context) => {
  const validation = deferred()
  const drawer = mountReview(context, { validate: () => validation.promise })
  await drawer.open(1)
  const attempt = drawer.save()
  await drawer.close()
  await drawer.open(1)
  validation.resolve(true)
  await attempt

  assert.deepEqual(drawer.updates, [])
  assert.deepEqual(drawer.confirms, [])
  assert.deepEqual(drawer.events, [])
  assert.equal(drawer.heading(), 'Invoice 1, session 2')
})

test('a late confirmation response does not close the new drawer or clear its running save', async (context) => {
  const oldConfirmation = deferred()
  const newUpdate = deferred()
  const drawer = mountReview(context, {
    updateInvoice: (payload, count) => count === 1 ? Promise.resolve(ok(payload)) : newUpdate.promise,
    confirmInvoice: () => oldConfirmation.promise
  })
  await drawer.open(1)
  const oldAttempt = drawer.save()
  await settle()
  assert.deepEqual(drawer.confirms, [{ id: 1, verificationBypass: false, verificationBypassReason: '' }])
  assert.deepEqual(drawer.events, [['saved', 1]])

  await drawer.close()
  await drawer.open(2)
  const newAttempt = drawer.save()
  await settle()
  assert.deepEqual(drawer.updates.map(({ ID }) => ID), [1, 2])
  assert.equal(drawer.isConfirming(), true)

  oldConfirmation.resolve(ok({ ID: 1, fileName: 'Old confirmed response', status: 'confirmed' }))
  await oldAttempt
  await settle()
  assert.equal(drawer.isOpen(), true)
  assert.equal(drawer.heading(), 'Invoice 2, session 2')
  assert.equal(drawer.isConfirming(), true)
  assert.deepEqual(drawer.events, [['saved', 1]])
  assert.deepEqual(drawer.notices, [])

  newUpdate.resolve({ code: 1 })
  await newAttempt
  await settle()
  assert.equal(drawer.isConfirming(), false)
  assert.deepEqual(drawer.errors, [])
})

test('the current save still confirms the submitted invoice and closes its drawer', async (context) => {
  const drawer = mountReview(context, {})
  await drawer.open(1)
  await drawer.save()
  await settle()

  assert.deepEqual(drawer.updates.map(({ ID }) => ID), [1])
  assert.deepEqual(drawer.confirms, [{ id: 1, verificationBypass: false, verificationBypassReason: '' }])
  assert.deepEqual(drawer.events, [['saved', 1], ['confirmed', 1]])
  assert.deepEqual(drawer.errors, [])
  assert.equal(drawer.isOpen(), false)
})
