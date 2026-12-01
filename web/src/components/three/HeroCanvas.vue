<template>
  <div
    ref="containerRef"
    class="hero-canvas-container"
    aria-hidden="true"
  />
</template>

<script setup>
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import * as THREE from 'three'
import { readThemeCssColor, useThreeScene } from './useThreeScene'
import { useAppStore } from '@/pinia/modules/app'

defineOptions({ name: 'HeroCanvas' })

const props = defineProps({
  particleCountX: { type: Number, default: 52 },
  particleCountY: { type: Number, default: 24 },
  separation: { type: Number, default: 7.8 },
  paused: { type: Boolean, default: false }
})

const appStore = useAppStore()
const containerRef = ref(null)

let cameraRef = null
let hostElement = null

// Theme color smooth lerping
const targetPrimary = new THREE.Color('#6d5dfb')
const currentPrimary = new THREE.Color('#6d5dfb')
const targetAccent = new THREE.Color('#0ea5e9')
const currentAccent = new THREE.Color('#0ea5e9')
const brightMix = new THREE.Color()
const whiteColor = new THREE.Color('#ffffff')

// Scene elements
let floorShaderUniforms = null
let hubGyroGroup = null
let hubGyroOuterMat = null
let hubGyroInnerMat = null
let hubCoreMat = null

let hubGeometry = null
let hubMaterial = null
let nodeGeometry = null
let nodeMaterial = null
let linkGeometry = null
let linkMaterial = null
let pulseGeometry = null
let pulseMaterial = null
let motesGeometry = null
let motesMaterial = null
const radarRings = []

const pointer = {
  x: 0,
  y: 0,
  targetX: 0,
  targetY: 0,
  active: false
}

function seededRandom(seed) {
  const x = Math.sin(seed * 127.1 + 311.7) * 43758.5453123
  return x - Math.floor(x)
}

function createBloomTexture({ innerColor = 'rgba(255, 255, 255, 1)', midColor = 'rgba(199, 210, 254, 0.8)', outerColor = 'rgba(109, 93, 251, 0.28)', size = 128 } = {}) {
  const canvas = document.createElement('canvas')
  canvas.width = size
  canvas.height = size
  const ctx = canvas.getContext('2d')
  if (!ctx) return null

  const center = size / 2
  const gradient = ctx.createRadialGradient(center, center, 0, center, center, center)
  gradient.addColorStop(0, innerColor)
  gradient.addColorStop(0.2, 'rgba(255, 255, 255, 0.92)')
  gradient.addColorStop(0.45, midColor)
  gradient.addColorStop(0.76, outerColor)
  gradient.addColorStop(1, 'rgba(0, 0, 0, 0)')

  ctx.fillStyle = gradient
  ctx.beginPath()
  ctx.arc(center, center, center, 0, Math.PI * 2)
  ctx.fill()

  const tex = new THREE.CanvasTexture(canvas)
  tex.needsUpdate = true
  return tex
}

function createRingGeometry(radius = 1, segments = 80) {
  const positions = new Float32Array(segments * 3)
  for (let i = 0; i < segments; i++) {
    const theta = (i / segments) * Math.PI * 2
    positions[i * 3] = Math.cos(theta) * radius
    positions[i * 3 + 1] = 0
    positions[i * 3 + 2] = Math.sin(theta) * radius
  }
  const geo = new THREE.BufferGeometry()
  geo.setAttribute('position', new THREE.BufferAttribute(positions, 3))
  return geo
}

const isDarkMode = computed(() => {
  if (typeof document !== 'undefined') {
    return document.documentElement.classList.contains('dark') || appStore.config.darkMode === 'dark'
  }
  return false
})

function syncThemeTargets() {
  const primaryHex = appStore.config.primaryColor || readThemeCssColor('--na-primary', '#6d5dfb')
  const accentHex = readThemeCssColor('--na-chart-2', '#0ea5e9')
  targetPrimary.set(primaryHex)
  targetAccent.set(accentHex)
}

