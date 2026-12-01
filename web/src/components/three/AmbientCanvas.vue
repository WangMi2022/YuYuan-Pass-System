<template>
  <div
    ref="containerRef"
    class="ambient-canvas-container"
    :class="`is-${intensity}`"
    aria-hidden="true"
  />
</template>

<script setup>
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import * as THREE from 'three'
import { readThemeCssColor, useThreeScene } from './useThreeScene'
import { useAppStore } from '@/pinia/modules/app'

defineOptions({ name: 'AmbientCanvas' })

const props = defineProps({
  /**
   * Visual preset:
   * - 'aurora': Flowing GLSL silk ribbon wave + subtle drifting light motes
   * - 'topology': Rotating 3D wireframe polyhedron + dual precision rings + orbital nodes
   * - 'mesh': Precision GLSL harmonic wave dot-grid with edge vignette + pointer ripple
   * - 'constellation': Delicate floating geometric particles with soft connective filaments
   */
  preset: {
    type: String,
    default: 'aurora',
    validator: (v) => ['aurora', 'topology', 'mesh', 'constellation'].includes(v)
  },
  intensity: {
    type: String,
    default: 'subtle',
    validator: (v) => ['subtle', 'medium', 'vivid'].includes(v)
  },
  interactive: {
    type: Boolean,
    default: true
  },
  paused: {
    type: Boolean,
    default: false
  }
})

const appStore = useAppStore()
const containerRef = ref(null)
let hostElement = null

const pointer = { x: 0, y: 0, tx: 0, ty: 0 }

const isDarkMode = computed(() => {
  if (typeof document !== 'undefined') {
    return document.documentElement.classList.contains('dark') || appStore.config.darkMode === 'dark'
  }
  return false
})

const intensityScale = computed(() => {
  if (props.intensity === 'vivid') return 1.3
  if (props.intensity === 'medium') return 1.0
  return 0.65
})

const targetPrimary = new THREE.Color('#6d5dfb')
const currentPrimary = new THREE.Color('#6d5dfb')
const targetAccent = new THREE.Color('#0ea5e9')
const currentAccent = new THREE.Color('#0ea5e9')

function syncThemeTargets() {
  const p = appStore.config.primaryColor || readThemeCssColor('--na-primary', '#6d5dfb')
  const a = readThemeCssColor('--na-chart-2', '#0ea5e9')
  targetPrimary.set(p)
  targetAccent.set(a)
}

function seeded(seed) {
  const x = Math.sin(seed * 127.1 + 311.7) * 43758.5453123
  return x - Math.floor(x)
}

let sceneUpdater = null
let activeUniforms = []
let activeColorMaterials = []

const cameraPresets = {
  aurora: { fov: 46, pos: [0, 12, 54], lookAt: [0, 0, 0] },
  topology: { fov: 42, pos: [0, 6, 38], lookAt: [0, 0, 0] },
  mesh: { fov: 48, pos: [0, 26, 62], lookAt: [0, -4, 0] },
  constellation: { fov: 50, pos: [0, 0, 48], lookAt: [0, 0, 0] }
}

