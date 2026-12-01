<template>
  <div
    ref="containerRef"
    class="login-scene-container"
    :class="{ 'is-overlay': overlayMode }"
    aria-hidden="true"
  />
</template>

<script setup>
import { onBeforeUnmount, onMounted, ref, watch } from 'vue'
import * as THREE from 'three'
import { readThemeCssColor, useThreeScene } from './useThreeScene'
import { useAppStore } from '@/pinia/modules/app'

defineOptions({ name: 'LoginScene' })

const props = defineProps({
  /** When an admin-configured custom login image is active, blend gently as an atmospheric WebGL veil. */
  overlayMode: { type: Boolean, default: false }
})

const appStore = useAppStore()
const containerRef = ref(null)
let hostElement = null

const pointer = { x: 0, y: 0, tx: 0, ty: 0 }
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

function seeded(n) {
  const x = Math.sin(n * 91.3458 + 47.23) * 47453.5453
  return x - Math.floor(x)
}

let coreGroup = null
let crystalMesh = null
let outerWire = null
let innerWire = null
let ringA = null
let ringB = null
let ringC = null
let rimLight = null
let crystalMat = null
let outerWireMat = null
let innerWireMat = null
let ringAMat = null
let ringBMat = null
let ringCMat = null
let starUniforms = null
let floorUniforms = null