function applyMaterialColors() {
  const dark = isDarkMode.value
  brightMix.copy(currentPrimary).lerp(whiteColor, dark ? 0.58 : 0.25)

  if (hubMaterial) {
    hubMaterial.color.copy(brightMix)
    hubMaterial.opacity = dark ? 0.94 : 0.78
    hubMaterial.size = dark ? 14.5 : 11.5
  }
  if (nodeMaterial) {
    nodeMaterial.color.copy(currentPrimary)
    nodeMaterial.opacity = dark ? 0.84 : 0.62
    nodeMaterial.size = dark ? 7.2 : 5.8
  }
  if (pulseMaterial) {
    pulseMaterial.color.copy(brightMix)
    pulseMaterial.opacity = dark ? 0.96 : 0.8
    pulseMaterial.size = dark ? 9.2 : 7.4
  }
  if (linkMaterial) {
    linkMaterial.color.copy(currentPrimary)
    linkMaterial.opacity = dark ? 0.26 : 0.14
  }
  if (motesMaterial) {
    motesMaterial.color.copy(brightMix)
    motesMaterial.opacity = dark ? 0.78 : 0.45
    motesMaterial.size = dark ? 5.8 : 4.5
  }
  if (hubGyroOuterMat) {
    hubGyroOuterMat.color.copy(currentPrimary)
    hubGyroOuterMat.opacity = dark ? 0.32 : 0.18
  }
  if (hubGyroInnerMat) {
    hubGyroInnerMat.color.copy(currentAccent)
    hubGyroInnerMat.opacity = dark ? 0.36 : 0.2
  }
  if (hubCoreMat) {
    hubCoreMat.color.copy(brightMix)
    hubCoreMat.opacity = dark ? 0.32 : 0.16
  }
  radarRings.forEach((ring) => {
    if (ring.material) ring.material.color.copy(brightMix)
  })
  if (floorShaderUniforms) {
    floorShaderUniforms.uColorA.value.copy(currentPrimary)
    floorShaderUniforms.uColorB.value.copy(currentAccent)
    floorShaderUniforms.uOpacity.value = dark ? 0.72 : 0.44
  }
}

function handlePointerMove(e) {
  if (!containerRef.value) return
  const rect = containerRef.value.getBoundingClientRect()
  if (rect.width <= 0 || rect.height <= 0) return
  pointer.targetX = ((e.clientX - rect.left) / rect.width) * 2 - 1
  pointer.targetY = -(((e.clientY - rect.top) / rect.height) * 2 - 1)
  pointer.active = true
}

function handlePointerLeave() {
  pointer.active = false
  pointer.targetX = 0
  pointer.targetY = 0
}

const HUB_SPECS = [
  { name: 'HQ', pos: [0, 8, -4], phase: 0 },
  { name: 'Equipment', pos: [-38, 12, -18], phase: 1.2 },
  { name: 'IT_Cloud', pos: [36, 15, -14], phase: 2.1 },
  { name: 'Logistics', pos: [-26, 3, 16], phase: 3.4 },
  { name: 'Finance', pos: [28, 5, 18], phase: 4.6 },
  { name: 'RiskRadar', pos: [-2, 22, -26], phase: 5.5 }
]

const constellationNodes = []
const constellationLinks = []
const nodeToLinks = []
const telemetryPulses = []

