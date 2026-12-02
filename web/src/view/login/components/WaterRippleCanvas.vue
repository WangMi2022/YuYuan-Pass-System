<template>
  <canvas
    :key="canvasKey"
    ref="canvasRef"
    class="na-water-ripple-canvas"
    :class="{ 'is-ready': canvasVisible }"
    aria-hidden="true"
    @pointermove="handlePointerMove"
    @pointerdown="handlePointerDown"
    @pointerleave="handlePointerLeave"
  />
</template>

<script setup>
import { nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import {
  computeCoverUVTransform,
  computeSimulationSize,
  createWaterRippleEngine
} from '../waterRippleEngine'

defineOptions({
  name: 'WaterRippleCanvas'
})

const props = defineProps({
  imageEl: {
    type: Object,
    default: null
  },
  imageVersion: {
    type: Number,
    default: 0
  },
  ready: {
    type: Boolean,
    default: false
  }
})

const VERTEX_SHADER_SOURCE = `
attribute vec2 aPosition;
varying vec2 vUv;

void main() {
  vUv = vec2(aPosition.x * 0.5 + 0.5, 0.5 - aPosition.y * 0.5);
  gl_Position = vec4(aPosition, 0.0, 1.0);
}
`

const FRAGMENT_SHADER_SOURCE = `
precision mediump float;

uniform sampler2D uImage;
uniform sampler2D uRippleMap;
uniform vec2 uCoverScale;
uniform vec2 uCoverOffset;
uniform float uAspect;
uniform float uRefractStrength;
uniform vec3 uAccentColor;

varying vec2 vUv;

void main() {
  vec4 ripple = texture2D(uRippleMap, vUv);
  vec2 normal = (ripple.rg - vec2(128.0 / 255.0)) * (255.0 / 127.0);
  float height = (ripple.b - (128.0 / 255.0)) * (255.0 / 127.0);
  float energy = ripple.a;

  vec2 coverUv = vUv * uCoverScale + uCoverOffset;
  vec2 refractVec = vec2(normal.x / max(uAspect, 0.55), normal.y) * uRefractStrength;

  // Subtle chromatic dispersion across water wave slopes
  vec2 uvR = clamp(coverUv + refractVec * 1.04, vec2(0.001), vec2(0.999));
  vec2 uvG = clamp(coverUv + refractVec, vec2(0.001), vec2(0.999));
  vec2 uvB = clamp(coverUv + refractVec * 0.96, vec2(0.001), vec2(0.999));

  vec3 color = vec3(
    texture2D(uImage, uvR).r,
    texture2D(uImage, uvG).g,
    texture2D(uImage, uvB).b
  );

  float activity = smoothstep(0.012, 0.18, energy);
  if (activity > 0.001) {
    vec3 N = normalize(vec3(normal * 1.45, 1.0));
    vec3 V = vec3(0.0, 0.0, 1.0);

    // Primary top-left skylight + secondary soft rim highlight
    vec3 L1 = normalize(vec3(-0.42, -0.52, 0.74));
    vec3 L2 = normalize(vec3(0.52, 0.36, 0.77));
    vec3 H1 = normalize(L1 + V);
    vec3 H2 = normalize(L2 + V);

    float spec1 = pow(max(dot(N, H1), 0.0), 52.0) * activity;
    float spec2 = pow(max(dot(N, H2), 0.0), 30.0) * activity;
    float slopeLight = clamp(dot(normal, vec2(-0.62, -0.78)), -1.0, 1.0) * activity;
    float caustic = max(0.0, height) * activity;
    float fresnel = pow(1.0 - max(dot(N, V), 0.0), 2.4) * activity;

    color += vec3(0.94, 0.98, 1.0) * spec1 * 0.34;
    color += mix(vec3(0.76, 0.92, 1.0), uAccentColor, 0.28) * spec2 * 0.14;
    color += vec3(0.88, 0.95, 1.0) * max(slopeLight, 0.0) * 0.055;
    color -= vec3(0.04, 0.07, 0.11) * max(-slopeLight, 0.0) * 0.07;
    color += vec3(0.85, 0.95, 1.0) * (caustic * 0.04 + fresnel * 0.08);
  }

  gl_FragColor = vec4(clamp(color, 0.0, 1.0), 1.0);
}
`

const PHYSICS_STEP_MS = 1000 / 60
const MAX_SUB_STEPS = 2
const MAX_SIM_DIM = 192
const MIN_SIM_DIM = 48

const canvasRef = ref(null)
const canvasKey = ref(0)
const canvasVisible = ref(false)

let renderMode = 'none' // 'webgl' | '2d' | 'none'
let gl = null
let ctx2d = null
let program = null
let quadBuffer = null
let imageTexture = null
let rippleTexture = null
let uniforms = null
let hasImageTexture = false
let hasPlayedInitialDrop = false
let imageNaturalW = 1
let imageNaturalH = 1
let cssWidth = 0
let cssHeight = 0

let engine = null
let normalBuffer = null
let fallbackRings = []

let rafId = 0
let lastTimestamp = 0
let accumulatorMs = 0
let nextAmbientAt = 0
let reboundTimerIds = []
let initialDropTimerId = 0

let isVisible = true
let isTabHidden = false
let prefersReducedMotion = false

let lastPointerU = null
let lastPointerV = null
let lastMoveTime = 0

let resizeObserver = null
let intersectionObserver = null
let themeObserver = null
let reducedMotionQuery = null

let accentRgb = [0.43, 0.36, 0.98]

const parseCssColorToRgb01 = (raw) => {
  const value = String(raw || '').trim()
  if (!value) return [0.43, 0.36, 0.98]

  if (value.startsWith('#')) {
    let hex = value.slice(1)
    if (hex.length === 3) {
      hex = hex
        .split('')
        .map((c) => c + c)
        .join('')
    }
    if (hex.length === 6) {
      const r = parseInt(hex.slice(0, 2), 16) / 255
      const g = parseInt(hex.slice(2, 4), 16) / 255
      const b = parseInt(hex.slice(4, 6), 16) / 255
      if (Number.isFinite(r) && Number.isFinite(g) && Number.isFinite(b)) {
        return [r, g, b]
      }
    }
  }

  const rgbMatch = value.match(/rgba?\(\s*([\d.]+)[\s,]+([\d.]+)[\s,]+([\d.]+)/i)
  if (rgbMatch) {
    return [
      Math.min(1, Number(rgbMatch[1]) / 255),
      Math.min(1, Number(rgbMatch[2]) / 255),
      Math.min(1, Number(rgbMatch[3]) / 255)
    ]
  }
  return [0.43, 0.36, 0.98]
}

const syncAccentColor = () => {
  if (typeof window === 'undefined') return
  const raw = window
    .getComputedStyle(document.documentElement)
    .getPropertyValue('--na-primary')
  accentRgb = parseCssColorToRgb01(raw)
}

const compileShader = (glCtx, type, source) => {
  const shader = glCtx.createShader(type)
  if (!shader) return null
  glCtx.shaderSource(shader, source)
  glCtx.compileShader(shader)
  if (!glCtx.getShaderParameter(shader, glCtx.COMPILE_STATUS)) {
    glCtx.deleteShader(shader)
    return null
  }
  return shader
}

const initWebGL = (canvas) => {
  const attrs = {
    alpha: false,
    antialias: false,
    depth: false,
    stencil: false,
    preserveDrawingBuffer: false,
    powerPreference: 'default'
  }
  const glCtx =
    canvas.getContext('webgl', attrs) ||
    canvas.getContext('experimental-webgl', attrs)
  if (!glCtx) return false

  const vert = compileShader(glCtx, glCtx.VERTEX_SHADER, VERTEX_SHADER_SOURCE)
  const frag = compileShader(glCtx, glCtx.FRAGMENT_SHADER, FRAGMENT_SHADER_SOURCE)
  if (!vert || !frag) {
    if (vert) glCtx.deleteShader(vert)
    if (frag) glCtx.deleteShader(frag)
    return false
  }

  const prog = glCtx.createProgram()
  glCtx.attachShader(prog, vert)
  glCtx.attachShader(prog, frag)
  glCtx.linkProgram(prog)
  glCtx.deleteShader(vert)
  glCtx.deleteShader(frag)

  if (!glCtx.getProgramParameter(prog, glCtx.LINK_STATUS)) {
    glCtx.deleteProgram(prog)
    return false
  }

  glCtx.useProgram(prog)

  const buf = glCtx.createBuffer()
  glCtx.bindBuffer(glCtx.ARRAY_BUFFER, buf)
  glCtx.bufferData(
    glCtx.ARRAY_BUFFER,
    new Float32Array([-1, -1, 1, -1, -1, 1, 1, 1]),
    glCtx.STATIC_DRAW
  )

  const posLoc = glCtx.getAttribLocation(prog, 'aPosition')
  glCtx.enableVertexAttribArray(posLoc)
  glCtx.vertexAttribPointer(posLoc, 2, glCtx.FLOAT, false, 0, 0)

  const createLinearTexture = () => {
    const tex = glCtx.createTexture()
    glCtx.bindTexture(glCtx.TEXTURE_2D, tex)
    glCtx.texParameteri(glCtx.TEXTURE_2D, glCtx.TEXTURE_WRAP_S, glCtx.CLAMP_TO_EDGE)
    glCtx.texParameteri(glCtx.TEXTURE_2D, glCtx.TEXTURE_WRAP_T, glCtx.CLAMP_TO_EDGE)
    glCtx.texParameteri(glCtx.TEXTURE_2D, glCtx.TEXTURE_MIN_FILTER, glCtx.LINEAR)
    glCtx.texParameteri(glCtx.TEXTURE_2D, glCtx.TEXTURE_MAG_FILTER, glCtx.LINEAR)
    return tex
  }

  gl = glCtx
  program = prog
  quadBuffer = buf
  imageTexture = createLinearTexture()
  rippleTexture = createLinearTexture()

  uniforms = {
    uImage: glCtx.getUniformLocation(prog, 'uImage'),
    uRippleMap: glCtx.getUniformLocation(prog, 'uRippleMap'),
    uCoverScale: glCtx.getUniformLocation(prog, 'uCoverScale'),
    uCoverOffset: glCtx.getUniformLocation(prog, 'uCoverOffset'),
    uAspect: glCtx.getUniformLocation(prog, 'uAspect'),
    uRefractStrength: glCtx.getUniformLocation(prog, 'uRefractStrength'),
    uAccentColor: glCtx.getUniformLocation(prog, 'uAccentColor')
  }

  glCtx.uniform1i(uniforms.uImage, 0)
  glCtx.uniform1i(uniforms.uRippleMap, 1)

  renderMode = 'webgl'
  return true
}

const initCanvas2D = (canvas) => {
  const ctx = canvas.getContext('2d')
  if (!ctx) return false
  ctx2d = ctx
  renderMode = '2d'
  return true
}

const rebuildSimulation = (width, height) => {
  const { width: simW, height: simH } = computeSimulationSize(
    width,
    height,
    MAX_SIM_DIM,
    MIN_SIM_DIM
  )

  if (engine && engine.width === simW && engine.height === simH) {
    return
  }

  engine = createWaterRippleEngine({ width: simW, height: simH })
  normalBuffer = new Uint8Array(simW * simH * 4)
  engine.packNormalMap(normalBuffer)

  if (renderMode === 'webgl' && gl && rippleTexture) {
    gl.activeTexture(gl.TEXTURE1)
    gl.bindTexture(gl.TEXTURE_2D, rippleTexture)
    gl.texImage2D(
      gl.TEXTURE_2D,
      0,
      gl.RGBA,
      simW,
      simH,
      0,
      gl.RGBA,
      gl.UNSIGNED_BYTE,
      normalBuffer
    )
  }
}

const syncCanvasSize = () => {
  const canvas = canvasRef.value
  if (!canvas) return
  const rect = canvas.getBoundingClientRect()
  if (rect.width < 2 || rect.height < 2) return

  const dpr = Math.min(window.devicePixelRatio || 1, 2)
  cssWidth = rect.width
  cssHeight = rect.height

  const pixelW = Math.max(1, Math.round(rect.width * dpr))
  const pixelH = Math.max(1, Math.round(rect.height * dpr))

  if (canvas.width !== pixelW || canvas.height !== pixelH) {
    canvas.width = pixelW
    canvas.height = pixelH
  }

  if (renderMode === 'webgl' && gl) {
    gl.viewport(0, 0, pixelW, pixelH)
  } else if (renderMode === '2d' && ctx2d) {
    ctx2d.setTransform(dpr, 0, 0, dpr, 0, 0)
  }

  rebuildSimulation(rect.width, rect.height)
  if (renderMode === 'webgl' && hasImageTexture && !prefersReducedMotion) {
    renderWebGLFrame(false)
  }
}

const switchToFallback2D = async () => {
  cleanupWebGL()
  renderMode = 'none'
  canvasVisible.value = false
  canvasKey.value += 1
  await nextTick()
  const canvas = canvasRef.value
  if (!canvas) return
  if (initCanvas2D(canvas)) {
    observeCanvas(canvas)
    syncCanvasSize()
    if (!prefersReducedMotion && props.ready) {
      canvasVisible.value = true
      scheduleInitialDrop()
      startLoop()
    }
  }
}

const uploadImageTexture = (imgEl) => {
  if (!imgEl || !imgEl.complete || !imgEl.naturalWidth || !imgEl.naturalHeight) {
    return false
  }

  imageNaturalW = imgEl.naturalWidth
  imageNaturalH = imgEl.naturalHeight

  if (renderMode === '2d') {
    canvasVisible.value = !prefersReducedMotion
    scheduleInitialDrop()
    return true
  }

  if (renderMode !== 'webgl' || !gl || !imageTexture) {
    return false
  }

  try {
    gl.activeTexture(gl.TEXTURE0)
    gl.bindTexture(gl.TEXTURE_2D, imageTexture)
    gl.texImage2D(gl.TEXTURE_2D, 0, gl.RGBA, gl.RGBA, gl.UNSIGNED_BYTE, imgEl)
    hasImageTexture = true
    syncCanvasSize()
    renderWebGLFrame(true)
    if (!prefersReducedMotion) {
      canvasVisible.value = true
      scheduleInitialDrop()
    }
    return true
  } catch {
    hasImageTexture = false
    switchToFallback2D()
    return false
  }
}

const renderWebGLFrame = (uploadRipples = true) => {
  if (renderMode !== 'webgl' || !gl || !hasImageTexture || !engine || !normalBuffer) {
    return
  }

  if (uploadRipples) {
    engine.packNormalMap(normalBuffer)
    gl.activeTexture(gl.TEXTURE1)
    gl.bindTexture(gl.TEXTURE_2D, rippleTexture)
    gl.texSubImage2D(
      gl.TEXTURE_2D,
      0,
      0,
      0,
      engine.width,
      engine.height,
      gl.RGBA,
      gl.UNSIGNED_BYTE,
      normalBuffer
    )
  }

  const cover = computeCoverUVTransform(
    cssWidth || 1,
    cssHeight || 1,
    imageNaturalW,
    imageNaturalH
  )
  const aspect = (cssWidth || 1) / Math.max(1, cssHeight || 1)

  gl.useProgram(program)
  gl.uniform2f(uniforms.uCoverScale, cover.scaleX, cover.scaleY)
  gl.uniform2f(uniforms.uCoverOffset, cover.offsetX, cover.offsetY)
  gl.uniform1f(uniforms.uAspect, aspect)
  gl.uniform1f(uniforms.uRefractStrength, 0.011)
  gl.uniform3f(uniforms.uAccentColor, accentRgb[0], accentRgb[1], accentRgb[2])

  gl.activeTexture(gl.TEXTURE0)
  gl.bindTexture(gl.TEXTURE_2D, imageTexture)
  gl.activeTexture(gl.TEXTURE1)
  gl.bindTexture(gl.TEXTURE_2D, rippleTexture)

  gl.drawArrays(gl.TRIANGLE_STRIP, 0, 4)
}

const spawnFallbackRing = (u, v, strength = 0.45) => {
  if (!cssWidth || !cssHeight) return
  const baseRadius = Math.min(cssWidth, cssHeight) * (0.14 + strength * 0.12)
  fallbackRings.push({
    x: u * cssWidth,
    y: v * cssHeight,
    radius: 5,
    maxRadius: Math.max(72, Math.min(baseRadius, 180)),
    speed: 90 + strength * 45,
    alpha: Math.min(0.36, 0.14 + strength * 0.22)
  })
  if (fallbackRings.length > 24) {
    fallbackRings.shift()
  }
}

const renderFallback2DFrame = (dtSec) => {
  if (!ctx2d || !cssWidth || !cssHeight) return
  ctx2d.clearRect(0, 0, cssWidth, cssHeight)

  const [ar, ag, ab] = accentRgb.map((c) => Math.round(c * 255))
  const nextRings = []

  for (const ring of fallbackRings) {
    ring.radius += ring.speed * dtSec
    const progress = ring.radius / ring.maxRadius
    if (progress >= 1) continue

    const fade = (1 - progress) * (1 - progress) * ring.alpha
    // Primary luminous water crest
    ctx2d.beginPath()
    ctx2d.arc(ring.x, ring.y, ring.radius, 0, Math.PI * 2)
    ctx2d.strokeStyle = `rgba(255, 255, 255, ${(fade * 0.78).toFixed(3)})`
    ctx2d.lineWidth = Math.max(0.8, 1.6 * (1 - progress * 0.55))
    ctx2d.stroke()

    // Secondary trailing harmonic ring
    if (ring.radius > 14) {
      ctx2d.beginPath()
      ctx2d.arc(ring.x, ring.y, ring.radius * 0.72, 0, Math.PI * 2)
      ctx2d.strokeStyle = `rgba(${ar}, ${ag}, ${ab}, ${(fade * 0.45).toFixed(3)})`
      ctx2d.lineWidth = Math.max(0.6, 1.1 * (1 - progress * 0.5))
      ctx2d.stroke()
    }

    nextRings.push(ring)
  }

  fallbackRings = nextRings
}

const triggerDrop = (u, v, radius = 3.6, strength = 0.4) => {
  if (prefersReducedMotion) return
  if (renderMode === 'webgl' && engine) {
    engine.disturb(u, v, radius, strength)
  } else if (renderMode === '2d') {
    spawnFallbackRing(u, v, strength)
  }
}

const scheduleNextAmbientDrop = (now) => {
  nextAmbientAt = now + 3000 + Math.random() * 2200
}

const spawnAmbientDrop = () => {
  // Pick organic positions that avoid crowding the top-left brand badge
  let u = 0.14 + Math.random() * 0.72
  let v = 0.18 + Math.random() * 0.68
  if (u < 0.34 && v < 0.24) {
    v = 0.32 + Math.random() * 0.52
  }
  const radius = 3.0 + Math.random() * 1.0
  const strength = 0.26 + Math.random() * 0.12
  triggerDrop(u, v, radius, strength)
}

const scheduleInitialDrop = () => {
  if (prefersReducedMotion || hasPlayedInitialDrop || initialDropTimerId) return
  hasPlayedInitialDrop = true
  initialDropTimerId = window.setTimeout(() => {
    initialDropTimerId = 0
    if (prefersReducedMotion || !isVisible || isTabHidden) return
    triggerDrop(0.52, 0.48, 3.8, 0.42)
    const echoId = window.setTimeout(() => {
      reboundTimerIds = reboundTimerIds.filter((id) => id !== echoId)
      if (!prefersReducedMotion && isVisible && !isTabHidden) {
        triggerDrop(0.36, 0.62, 3.0, 0.26)
      }
    }, 520)
    reboundTimerIds.push(echoId)
  }, 280)
}

const getNormalizedCoords = (event) => {
  const canvas = canvasRef.value
  if (!canvas) return null
  const rect = canvas.getBoundingClientRect()
  if (rect.width <= 0 || rect.height <= 0) return null
  return {
    u: (event.clientX - rect.left) / rect.width,
    v: (event.clientY - rect.top) / rect.height
  }
}

const handlePointerMove = (event) => {
  if (prefersReducedMotion || !isVisible || isTabHidden) return
  const coords = getNormalizedCoords(event)
  if (!coords) return

  const now = performance.now()
  if (renderMode === 'webgl' && engine) {
    if (lastPointerU !== null && lastPointerV !== null && now - lastMoveTime < 140) {
      engine.disturbLine(lastPointerU, lastPointerV, coords.u, coords.v, 2.6, 0.13)
    } else {
      engine.disturb(coords.u, coords.v, 2.8, 0.16)
    }
  } else if (renderMode === '2d' && now - lastMoveTime > 120) {
    spawnFallbackRing(coords.u, coords.v, 0.24)
  }

  lastPointerU = coords.u
  lastPointerV = coords.v
  lastMoveTime = now
}

const handlePointerDown = (event) => {
  if (prefersReducedMotion) return
  const coords = getNormalizedCoords(event)
  if (!coords) return

  triggerDrop(coords.u, coords.v, 4.2, 0.48)

  // Subtle secondary droplet rebound for physical water feel
  const timerId = window.setTimeout(() => {
    reboundTimerIds = reboundTimerIds.filter((id) => id !== timerId)
    if (!prefersReducedMotion && isVisible && !isTabHidden) {
      triggerDrop(coords.u, coords.v, 2.2, 0.16)
    }
  }, 115)
  reboundTimerIds.push(timerId)

  lastPointerU = coords.u
  lastPointerV = coords.v
  lastMoveTime = performance.now()
}

const handlePointerLeave = () => {
  lastPointerU = null
  lastPointerV = null
}

const tick = (now) => {
  rafId = 0
  if (prefersReducedMotion || !isVisible || isTabHidden || renderMode === 'none') {
    return
  }

  if (!lastTimestamp) {
    lastTimestamp = now
    scheduleNextAmbientDrop(now)
  }

  const dtMs = Math.min(50, Math.max(0, now - lastTimestamp))
  lastTimestamp = now

  if (now >= nextAmbientAt && (hasImageTexture || renderMode === '2d')) {
    spawnAmbientDrop()
    scheduleNextAmbientDrop(now)
  }

  if (renderMode === 'webgl' && engine && hasImageTexture) {
    accumulatorMs += dtMs
    let steps = 0
    let wasActive = engine.getEnergy() > 0

    while (accumulatorMs >= PHYSICS_STEP_MS && steps < MAX_SUB_STEPS) {
      engine.step()
      accumulatorMs -= PHYSICS_STEP_MS
      steps += 1
    }

    const isActive = engine.getEnergy() > 0
    if (wasActive || isActive) {
      renderWebGLFrame(true)
    }
  } else if (renderMode === '2d') {
    renderFallback2DFrame(dtMs / 1000)
  }

  rafId = window.requestAnimationFrame(tick)
}

const startLoop = () => {
  if (rafId || prefersReducedMotion || !isVisible || isTabHidden || renderMode === 'none') {
    return
  }
  lastTimestamp = 0
  accumulatorMs = 0
  rafId = window.requestAnimationFrame(tick)
}

const stopLoop = () => {
  if (rafId) {
    window.cancelAnimationFrame(rafId)
    rafId = 0
  }
}

const handleVisibilityChange = () => {
  isTabHidden = document.hidden
  if (isTabHidden) {
    stopLoop()
  } else {
    startLoop()
  }
}

const handleReducedMotionChange = (event) => {
  prefersReducedMotion = Boolean(event.matches)
  if (prefersReducedMotion) {
    stopLoop()
    engine?.reset()
    fallbackRings = []
    canvasVisible.value = false
  } else if (props.ready && (hasImageTexture || renderMode === '2d')) {
    canvasVisible.value = true
    if (renderMode === 'webgl') {
      renderWebGLFrame(true)
    }
    startLoop()
  }
}

const cleanupWebGL = () => {
  if (!gl) return
  if (imageTexture) gl.deleteTexture(imageTexture)
  if (rippleTexture) gl.deleteTexture(rippleTexture)
  if (quadBuffer) gl.deleteBuffer(quadBuffer)
  if (program) gl.deleteProgram(program)
  imageTexture = null
  rippleTexture = null
  quadBuffer = null
  program = null
  uniforms = null
  gl = null
}

const handleContextLost = (event) => {
  event.preventDefault()
  stopLoop()
  hasImageTexture = false
  canvasVisible.value = false
}

const observeCanvas = (canvas) => {
  resizeObserver?.disconnect()
  intersectionObserver?.disconnect()

  if (typeof ResizeObserver !== 'undefined') {
    resizeObserver = new ResizeObserver(() => {
      syncCanvasSize()
    })
    resizeObserver.observe(canvas)
  }

  if (typeof IntersectionObserver !== 'undefined') {
    intersectionObserver = new IntersectionObserver(
      (entries) => {
        isVisible = entries.some((entry) => entry.isIntersecting)
        if (isVisible) {
          startLoop()
        } else {
          stopLoop()
        }
      },
      { threshold: 0.01 }
    )
    intersectionObserver.observe(canvas)
  }
}

watch(
  () => [props.imageVersion, props.ready, props.imageEl],
  () => {
    if (props.ready && props.imageEl) {
      uploadImageTexture(props.imageEl)
      startLoop()
    }
  },
  { flush: 'post' }
)

onMounted(() => {
  const canvas = canvasRef.value
  if (!canvas) return

  syncAccentColor()

  if (typeof window.matchMedia === 'function') {
    reducedMotionQuery = window.matchMedia('(prefers-reduced-motion: reduce)')
    prefersReducedMotion = reducedMotionQuery.matches
    reducedMotionQuery.addEventListener?.('change', handleReducedMotionChange)
  }

  if (initWebGL(canvas)) {
    canvas.addEventListener('webglcontextlost', handleContextLost, false)
  } else {
    initCanvas2D(canvas)
  }

  observeCanvas(canvas)
  syncCanvasSize()

  if (typeof MutationObserver !== 'undefined') {
    themeObserver = new MutationObserver(() => {
      syncAccentColor()
      if (renderMode === 'webgl' && hasImageTexture && !prefersReducedMotion) {
        renderWebGLFrame(false)
      }
    })
    themeObserver.observe(document.documentElement, {
      attributes: true,
      attributeFilter: ['style', 'class']
    })
  }

  document.addEventListener('visibilitychange', handleVisibilityChange)

  if (props.ready && props.imageEl) {
    uploadImageTexture(props.imageEl)
  }

  startLoop()
})

onBeforeUnmount(() => {
  stopLoop()
  if (initialDropTimerId) {
    window.clearTimeout(initialDropTimerId)
    initialDropTimerId = 0
  }
  for (const id of reboundTimerIds) {
    window.clearTimeout(id)
  }
  reboundTimerIds = []

  canvasRef.value?.removeEventListener('webglcontextlost', handleContextLost, false)
  document.removeEventListener('visibilitychange', handleVisibilityChange)
  reducedMotionQuery?.removeEventListener?.('change', handleReducedMotionChange)
  resizeObserver?.disconnect()
  intersectionObserver?.disconnect()
  themeObserver?.disconnect()
  cleanupWebGL()
  ctx2d = null
  engine = null
  normalBuffer = null
})

defineExpose({
  triggerDrop
})
</script>

<style scoped lang="scss">
.na-water-ripple-canvas {
  position: absolute;
  inset: 0;
  z-index: 1;
  display: block;
  width: 100%;
  height: 100%;
  opacity: 0;
  touch-action: pan-y;
  transition: opacity 320ms ease;

  &.is-ready {
    opacity: 1;
  }
}

@media (prefers-reduced-motion: reduce) {
  .na-water-ripple-canvas {
    display: none;
  }
}
</style>