function buildAurora(scene) {
  const geo = new THREE.PlaneGeometry(110, 44, 96, 36)
  const uniforms = {
    uTime: { value: 0 },
    uColorA: { value: currentPrimary.clone() },
    uColorB: { value: currentAccent.clone() },
    uOpacity: { value: 0.32 },
    uPointer: { value: new THREE.Vector2(0, 0) }
  }
  activeUniforms.push(uniforms)

  const mat = new THREE.ShaderMaterial({
    uniforms,
    transparent: true,
    depthWrite: false,
    side: THREE.DoubleSide,
    vertexShader: `
      uniform float uTime;
      uniform vec2 uPointer;
      varying vec2 vUv;
      varying float vElev;
      void main() {
        vUv = uv;
        vec3 p = position;
        float wave1 = sin(p.x * 0.08 + uTime * 0.55) * cos(p.y * 0.14 + uTime * 0.35) * 3.8;
        float wave2 = sin(p.x * 0.16 - uTime * 0.42 + p.y * 0.1) * 1.9;
        float ptr = exp(-length(vec2((uv.x - 0.5) * 2.0 - uPointer.x, (uv.y - 0.5) * 2.0 - uPointer.y)) * 2.2) * 3.2;
        p.z += wave1 + wave2 + ptr;
        vElev = (wave1 + wave2) * 0.16 + 0.5;
        gl_Position = projectionMatrix * modelViewMatrix * vec4(p, 1.0);
      }
    `,
    fragmentShader: `
      uniform vec3 uColorA;
      uniform vec3 uColorB;
      uniform float uOpacity;
      varying vec2 vUv;
      varying float vElev;
      void main() {
        float edgeX = smoothstep(0.0, 0.24, vUv.x) * smoothstep(1.0, 0.76, vUv.x);
        float edgeY = smoothstep(0.0, 0.30, vUv.y) * smoothstep(1.0, 0.70, vUv.y);
        float ribbon = smoothstep(0.15, 0.85, sin(vUv.y * 9.0 + vElev * 3.5) * 0.5 + 0.5);
        vec3 col = mix(uColorA, uColorB, clamp(vUv.x * 0.75 + vElev * 0.35, 0.0, 1.0));
        float alpha = edgeX * edgeY * (0.28 + ribbon * 0.72) * uOpacity;
        gl_FragColor = vec4(col, alpha);
      }
    `
  })
  const ribbon = new THREE.Mesh(geo, mat)
  ribbon.rotation.x = -0.58
  ribbon.position.y = -4
  scene.add(ribbon)

  // Floating starlight motes
  const count = 220
  const pos = new Float32Array(count * 3)
  const seeds = new Float32Array(count)
  for (let i = 0; i < count; i++) {
    pos[i * 3] = (seeded(i * 3 + 1) - 0.5) * 86
    pos[i * 3 + 1] = (seeded(i * 3 + 2) - 0.5) * 36
    pos[i * 3 + 2] = (seeded(i * 3 + 3) - 0.5) * 24
    seeds[i] = seeded(i * 7 + 5)
  }
  const pGeo = new THREE.BufferGeometry()
  pGeo.setAttribute('position', new THREE.BufferAttribute(pos, 3))
  pGeo.setAttribute('aSeed', new THREE.BufferAttribute(seeds, 1))
  const pUniforms = {
    uTime: { value: 0 },
    uColor: { value: currentPrimary.clone() },
    uOpacity: { value: 0.55 },
    uPixelRatio: { value: Math.min(window.devicePixelRatio || 1, 2) }
  }
  activeUniforms.push(pUniforms)
  const pMat = new THREE.ShaderMaterial({
    uniforms: pUniforms,
    transparent: true,
    depthWrite: false,
    vertexShader: `
      attribute float aSeed;
      uniform float uTime;
      uniform float uPixelRatio;
      varying float vAlpha;
      void main() {
        vec3 p = position;
        p.y += sin(uTime * 0.6 + aSeed * 12.0) * 1.4;
        p.x += cos(uTime * 0.35 + aSeed * 8.0) * 0.9;
        vec4 mv = modelViewMatrix * vec4(p, 1.0);
        gl_Position = projectionMatrix * mv;
        gl_PointSize = (2.6 + aSeed * 3.8) * uPixelRatio * (38.0 / max(-mv.z, 10.0));
        vAlpha = 0.45 + 0.55 * sin(uTime * 1.1 + aSeed * 15.0);
      }
    `,
    fragmentShader: `
      uniform vec3 uColor;
      uniform float uOpacity;
      varying float vAlpha;
      void main() {
        float d = length(gl_PointCoord - vec2(0.5));
        if (d > 0.5) discard;
        float glow = pow(1.0 - d * 2.0, 1.8);
        gl_FragColor = vec4(uColor, glow * vAlpha * uOpacity);
      }
    `
  })
  scene.add(new THREE.Points(pGeo, pMat))

  sceneUpdater = (elapsed, camera) => {
    const dark = isDarkMode.value
    const scale = intensityScale.value
    uniforms.uTime.value = elapsed
    uniforms.uColorA.value.copy(currentPrimary)
    uniforms.uColorB.value.copy(currentAccent)
    uniforms.uOpacity.value = (dark ? 0.36 : 0.24) * scale
    uniforms.uPointer.value.set(pointer.x, pointer.y)

    pUniforms.uTime.value = elapsed
    pUniforms.uColor.value.copy(dark ? currentPrimary.clone().lerp(new THREE.Color('#ffffff'), 0.45) : currentPrimary)
    pUniforms.uOpacity.value = (dark ? 0.68 : 0.42) * scale

    camera.position.x = pointer.x * 5
    camera.position.y = 12 + pointer.y * 2.5
    camera.lookAt(0, 0, 0)
  }
}