function buildAssetConstellation() {
  const hubCount = HUB_SPECS.length
  const hubIdxList = []

  HUB_SPECS.forEach((hub, idx) => {
    hubIdxList.push(constellationNodes.length)
    constellationNodes.push({
      x: hub.pos[0],
      y: hub.pos[1],
      z: hub.pos[2],
      baseX: hub.pos[0],
      baseY: hub.pos[1],
      baseZ: hub.pos[2],
      isHub: true,
      phase: hub.phase,
      speed: 0.68 + idx * 0.11
    })
  })

  HUB_SPECS.forEach((hub, hIdx) => {
    const satCount = 5 + (hIdx % 2)
    for (let s = 0; s < satCount; s++) {
      const seed = hIdx * 10 + s + 1
      const angle = (s / satCount) * Math.PI * 2 + seededRandom(seed * 3) * 0.55
      const dist = 9.5 + seededRandom(seed * 7) * 8.5
      const yOff = (seededRandom(seed * 13) - 0.5) * 9.0
      const sx = hub.pos[0] + Math.cos(angle) * dist
      const sy = Math.max(1, hub.pos[1] + yOff)
      const sz = hub.pos[2] + Math.sin(angle) * (dist * 0.85)

      constellationNodes.push({
        x: sx,
        y: sy,
        z: sz,
        baseX: sx,
        baseY: sy,
        baseZ: sz,
        isHub: false,
        phase: seed * 1.5,
        speed: 0.78 + seededRandom(seed * 19) * 0.42
      })
    }
  })

  for (let i = 0; i < constellationNodes.length; i++) nodeToLinks.push([])

  function addLink(fromIdx, toIdx) {
    if (fromIdx >= 0 && fromIdx < constellationNodes.length && toIdx >= 0 && toIdx < constellationNodes.length && fromIdx !== toIdx) {
      const linkIdx = constellationLinks.length
      constellationLinks.push({ from: fromIdx, to: toIdx })
      nodeToLinks[fromIdx].push(linkIdx)
      nodeToLinks[toIdx].push(linkIdx)
    }
  }

  const backbonePairs = [
    [0, 1], [0, 2], [0, 3], [0, 4], [0, 5],
    [1, 3], [2, 4], [1, 5], [2, 5], [3, 4]
  ]
  backbonePairs.forEach(([a, b]) => addLink(hubIdxList[a], hubIdxList[b]))

  let curClusterStart = hubCount
  HUB_SPECS.forEach((_, hIdx) => {
    const satCount = 5 + (hIdx % 2)
    for (let s = 0; s < satCount; s++) {
      const sIdx = curClusterStart + s
      addLink(hubIdxList[hIdx], sIdx)
      if (s > 0) addLink(sIdx - 1, sIdx)
    }
    addLink(curClusterStart + satCount - 1, curClusterStart)
    curClusterStart += satCount
  })

  addLink(hubCount + 1, hubCount + 8)
  addLink(hubCount + 14, hubCount + 22)
  addLink(hubCount + 3, hubCount + 28)

  const pulseCount = 32
  for (let p = 0; p < pulseCount; p++) {
    const linkIdx = Math.floor(seededRandom(p * 17) * constellationLinks.length)
    telemetryPulses.push({
      linkIdx,
      progress: seededRandom(p * 23),
      speed: 0.28 + seededRandom(p * 31) * 0.4,
      forward: seededRandom(p * 47) > 0.5
    })
  }
}