const { isAvailable, renderSingleFrame } = useThreeScene(containerRef, {
  fov: 44,
  cameraPos: [0, 3.5, 29],
  lookAt: [0, 0, 0],
  maxDpr: 2,
  onInit({ scene }) {
    syncThemeTargets()
    currentPrimary.copy(targetPrimary)
    currentAccent.copy(targetAccent)

    // Lighting for sculpted glass crystal
    scene.add(new THREE.AmbientLight('#c7d2fe', 0.9))
    const keyLight = new THREE.DirectionalLight('#ffffff', 2.2)
    keyLight.position.set(10, 14, 16)
    scene.add(keyLight)

    rimLight = new THREE.PointLight(currentPrimary.clone(), 42, 60)
    rimLight.position.set(-12, -8, 12)
    scene.add(rimLight)

    const accentLight = new THREE.PointLight(currentAccent.clone(), 28, 55)
    accentLight.position.set(12, 9, -8)
    scene.add(accentLight)

    // Central architectural crystal assembly
    coreGroup = new THREE.Group()
    coreGroup.position.set(0, 0.8, 0)
    scene.add(coreGroup)

    const icoGeo = new THREE.IcosahedronGeometry(4.4, 1)
    crystalMat = new THREE.MeshPhysicalMaterial({
      color: currentPrimary.clone(),
      emissive: currentPrimary.clone(),
      emissiveIntensity: 0.22,
      metalness: 0.25,
      roughness: 0.18,
      transparent: true,
      opacity: props.overlayMode ? 0.22 : 0.42,
      flatShading: true
    })
    crystalMesh = new THREE.Mesh(icoGeo, crystalMat)
    coreGroup.add(crystalMesh)

    const outerEdges = new THREE.EdgesGeometry(new THREE.IcosahedronGeometry(5.35, 1))
    outerWireMat = new THREE.LineBasicMaterial({
      color: currentPrimary.clone().lerp(new THREE.Color('#ffffff'), 0.45),
      transparent: true,
      opacity: props.overlayMode ? 0.34 : 0.56
    })
    outerWire = new THREE.LineSegments(outerEdges, outerWireMat)
    coreGroup.add(outerWire)

    const innerEdges = new THREE.EdgesGeometry(new THREE.OctahedronGeometry(2.85, 0))
    innerWireMat = new THREE.LineBasicMaterial({
      color: currentAccent.clone().lerp(new THREE.Color('#ffffff'), 0.45),
      transparent: true,
      opacity: props.overlayMode ? 0.4 : 0.65
    })
    innerWire = new THREE.LineSegments(innerEdges, innerWireMat)
    coreGroup.add(innerWire)

    // Precision gimbal rings
    const makeRing = (radius, tube, color, opacity) => {
      const mat = new THREE.MeshBasicMaterial({ color, transparent: true, opacity })
      const mesh = new THREE.Mesh(new THREE.TorusGeometry(radius, tube, 8, 128), mat)
      return { mesh, mat }
    }

    const rA = makeRing(7.4, 0.032, currentPrimary.clone().lerp(new THREE.Color('#ffffff'), 0.35), props.overlayMode ? 0.32 : 0.52)
    ringA = rA.mesh
    ringAMat = rA.mat
    ringA.rotation.set(1.18, 0.3, 0)
    coreGroup.add(ringA)

    const rB = makeRing(9.1, 0.024, currentAccent.clone().lerp(new THREE.Color('#ffffff'), 0.35), props.overlayMode ? 0.24 : 0.42)
    ringB = rB.mesh
    ringBMat = rB.mat
    ringB.rotation.set(-0.95, 0.55, 0.3)
    coreGroup.add(ringB)

    const rC = makeRing(10.8, 0.018, '#e2e8f0', props.overlayMode ? 0.14 : 0.24)
    ringC = rC.mesh
    ringCMat = rC.mat
    ringC.rotation.set(0.35, -0.8, 0.6)
    coreGroup.add(ringC)

    // Luminous orbital dust cloud (GPU shader)
    const count = 480
    const pos = new Float32Array(count * 3)
    const seeds = new Float32Array(count)
    for (let i = 0; i < count; i++) {
      const angle = seeded(i * 3 + 1) * Math.PI * 2
      const radius = 6.2 + seeded(i * 3 + 2) * 14.5
      const y = (seeded(i * 3 + 3) - 0.5) * 14.0
      pos[i * 3] = Math.cos(angle) * radius
      pos[i * 3 + 1] = y
      pos[i * 3 + 2] = Math.sin(angle) * radius
      seeds[i] = seeded(i * 7 + 2)
    }
    const starGeo = new THREE.BufferGeometry()
    starGeo.setAttribute('position', new THREE.BufferAttribute(pos, 3))
    starGeo.setAttribute('aSeed', new THREE.BufferAttribute(seeds, 1))
    starUniforms = {
      uTime: { value: 0 },
      uColorA: { value: currentPrimary.clone().lerp(new THREE.Color('#ffffff'), 0.42) },
      uColorB: { value: currentAccent.clone().lerp(new THREE.Color('#ffffff'), 0.42) },
      uOpacity: { value: props.overlayMode ? 0.55 : 0.82 },
      uPixelRatio: { value: Math.min(window.devicePixelRatio || 1, 2) }
    }
    const starMat = new THREE.ShaderMaterial({
      uniforms: starUniforms,
      transparent: true,
      depthWrite: false,
      blending: THREE.AdditiveBlending,
      vertexShader: `
        attribute float aSeed;
        uniform float uTime;
        uniform float uPixelRatio;
        varying float vMix;
        varying float vTwinkle;
        void main() {
          float angle = uTime * (0.08 + aSeed * 0.14) * (aSeed > 0.5 ? 1.0 : -1.0);
          float c = cos(angle);
          float s = sin(angle);
          vec3 p = position;
          p.xz = mat2(c, -s, s, c) * p.xz;
          p.y += sin(uTime * 0.7 + aSeed * 12.0) * 0.8;
          vec4 mv = modelViewMatrix * vec4(p, 1.0);
          gl_Position = projectionMatrix * mv;
          gl_PointSize = (2.4 + aSeed * 4.2) * uPixelRatio * (26.0 / max(-mv.z, 8.0));
          vMix = aSeed;
          vTwinkle = 0.45 + 0.55 * sin(uTime * 1.5 + aSeed * 20.0);
        }
      `,
      fragmentShader: `
        uniform vec3 uColorA;
        uniform vec3 uColorB;
        uniform float uOpacity;
        varying float vMix;
        varying float vTwinkle;
        void main() {
          float d = length(gl_PointCoord - vec2(0.5));
          if (d > 0.5) discard;
          float glow = pow(1.0 - d * 2.0, 1.75);
          vec3 col = mix(uColorA, uColorB, vMix);
          gl_FragColor = vec4(col, glow * vTwinkle * uOpacity);
        }
      `
    })
    scene.add(new THREE.Points(starGeo, starMat))

    // Subtle precision coordinate horizon wave underneath
    const cols = 38
    const rows = 22
    const sep = 1.6
    const floorPos = new Float32Array(cols * rows * 3)
    let k = 0
    for (let ix = 0; ix < cols; ix++) {
      for (let iz = 0; iz < rows; iz++) {
        floorPos[k++] = (ix - (cols - 1) / 2) * sep
        floorPos[k++] = -8.8
        floorPos[k++] = (iz - (rows - 1) / 2) * sep
      }
    }
    const floorGeo = new THREE.BufferGeometry()
    floorGeo.setAttribute('position', new THREE.BufferAttribute(floorPos, 3))
    floorUniforms = {
      uTime: { value: 0 },
      uColor: { value: currentPrimary.clone().lerp(new THREE.Color('#ffffff'), 0.25) },
      uOpacity: { value: props.overlayMode ? 0.22 : 0.46 },
      uPixelRatio: { value: Math.min(window.devicePixelRatio || 1, 2) }
    }
    const floorMat = new THREE.ShaderMaterial({
      uniforms: floorUniforms,
      transparent: true,
      depthWrite: false,
      vertexShader: `
        uniform float uTime;
        uniform float uPixelRatio;
        varying float vFade;
        void main() {
          vec3 p = position;
          float dist = length(p.xz);
          p.y += sin(dist * 0.28 - uTime * 1.1) * 0.75 + cos(p.x * 0.16 + uTime * 0.6) * 0.45;
          vFade = smoothstep(32.0, 6.0, dist);
          vec4 mv = modelViewMatrix * vec4(p, 1.0);
          gl_Position = projectionMatrix * mv;
          gl_PointSize = 2.4 * uPixelRatio * (26.0 / max(-mv.z, 8.0));
        }
      `,
      fragmentShader: `
        uniform vec3 uColor;
        uniform float uOpacity;
        varying float vFade;
        void main() {
          float d = length(gl_PointCoord - vec2(0.5));
          if (d > 0.5) discard;
          gl_FragColor = vec4(uColor, smoothstep(0.5, 0.1, d) * vFade * uOpacity);
        }
      `
    })
    scene.add(new THREE.Points(floorGeo, floorMat))
  },
  onRender({ elapsed, delta, camera }) {
    currentPrimary.lerp(targetPrimary, 0.08)
    currentAccent.lerp(targetAccent, 0.08)
    pointer.x += (pointer.tx - pointer.x) * 0.05
    pointer.y += (pointer.ty - pointer.y) * 0.05

    const white = new THREE.Color('#ffffff')
    const lightPrimary = currentPrimary.clone().lerp(white, 0.42)
    const lightAccent = currentAccent.clone().lerp(white, 0.42)

    if (crystalMat) {
      crystalMat.color.copy(currentPrimary)
      crystalMat.emissive.copy(currentPrimary)
      crystalMat.opacity = props.overlayMode ? 0.22 : 0.42
    }
    if (outerWireMat) {
      outerWireMat.color.copy(lightPrimary)
      outerWireMat.opacity = props.overlayMode ? 0.34 : 0.56
    }
    if (innerWireMat) {
      innerWireMat.color.copy(lightAccent)
      innerWireMat.opacity = props.overlayMode ? 0.4 : 0.65
    }
    if (ringAMat) {
      ringAMat.color.copy(lightPrimary)
      ringAMat.opacity = props.overlayMode ? 0.32 : 0.52
    }
    if (ringBMat) {
      ringBMat.color.copy(lightAccent)
      ringBMat.opacity = props.overlayMode ? 0.24 : 0.42
    }
    if (ringCMat) {
      ringCMat.opacity = props.overlayMode ? 0.14 : 0.24
    }
    if (rimLight) rimLight.color.copy(currentPrimary)

    if (starUniforms) {
      starUniforms.uTime.value = elapsed
      starUniforms.uColorA.value.copy(lightPrimary)
      starUniforms.uColorB.value.copy(lightAccent)
      starUniforms.uOpacity.value = props.overlayMode ? 0.55 : 0.82
    }
    if (floorUniforms) {
      floorUniforms.uTime.value = elapsed
      floorUniforms.uColor.value.copy(lightPrimary)
      floorUniforms.uOpacity.value = props.overlayMode ? 0.22 : 0.46
    }

    if (coreGroup) {
      const dt = Math.min(delta || 0.016, 0.05)
      crystalMesh.rotation.y += dt * 0.22
      crystalMesh.rotation.x += dt * 0.11
      outerWire.rotation.y -= dt * 0.14
      outerWire.rotation.z += dt * 0.08
      innerWire.rotation.y += dt * 0.38
      innerWire.rotation.x -= dt * 0.24
      ringA.rotation.z += dt * 0.18
      ringB.rotation.z -= dt * 0.14
      ringC.rotation.x += dt * 0.09
      coreGroup.position.y = 0.8 + Math.sin(elapsed * 0.75) * 0.45
    }

    camera.position.x = pointer.x * 4.2
    camera.position.y = 3.5 + pointer.y * 2.4
    camera.lookAt(0, 0.4, 0)
  }
})

