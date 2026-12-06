import assert from 'node:assert/strict'
import { Buffer } from 'node:buffer'
import { readFileSync } from 'node:fs'
import test from 'node:test'
import { babelParse, compileScript, parse } from '@vue/compiler-sfc'
import { createRenderer, h, nextTick, shallowRef } from 'vue'

// Exercise the shipped template and event listeners without adding a DOM dependency.
const { descriptor } = parse(readFileSync(new URL('./SpreadsheetEditor.vue', import.meta.url), 'utf8'))
let compiled = compileScript(descriptor, { id: 'spreadsheet-editor-test', inlineTemplate: true }).content
const imports = babelParse(compiled, { sourceType: 'module' }).program.body.filter((node) => node.type === 'ImportDeclaration')
for (const { source } of imports.reverse()) {
  const url = source.value.startsWith('.')
    ? new URL(`${source.value}.js`, import.meta.url).href
    : import.meta.resolve(source.value)
  compiled = compiled.slice(0, source.start) + JSON.stringify(url) + compiled.slice(source.end)
}
const { default: SpreadsheetEditor } = await import(`data:text/javascript;base64,${Buffer.from(compiled).toString('base64')}`)

const mountEditor = (context, readonly = false) => {
  // Vue's text v-model checks these browser constructors on update.
  for (const name of ['Document', 'ShadowRoot']) {
    if (globalThis[name]) continue
    Object.defineProperty(globalThis, name, { configurable: true, value: class {} })
    context.after(() => { delete globalThis[name] })
  }
  const node = (tag, text = '') => ({ tag, text, props: {}, value: '', children: [], parent: null, listeners: {},
    addEventListener(event, listener) { this.listeners[event] = listener },
    getRootNode() { return root },
    focus() { root.activeElement = this }
  })
  const remove = (child) => {
    if (child.parent) child.parent.children.splice(child.parent.children.indexOf(child), 1)
    child.parent = null
  }
  const renderer = createRenderer({
    createElement: (tag) => node(tag),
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
  const root = node('root')
  const workbook = shallowRef([{ name: '数据', rows: { 0: { cells: { 0: { text: 'original A1' }, 1: { text: 'original B1' } } } } }])
  const app = renderer.createApp({ render: () => h(SpreadsheetEditor, {
    modelValue: workbook.value,
    'onUpdate:modelValue': (value) => { workbook.value = value },
    readonly
  }) })
  app.component('el-icon', { setup: (_, { slots }) => () => h('span', slots.default?.()) })
  app.mount(root)
  context.after(() => app.unmount())
  const find = (predicate, parent = root) => predicate(parent) ? parent : parent.children.map((child) => find(predicate, child)).find(Boolean)
  const grid = find((child) => child.props.role === 'grid')
  const formula = find((child) => child.tag === 'input')
  return { grid, formula, find, workbook }
}

const pressKey = (target, key, shiftKey = false) => {
  const event = { key, shiftKey, target, defaultPrevented: false, preventDefault() { this.defaultPrevented = true } }
  target.props.onKeydown(event)
  return event.defaultPrevented
}

for (const readonly of [false, true]) {
  test(`Tab and Shift+Tab leave the grid while arrows still select cells (readonly=${readonly})`, async (context) => {
    const { grid, formula } = mountEditor(context, readonly)
    assert.equal(grid.props.tabindex, 0)
    assert.equal(pressKey(grid, 'ArrowRight'), true)
    await nextTick()
    assert.equal(formula.value, 'original B1')
    assert.equal(pressKey(grid, 'Tab'), false)
    assert.equal(pressKey(grid, 'Tab', true), false)
    await nextTick()
    assert.equal(formula.value, 'original B1')
  })
}

test('native Tab and Shift+Tab remain available in inline editing and blur commits the draft', async (context) => {
  const { grid, find, workbook } = mountEditor(context)
  assert.equal(pressKey(grid, 'Enter'), true)
  await nextTick()
  const input = find((child) => child.tag === 'textarea')
  assert.equal(grid.props.tabindex, -1)
  assert.equal(Number(input.props.tabindex), -1)
  input.value = 'updated A1'
  input.listeners.input({ target: input })
  assert.equal(pressKey(input, 'Tab'), false)
  assert.equal(pressKey(input, 'Tab', true), false)
  input.props.onBlur()
  await nextTick()
  assert.equal(workbook.value[0].rows[0].cells[0].text, 'updated A1')
  assert.equal(grid.props.tabindex, 0)
})