const { isAvailable, start, stop, renderSingleFrame } = useThreeScene(containerRef, {
  fov: 48,
  cameraPos: [0, 44, 108],
  lookAt: [0, 4, -4],
  maxDpr: 2,
  onInit({ scene, camera }) {
    cameraRef = camera
    syncThemeTargets()
    currentPrimary.copy(targetPrimary)
    currentAccent.copy(targetAccent)

    constellationNodes.length = 0
    constellationLinks.length = 0
    nodeToLinks.length = 0
    telemetryPulses.length = 0
    radarRings.length = 0
    buildAssetConstellation()

    const hubTexture = createBloomTexture({ size: 128 })
    const nodeTexture = createBloomTexture({ size: 96 })
    const pulseTexture = createBloomTexture({
      innerColor: 'rgba(255, 255, 255, 1)',
      midColor: 'rgba(255, 255, 255, 0.96)',
      outerColor: 'rgba(129, 140, 248, 0.45)',
      size: 96
    })

    // 1. Asset Hub Points
    const hubPositions = new Float32Array(HUB_SPECS.length * 3)
    for (let h = 0; h < HUB_SPECS.length; h++) {
      hubPositions[h * 3] = constellationNodes[h].x
      hubPositions[h * 3 + 1] = constellationNodes[h].y
      hubPositions[h * 3 + 2] = constellationNodes[h].z
    }
    hubGeometry = new THREE.BufferGeometry()
    hubGeometry.setAttribute('position', new THREE.BufferAttribute(hubPositions, 3))
    hubMaterial = new THREE.PointsMaterial({
      size: 13,
      map: hubTexture,
      transparent: true,
      opacity: 0.85,
      depthWrite: false
    })
    scene.add(new THREE.Points(hubGeometry, hubMaterial))

    // 2. Sculpted 3D Gyroscopic Wireframe around HQ Hub
    hubGyroGroup = new THREE.Group()
    hubGyroGroup.position.set(HUB_SPECS[0].pos[0], HUB_SPECS[0].pos[1], HUB_SPECS[0].pos[2])

    const outerRingGeo = createRingGeometry(11.5, 72)
    hubGyroOuterMat = new THREE.LineBasicMaterial({ color: currentPrimary.clone(), transparent: true, opacity: 0.24, depthWrite: false })
    const outerGyro = new THREE.LineLoop(outerRingGeo, hubGyroOuterMat)
    outerGyro.rotation.x = 0.45
    hubGyroGroup.add(outerGyro)

    const innerRingGeo = createRingGeometry(7.8, 64)
    hubGyroInnerMat = new THREE.LineBasicMaterial({ color: currentAccent.clone(), transparent: true, opacity: 0.28, depthWrite: false })
    const innerGyro = new THREE.LineLoop(innerRingGeo, hubGyroInnerMat)
    innerGyro.rotation.set(-0.6, 0.3, 0.5)
    hubGyroGroup.add(innerGyro)

    const coreIco = new THREE.IcosahedronGeometry(4.2, 0)
    const coreEdges = new THREE.EdgesGeometry(coreIco)
    coreIco.dispose()
    hubCoreMat = new THREE.LineBasicMaterial({ color: currentPrimary.clone(), transparent: true, opacity: 0.22, depthWrite: false })
    hubGyroGroup.add(new THREE.LineSegments(coreEdges, hubCoreMat))
    scene.add(hubGyroGroup)

    // 3. Satellite Nodes
    const satCount = constellationNodes.length - HUB_SPECS.length
    const satPositions = new Float32Array(satCount * 3)
    for (let s = 0; s < satCount; s++) {
      const node = constellationNodes[HUB_SPECS.length + s]
      satPositions[s * 3] = node.x
      satPositions[s * 3 + 1] = node.y
      satPositions[s * 3 + 2] = node.z
    }
    nodeGeometry = new THREE.BufferGeometry()
    nodeGeometry.setAttribute('position', new THREE.BufferAttribute(satPositions, 3))
    nodeMaterial = new THREE.PointsMaterial({
      size: 6.5,
      map: nodeTexture,
      transparent: true,
      opacity: 0.72,
      depthWrite: false
    })
    scene.add(new THREE.Points(nodeGeometry, nodeMaterial))

    // 4. Topology Conduit Lines
    const linkPositions = new Float32Array(constellationLinks.length * 6)
    linkGeometry = new THREE.BufferGeometry()
    linkGeometry.setAttribute('position', new THREE.BufferAttribute(linkPositions, 3))
    linkMaterial = new THREE.LineBasicMaterial({
      color: currentPrimary.clone(),
      transparent: true,
      opacity: 0.18,
      depthWrite: false
    })
    scene.add(new THREE.LineSegments(linkGeometry, linkMaterial))

    // 5. Flowing Telemetry Pulses
    const pulsePositions = new Float32Array(telemetryPulses.length * 3)
    pulseGeometry = new THREE.BufferGeometry()
    pulseGeometry.setAttribute('position', new THREE.BufferAttribute(pulsePositions, 3))
    pulseMaterial = new THREE.PointsMaterial({
      size: 8.5,
      map: pulseTexture,
      transparent: true,
      opacity: 0.88,
      depthWrite: false,
      blending: THREE.AdditiveBlending
    })
    scene.add(new THREE.Points(pulseGeometry, pulseMaterial))

    // 6. Concentric Radar Waves
    const radarCenter = HUB_SPECS[0].pos
    const ringBaseGeo = createRingGeometry(1, 80)
    ;[0, 28, 56].forEach((offset) => {
      const ringMat = new THREE.LineBasicMaterial({
        color: currentPrimary.clone(),
        transparent: true,
        opacity: 0.25,
        depthWrite: false
      })
      const ringMesh = new THREE.LineLoop(ringBaseGeo, ringMat)
      ringMesh.position.set(radarCenter[0], radarCenter[1] - 0.5, radarCenter[2])
      scene.add(ringMesh)
      radarRings.push({ mesh: ringMesh, material: ringMat, offset })
    })

    // 7. GPU-Accelerated GLSL Harmonic Coordinate Wave Field (radial vignette, pointer ripple, dual-hue glow)
    const countX = props.particleCountX
    const countY = props.particleCountY
    const sep = props.separation
    const totalFloor = countX * countY
    const floorPos = new Float32Array(totalFloor * 3)
    const offsetX = ((countX - 1) * sep) / 2
    const offsetZ = ((countY - 1) * sep) / 2
    let fIdx = 0
    for (let ix = 0; ix < countX; ix++) {
      for (let iy = 0; iy < countY; iy++) {
        floorPos[fIdx++] = ix * sep - offsetX
        floorPos[fIdx++] = -18
        floorPos[fIdx++] = iy * sep - offsetZ
      }
    }
    const floorGeo = new THREE.BufferGeometry()
    floorGeo.setAttribute('position', new THREE.BufferAttribute(floorPos, 3))

    floorShaderUniforms = {
      uTime: { value: 0 },
      uPointer: { value: new THREE.Vector2(0, 0) },
      uColorA: { value: currentPrimary.clone() },
      uColorB: { value: currentAccent.clone() },
      uOpacity: { value: 0.55 },
      uMaxRadius: { value: Math.max(offsetX, offsetZ) * 1.15 },
      uPixelRatio: { value: Math.min(window.devicePixelRatio || 1, 2) }
    }
    const floorMat = new THREE.ShaderMaterial({
      uniforms: floorShaderUniforms,
      transparent: true,
      depthWrite: false,
      vertexShader: `
        uniform float uTime;
        uniform vec2 uPointer;
        uniform float uMaxRadius;
        uniform float uPixelRatio;
        varying float vElevation;
        varying float vFade;
        void main() {
          vec3 p = position;
          float dist = length(p.xz);
          float ripple = sin(dist * 0.085 - uTime * 1.25) * 1.85;
          float waveX = cos(p.x * 0.032 + uTime * 0.72) * 1.1;
          float waveZ = sin(p.z * 0.042 + uTime * 0.62) * 0.85;
          vec2 normPos = vec2(p.x / max(uMaxRadius * 0.75, 1.0), p.z / max(uMaxRadius * 0.55, 1.0));
          float pDist = length(normPos - uPointer);
          float pointerLift = exp(-pDist * 2.4) * 7.2;
          float dy = ripple + waveX + waveZ + pointerLift;
          p.y += dy;
          vElevation = clamp((dy + 3.5) / 11.0, 0.0, 1.0);
          vFade = smoothstep(uMaxRadius, uMaxRadius * 0.24, dist);
          vec4 mv = modelViewMatrix * vec4(p, 1.0);
          gl_Position = projectionMatrix * mv;
          gl_PointSize = (2.6 + vElevation * 3.0) * uPixelRatio * (92.0 / max(-mv.z, 20.0));
        }
      `,
      fragmentShader: `
        uniform vec3 uColorA;
        uniform vec3 uColorB;
        uniform float uOpacity;
        varying float vElevation;
        varying float vFade;
        void main() {
          float d = length(gl_PointCoord - vec2(0.5));
          if (d > 0.5) discard;
          float soft = pow(1.0 - d * 2.0, 1.55);
          vec3 col = mix(uColorA, uColorB, vElevation * 0.78);
          gl_FragColor = vec4(col, soft * vFade * uOpacity);
        }
      `
    })
    scene.add(new THREE.Points(floorGeo, floorMat))

    // 8. Ambient Floating Motes
    const moteCount = 34
    const motePositions = new Float32Array(moteCount * 3)
    for (let m = 0; m < moteCount * 3; m += 3) {
      motePositions[m] = (seededRandom(m + 1) - 0.5) * offsetX * 1.55
      motePositions[m + 1] = 6 + seededRandom(m + 3) * 26
      motePositions[m + 2] = (seededRandom(m + 5) - 0.5) * offsetZ * 1.4
    }
    motesGeometry = new THREE.BufferGeometry()
    motesGeometry.setAttribute('position', new THREE.BufferAttribute(motePositions, 3))
    motesMaterial = new THREE.PointsMaterial({
      size: 5.5,
      map: hubTexture,
      transparent: true,
      opacity: 0.6,
      depthWrite: false
    })
    scene.add(new THREE.Points(motesGeometry, motesMaterial))

    applyMaterialColors()
  },
  onRender({ elapsed, delta }) {
    if (!hubGeometry || !linkGeometry) return

    // Smoothly transition theme colors
    currentPrimary.lerp(targetPrimary, 0.08)
    currentAccent.lerp(targetAccent, 0.08)
    applyMaterialColors()

    const isPaused = props.paused
    const dt = isPaused ? 0 : Math.min(delta || 0.016, 0.05)
    const time = elapsed * 1.02

    pointer.x += (pointer.targetX - pointer.x) * 0.055
    pointer.y += (pointer.targetY - pointer.y) * 0.055

    if (cameraRef) {
      cameraRef.position.x = pointer.x * 13
      cameraRef.position.y = 44 + pointer.y * 5.5
      cameraRef.lookAt(pointer.x * 3.5, 4 + pointer.y * 2, -4)
    }

    if (floorShaderUniforms) {
      if (!isPaused) floorShaderUniforms.uTime.value = time
      floorShaderUniforms.uPointer.value.set(pointer.x, -pointer.y)
    }

    // 1. Animate Constellation Nodes
    for (let i = 0; i < constellationNodes.length; i++) {
      const node = constellationNodes[i]
      if (!isPaused) node.phase += dt * node.speed
      node.y = node.baseY + Math.sin(node.phase) * (node.isHub ? 1.25 : 0.78)
      node.x = node.baseX + Math.cos(node.phase * 0.8) * (node.isHub ? 0.55 : 0.36)
    }

    if (hubGyroGroup) {
      hubGyroGroup.position.set(constellationNodes[0].x, constellationNodes[0].y, constellationNodes[0].z)
      if (!isPaused) {
        hubGyroGroup.rotation.y += dt * 0.24
        hubGyroGroup.children[0].rotation.z += dt * 0.18
        hubGyroGroup.children[1].rotation.x -= dt * 0.22
        hubGyroGroup.children[2].rotation.y -= dt * 0.32
      }
    }

    const hubPosArray = hubGeometry.attributes.position.array
    for (let h = 0; h < HUB_SPECS.length; h++) {
      hubPosArray[h * 3] = constellationNodes[h].x
      hubPosArray[h * 3 + 1] = constellationNodes[h].y
      hubPosArray[h * 3 + 2] = constellationNodes[h].z
    }
    hubGeometry.attributes.position.needsUpdate = true

    const satPosArray = nodeGeometry.attributes.position.array
    const satCount = constellationNodes.length - HUB_SPECS.length
    for (let s = 0; s < satCount; s++) {
      const n = constellationNodes[HUB_SPECS.length + s]
      satPosArray[s * 3] = n.x
      satPosArray[s * 3 + 1] = n.y
      satPosArray[s * 3 + 2] = n.z
    }
    nodeGeometry.attributes.position.needsUpdate = true

    const linkPosArray = linkGeometry.attributes.position.array
    for (let l = 0; l < constellationLinks.length; l++) {
      const link = constellationLinks[l]
      const fNode = constellationNodes[link.from]
      const tNode = constellationNodes[link.to]
      linkPosArray[l * 6] = fNode.x
      linkPosArray[l * 6 + 1] = fNode.y
      linkPosArray[l * 6 + 2] = fNode.z
      linkPosArray[l * 6 + 3] = tNode.x
      linkPosArray[l * 6 + 4] = tNode.y
      linkPosArray[l * 6 + 5] = tNode.z
    }
    linkGeometry.attributes.position.needsUpdate = true

    // 2. Flowing Telemetry Pulses
    const pulsePosArray = pulseGeometry.attributes.position.array
    for (let p = 0; p < telemetryPulses.length; p++) {
      const pulse = telemetryPulses[p]
      if (!isPaused) {
        pulse.progress += pulse.speed * dt
        if (pulse.progress >= 1) {
          pulse.progress = 0
          const curLink = constellationLinks[pulse.linkIdx]
          const targetNode = pulse.forward ? curLink.to : curLink.from
          const candidates = nodeToLinks[targetNode]
          if (candidates && candidates.length > 0) {
            const pick = candidates[Math.floor(seededRandom(p + time) * candidates.length)]
            pulse.linkIdx = pick
            pulse.forward = constellationLinks[pick].from === targetNode
          } else {
            pulse.forward = !pulse.forward
          }
        }
      }
      const activeLink = constellationLinks[pulse.linkIdx]
      const fNode = constellationNodes[activeLink.from]
      const tNode = constellationNodes[activeLink.to]
      const t = pulse.forward ? pulse.progress : (1 - pulse.progress)
      pulsePosArray[p * 3] = fNode.x + (tNode.x - fNode.x) * t
      pulsePosArray[p * 3 + 1] = fNode.y + (tNode.y - fNode.y) * t
      pulsePosArray[p * 3 + 2] = fNode.z + (tNode.z - fNode.z) * t
    }
    pulseGeometry.attributes.position.needsUpdate = true

    // 3. Concentric Radar Sweeps
    const maxRadarRadius = 84
    const dark = isDarkMode.value
    radarRings.forEach((ring) => {
      if (!isPaused) {
        ring.offset += dt * 13.5
        if (ring.offset >= maxRadarRadius) ring.offset -= maxRadarRadius
      }
      const r = ring.offset + 2.5
      ring.mesh.scale.set(r, 1, r)
      ring.mesh.rotation.y = time * 0.08
      const alphaProgress = Math.max(0, 1 - r / maxRadarRadius)
      ring.material.opacity = Math.pow(alphaProgress, 1.4) * (dark ? 0.38 : 0.2)
    })

    // 4. Floating Motes
    if (motesGeometry) {
      const motesPos = motesGeometry.attributes.position.array
      for (let m = 0; m < motesPos.length; m += 3) {
        if (!isPaused) {
          motesPos[m + 1] += Math.sin(time * 1.15 + m) * 0.032
        }
      }
      motesGeometry.attributes.position.needsUpdate = true
    }
  }
})