function buildTopology(scene) {
  const group = new THREE.Group()
  scene.add(group)

  const icoGeo = new THREE.IcosahedronGeometry(9.2, 1)
  const edgesGeo = new THREE.EdgesGeometry(icoGeo)
  icoGeo.dispose()
  const wireMat = new THREE.LineBasicMaterial({
    color: currentPrimary.clone(),
    transparent: true,
    opacity: 0.26
  })
  const wireMesh = new THREE.LineSegments(edgesGeo, wireMat)
  group.add(wireMesh)
  activeColorMaterials.push({ mat: wireMat, baseLight: 0.18, baseDark: 0.34 })

  const innerGeo = new THREE.OctahedronGeometry(5.6, 0)
  const innerEdges = new THREE.EdgesGeometry(innerGeo)
  innerGeo.dispose()
  const innerMat = new THREE.LineBasicMaterial({
    color: currentAccent.clone(),
    transparent: true,
    opacity: 0.28
  })
  const innerMesh = new THREE.LineSegments(innerEdges, innerMat)
  group.add(innerMesh)
  activeColorMaterials.push({ mat: innerMat, baseLight: 0.2, baseDark: 0.38, accent: true })

  // Dual precision orbital rings
  const rings = []
  for (const [radius, tiltX, tiltZ] of [[12.6, 1.15, 0.22], [15.4, -0.92, -0.35]]) {
    const segs = 96
    const pts = new Float32Array(segs * 3)
    for (let i = 0; i < segs; i++) {
      const t = (i / segs) * Math.PI * 2
      pts[i * 3] = Math.cos(t) * radius
      pts[i * 3 + 1] = Math.sin(t) * radius
      pts[i * 3 + 2] = 0
    }
    const rGeo = new THREE.BufferGeometry()
    rGeo.setAttribute('position', new THREE.BufferAttribute(pts, 3))
    const rMat = new THREE.LineBasicMaterial({
      color: currentPrimary.clone(),
      transparent: true,
      opacity: 0.22
    })
    const rMesh = new THREE.LineLoop(rGeo, rMat)
    rMesh.rotation.set(tiltX, 0, tiltZ)
    group.add(rMesh)
    rings.push(rMesh)
    activeColorMaterials.push({ mat: rMat, baseLight: 0.16, baseDark: 0.3 })
  }

  // Orbiting telemetry dust
  const nodeCount = 140
  const nodePos = new Float32Array(nodeCount * 3)
  const nodeSeed = new Float32Array(nodeCount)
  for (let i = 0; i < nodeCount; i++) {
    const theta = seeded(i * 3 + 1) * Math.PI * 2
    const phi = Math.acos(2 * seeded(i * 3 + 2) - 1)
    const r = 11.5 + seeded(i * 3 + 3) * 8.5
    nodePos[i * 3] = r * Math.sin(phi) * Math.cos(theta)
    nodePos[i * 3 + 1] = r * Math.sin(phi) * Math.sin(theta)
    nodePos[i * 3 + 2] = r * Math.cos(phi)
    nodeSeed[i] = seeded(i * 5 + 9)
  }
  const nGeo = new THREE.BufferGeometry()
  nGeo.setAttribute('position', new THREE.BufferAttribute(nodePos, 3))
  nGeo.setAttribute('aSeed', new THREE.BufferAttribute(nodeSeed, 1))
  const nUniforms = {
    uTime: { value: 0 },
    uColor: { value: currentPrimary.clone() },
    uOpacity: { value: 0.55 },
    uPixelRatio: { value: Math.min(window.devicePixelRatio || 1, 2) }
  }
  activeUniforms.push(nUniforms)
  const nMat = new THREE.ShaderMaterial({
    uniforms: nUniforms,
    transparent: true,
    depthWrite: false,
    vertexShader: `
      attribute float aSeed;
      uniform float uTime;
      uniform float uPixelRatio;
      varying float vTwinkle;
      void main() {
        vec4 mv = modelViewMatrix * vec4(position, 1.0);
        gl_Position = projectionMatrix * mv;
        gl_PointSize = (2.8 + aSeed * 3.6) * uPixelRatio * (34.0 / max(-mv.z, 10.0));
        vTwinkle = 0.45 + 0.55 * sin(uTime * 1.4 + aSeed * 18.0);
      }
    `,
    fragmentShader: `
      uniform vec3 uColor;
      uniform float uOpacity;
      varying float vTwinkle;
      void main() {
        float d = length(gl_PointCoord - vec2(0.5));
        if (d > 0.5) discard;
        float glow = pow(1.0 - d * 2.0, 1.7);
        gl_FragColor = vec4(uColor, glow * vTwinkle * uOpacity);
      }
    `
  })
  const nodePoints = new THREE.Points(nGeo, nMat)
  group.add(nodePoints)

  sceneUpdater = (elapsed, camera) => {
    const dark = isDarkMode.value
    const scale = intensityScale.value
    wireMesh.rotation.y = elapsed * 0.14
    wireMesh.rotation.x = Math.sin(elapsed * 0.18) * 0.25
    innerMesh.rotation.y = -elapsed * 0.22
    innerMesh.rotation.z = elapsed * 0.16
    rings[0].rotation.z = 0.22 + elapsed * 0.12
    rings[1].rotation.z = -0.35 - elapsed * 0.09
    nodePoints.rotation.y = elapsed * 0.06

    activeColorMaterials.forEach((item) => {
      item.mat.color.copy(item.accent ? currentAccent : currentPrimary)
      item.mat.opacity = (dark ? item.baseDark : item.baseLight) * scale
    })
    nUniforms.uTime.value = elapsed
    nUniforms.uColor.value.copy(dark ? currentPrimary.clone().lerp(new THREE.Color('#ffffff'), 0.4) : currentPrimary)
    nUniforms.uOpacity.value = (dark ? 0.72 : 0.48) * scale

    camera.position.x = pointer.x * 4.5
    camera.position.y = 6 + pointer.y * 3
    camera.lookAt(0, 0, 0)
  }
}