function handlePointerMove(e) {
  if (!containerRef.value) return
  const rect = containerRef.value.getBoundingClientRect()
  if (rect.width <= 0 || rect.height <= 0) return
  pointer.tx = ((e.clientX - rect.left) / rect.width) * 2 - 1
  pointer.ty = -(((e.clientY - rect.top) / rect.height) * 2 - 1)
}

function handlePointerLeave() {
  pointer.tx = 0
  pointer.ty = 0
}

onMounted(() => {
  hostElement = containerRef.value?.parentElement
  if (hostElement) {
    hostElement.addEventListener('pointermove', handlePointerMove, { passive: true })
    hostElement.addEventListener('pointerleave', handlePointerLeave, { passive: true })
  }
})

onBeforeUnmount(() => {
  if (hostElement) {
    hostElement.removeEventListener('pointermove', handlePointerMove)
    hostElement.removeEventListener('pointerleave', handlePointerLeave)
    hostElement = null
  }
})

watch([() => appStore.config.primaryColor, () => appStore.config.darkMode, () => props.overlayMode], () => {
  syncThemeTargets()
  renderSingleFrame()
})

defineExpose({ isAvailable })
</script>

<style scoped>
.login-scene-container {
  position: absolute;
  inset: 0;
  width: 100%;
  height: 100%;
  overflow: hidden;
  pointer-events: none;
  z-index: 1;
}

.login-scene-container.is-overlay {
  mix-blend-mode: screen;
  opacity: 0.72;
}

.login-scene-container :deep(canvas) {
  display: block;
  width: 100% !important;
  height: 100% !important;
  outline: none;
}

@media (prefers-reduced-motion: reduce) {
  .login-scene-container {
    opacity: 0.45;
  }
}
</style>