onMounted(() => {
  hostElement = containerRef.value?.parentElement
  if (hostElement) {
    hostElement.addEventListener('pointermove', handlePointerMove, { passive: true })
    hostElement.addEventListener('pointerleave', handlePointerLeave, { passive: true })
  }
  if (props.paused) stop()
})

onBeforeUnmount(() => {
  if (hostElement) {
    hostElement.removeEventListener('pointermove', handlePointerMove)
    hostElement.removeEventListener('pointerleave', handlePointerLeave)
    hostElement = null
  }
})

watch(() => props.paused, (isPaused) => {
  if (isPaused) stop()
  else start()
})

watch([() => appStore.config.primaryColor, () => appStore.config.darkMode, () => appStore.isDark], () => {
  syncThemeTargets()
  if (props.paused) renderSingleFrame()
})

defineExpose({ isAvailable })
</script>

<style scoped>
.hero-canvas-container {
  position: absolute;
  inset: 0;
  width: 100%;
  height: 100%;
  overflow: hidden;
  pointer-events: none;
  z-index: 0;
}

.hero-canvas-container :deep(canvas) {
  display: block;
  width: 100% !important;
  height: 100% !important;
  outline: none;
}

@media (prefers-reduced-motion: reduce) {
  .hero-canvas-container {
    opacity: 0.24;
  }
}
</style>