function buildMesh(scene) {
  const cols = 42
  const rows = 20
  const sep = 3.2
  const total = cols * rows
  const pos = new Float32Array(total * 3)
  const ox = ((cols - 1) * sep) / 2
  const oz = ((rows - 1) * sep) / 2
  let k = 0
  for (let ix = 0; ix < cols; ix++) {
    for (let iz = 0; iz < rows; iz++) {
      pos[k++] = ix * sep - ox
      pos[k++] = 0
      pos[k++] = iz * sep - oz
    }
  }
  const geo = new THREE.BufferGeometry()
  geo.setAttribute('position', new THREE.BufferAttribute(pos, 3))
  const uniforms = {
    uTime: { value: 0 },
    uColorA: { value: currentPrimary.clone() },
    uColorB: { value: currentAccent.clone() },
    uOpacity: { value: 0.48 },
    uPointer: { value: new THREE.Vector2(0, 0) },
    uPixelRatio: { value: Math.min(window.devicePixelRatio || 1, 2) }
  }
  activeUniforms.push(uniforms)
  const mat = new THREE.ShaderMaterial({
    uniforms,
    transparent: true,
    depthWrite: false,
    vertexShader: `
      uniform float uTime;
      uniform vec2 uPointer;
      uniform float uPixelRatio;
      varying float vMix;
      varying float vFade;
      void main() {
        vec3 p = position;
        float dist = length(p.xz);
        float ripple = sin(dist * 0.14 - uTime * 1.15) * 2.1;
        float harmonic = cos(p.x * 0.08 + uTime * 0.65) * 1.1 + sin(p.z * 0.11 + uTime * 0.55) * 0.9;
        vec2 normXZ = vec2(p.x / 68.0, p.z / 32.0);
        float ptrDist = length(normXZ - uPointer);
        float ptrBoost = exp(-ptrDist * 3.2) * 3.6;
        p.y = ripple + harmonic + ptrBoost - 6.0;
        vMix = clamp((p.y + 9.0) / 8.0, 0.0, 1.0);
        vFade = smoothstep(74.0, 18.0, dist);
        vec4 mv = modelViewMatrix * vec4(p, 1.0);
        gl_Position = projectionMatrix * mv;
        gl_PointSize = (2.6 + vMix * 2.4) * uPixelRatio * (52.0 / max(-mv.z, 12.0));
      }
    `,
    fragmentShader: `
      uniform vec3 uColorA;
      uniform vec3 uColorB;
      uniform float uOpacity;
      varying float vMix;
      varying float vFade;
      void main() {
        float d = length(gl_PointCoord - vec2(0.5));
        if (d > 0.5) discard;
        float alpha = smoothstep(0.5, 0.12, d) * vFade * uOpacity;
        vec3 col = mix(uColorA, uColorB, vMix);
        gl_FragColor = vec4(col, alpha);
      }
    `
  })
  scene.add(new THREE.Points(geo, mat))

  sceneUpdater = (elapsed, camera) => {
    const dark = isDarkMode.value
    const scale = intensityScale.value
    uniforms.uTime.value = elapsed
    uniforms.uColorA.value.copy(currentPrimary)
    uniforms.uColorB.value.copy(currentAccent)
    uniforms.uOpacity.value = (dark ? 0.68 : 0.44) * scale
    uniforms.uPointer.value.set(pointer.x, -pointer.y)

    camera.position.x = pointer.x * 6
    camera.position.y = 26 + pointer.y * 3
    camera.lookAt(0, -4, 0)
  }
}

function buildConstellation(scene) {
  const count = 64
  const nodes = []
  const pos = new Float32Array(count * 3)
  for (let i = 0; i < count; i++) {
    const x = (seeded(i * 3 + 1) - 0.5) * 74
    const y = (seeded(i * 3 + 2) - 0.5) * 32
    const z = (seeded(i * 3 + 3) - 0.5) * 24
    nodes.push({ x, y, z, bx: x, by: y, bz: z, phase: seeded(i * 5) * Math.PI * 2, speed: 0.45 + seeded(i * 7) * 0.55 })
    pos[i * 3] = x
    pos[i * 3 + 1] = y
    pos[i * 3 + 2] = z
  }
  const pGeo = new THREE.BufferGeometry()
  pGeo.setAttribute('position', new THREE.BufferAttribute(pos, 3))
  const pMat = new THREE.PointsMaterial({
    color: currentPrimary.clone(),
    size: 1.5,
    transparent: true,
    opacity: 0.45,
    depthWrite: false
  })
  scene.add(new THREE.Points(pGeo, pMat))
  activeColorMaterials.push({ mat: pMat, baseLight: 0.38, baseDark: 0.64 })

  const pairs = []
  for (let i = 0; i < count; i++) {
    for (let j = i + 1; j < count; j++) {
      const dx = nodes[i].bx - nodes[j].bx
      const dy = nodes[i].by - nodes[j].by
      const dz = nodes[i].bz - nodes[j].bz
      if (dx * dx + dy * dy + dz * dz < 210) {
        pairs.push([i, j])
      }
    }
  }
  const lPos = new Float32Array(pairs.length * 6)
  const lGeo = new THREE.BufferGeometry()
  lGeo.setAttribute('position', new THREE.BufferAttribute(lPos, 3))
  const lMat = new THREE.LineBasicMaterial({
    color: currentPrimary.clone(),
    transparent: true,
    opacity: 0.14,
    depthWrite: false
  })
  scene.add(new THREE.LineSegments(lGeo, lMat))
  activeColorMaterials.push({ mat: lMat, baseLight: 0.11, baseDark: 0.22 })

  sceneUpdater = (elapsed, camera) => {
    const dark = isDarkMode.value
    const scale = intensityScale.value
    const pArr = pGeo.attributes.position.array
    for (let i = 0; i < count; i++) {
      const n = nodes[i]
      n.x = n.bx + Math.cos(elapsed * n.speed + n.phase) * 1.3
      n.y = n.by + Math.sin(elapsed * n.speed * 0.8 + n.phase) * 1.1
      pArr[i * 3] = n.x
      pArr[i * 3 + 1] = n.y
      pArr[i * 3 + 2] = n.z
    }
    pGeo.attributes.position.needsUpdate = true

    const lArr = lGeo.attributes.position.array
    for (let k = 0; k < pairs.length; k++) {
      const a = nodes[pairs[k][0]]
      const b = nodes[pairs[k][1]]
      lArr[k * 6] = a.x
      lArr[k * 6 + 1] = a.y
      lArr[k * 6 + 2] = a.z
      lArr[k * 6 + 3] = b.x
      lArr[k * 6 + 4] = b.y
      lArr[k * 6 + 5] = b.z
    }
    lGeo.attributes.position.needsUpdate = true

    activeColorMaterials.forEach((item) => {
      item.mat.color.copy(currentPrimary)
      item.mat.opacity = (dark ? item.baseDark : item.baseLight) * scale
    })

    camera.position.x = pointer.x * 4
    camera.position.y = pointer.y * 2.5
    camera.lookAt(0, 0, 0)
  }
}

const presetCam = cameraPresets[props.preset] || cameraPresets.aurora

const { isAvailable, start, stop, renderSingleFrame } = useThreeScene(containerRef, {
  fov: presetCam.fov,
  cameraPos: presetCam.pos,
  lookAt: presetCam.lookAt,
  maxDpr: 1.75,
  targetFps: 45,
  powerPreference: 'low-power',
  onInit({ scene }) {
    syncThemeTargets()
    currentPrimary.copy(targetPrimary)
    currentAccent.copy(targetAccent)
    activeUniforms = []
    activeColorMaterials = []
    sceneUpdater = null

    if (props.preset === 'topology') buildTopology(scene)
    else if (props.preset === 'mesh') buildMesh(scene)
    else if (props.preset === 'constellation') buildConstellation(scene)
    else buildAurora(scene)
  },
  onRender({ elapsed, camera }) {
    currentPrimary.lerp(targetPrimary, 0.08)
    currentAccent.lerp(targetAccent, 0.08)
    pointer.x += (pointer.tx - pointer.x) * 0.06
    pointer.y += (pointer.ty - pointer.y) * 0.06
    if (sceneUpdater) sceneUpdater(elapsed, camera)
  }
})

function onPointerMove(e) {
  if (!props.interactive || !containerRef.value) return
  const rect = containerRef.value.getBoundingClientRect()
  if (rect.width <= 0 || rect.height <= 0) return
  pointer.tx = ((e.clientX - rect.left) / rect.width) * 2 - 1
  pointer.ty = -(((e.clientY - rect.top) / rect.height) * 2 - 1)
}

function onPointerLeave() {
  pointer.tx = 0
  pointer.ty = 0
}

onMounted(() => {
  if (props.interactive) {
    hostElement = containerRef.value?.parentElement
    if (hostElement) {
      hostElement.addEventListener('pointermove', onPointerMove, { passive: true })
      hostElement.addEventListener('pointerleave', onPointerLeave, { passive: true })
    }
  }
  if (props.paused) stop()
})

onBeforeUnmount(() => {
  if (hostElement) {
    hostElement.removeEventListener('pointermove', onPointerMove)
    hostElement.removeEventListener('pointerleave', onPointerLeave)
    hostElement = null
  }
})

watch(() => props.paused, (val) => {
  if (val) stop()
  else start()
})

watch([() => appStore.config.primaryColor, () => appStore.config.darkMode, () => appStore.isDark], () => {
  syncThemeTargets()
  if (props.paused) renderSingleFrame()
})

defineExpose({ isAvailable })
</script>

<style scoped>
.ambient-canvas-container {
  position: absolute;
  inset: 0;
  width: 100%;
  height: 100%;
  overflow: hidden;
  pointer-events: none;
  z-index: 0;
}

.ambient-canvas-container :deep(canvas) {
  display: block;
  width: 100% !important;
  height: 100% !important;
  outline: none;
}

@media (prefers-reduced-motion: reduce) {
  .ambient-canvas-container {
    opacity: 0.3;
  }
}
</style>
