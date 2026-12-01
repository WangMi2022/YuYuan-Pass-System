<template>
  <div ref="host" class="asset-orbit" :data-renderer="ready ? 'webgl' : 'fallback'" aria-hidden="true">
    <svg v-if="!ready" class="orbit-fallback" viewBox="0 0 400 300">
      <circle cx="200" cy="150" r="126" fill="none" :stroke="palette.primary" opacity=".18" />
      <g transform="translate(200 150) scale(.96 .89) rotate(-90)">
        <circle r="100" fill="none" :stroke="palette.grid" stroke-width="11" />
        <circle v-for="arc in fallbackArcs" :key="arc.key" r="100" fill="none" :stroke="arc.color" stroke-width="11" :stroke-dasharray="arc.dash" :stroke-dashoffset="arc.offset" />
      </g>
    </svg>
    <canvas ref="canvas" :class="{ 'is-ready': ready }" />
  </div>
</template>

<script setup>
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'

defineOptions({ name: 'AssetOrbit' })

const props = defineProps({
  segments: { type: Array, default: () => [] },
  palette: { type: Object, required: true },
  animated: { type: Boolean, default: true }
})

const host = ref(null)
const canvas = ref(null)
const ready = ref(false)
const pointer = { x: 0, y: 0, tx: 0, ty: 0 }

const fallbackArcs = computed(() => {
  let offset = 0
  return props.segments.filter((item) => item.ratio > 0).map((item) => {
    const length = (item.ratio / 100) * 628.318
    const arc = {
      key: item.key,
      color: props.palette[item.tone] || props.palette.primary,
      dash: `${Math.max(0, length - Math.min(3, length * 0.1))} 628.318`,
      offset: -offset
    }
    offset += length
    return arc
  })
})

let three, renderer, scene, camera, orbit, satellites, innerCore, outerTrack, rimLight
let resizeObserver, intersectionObserver, hostParent
let frame = 0
let disposed = false
let visible = true
let lost = false
let lastFrame = 0
let phase = 0

function disposeGroup(group) {
  group?.traverse((object) => {
    object.geometry?.dispose()
    if (Array.isArray(object.material)) object.material.forEach((material) => material.dispose())
    else object.material?.dispose()
  })
}

function rebuild() {
  if (!renderer || lost || disposed) return
  if (orbit) {
    scene.remove(orbit)
    disposeGroup(orbit)
  }
  if (rimLight) {
    rimLight.color.set(props.palette.primary || '#6d5dfb')
  }

  orbit = new three.Group()
  orbit.rotation.x = -0.38
  scene.add(orbit)

  // Segmented 3D status torus arcs
  let angle = 0
  const segments = props.segments.filter((item) => item.ratio > 0)
  if (!segments.length) segments.push({ ratio: 100, tone: 'grid' })
  for (const item of segments) {
    const arc = (item.ratio / 100) * Math.PI * 2
    const color = props.palette[item.tone] || props.palette.primary
    const material = new three.MeshStandardMaterial({
      color,
      emissive: color,
      emissiveIntensity: 0.18,
      metalness: 0.34,
      roughness: 0.26
    })
    const mesh = new three.Mesh(
      new three.TorusGeometry(
        2.02,
        0.125,
        16,
        Math.max(10, Math.ceil(arc * 28)),
        Math.max(0.001, arc - Math.min(0.03, arc * 0.1))
      ),
      material
    )
    mesh.rotation.z = angle
    orbit.add(mesh)
    angle += arc
  }

  // Concentric calibration rings
  for (const [radius, tube, opacity] of [[2.34, 0.01, 0.32], [2.52, 0.008, 0.14], [1.66, 0.01, 0.2]]) {
    const ring = new three.Mesh(
      new three.TorusGeometry(radius, tube, 6, 128),
      new three.MeshBasicMaterial({ color: props.palette.primary, transparent: true, opacity })
    )
    orbit.add(ring)
  }

  // Subtle counter-rotating precision geodesic core inside the ring
  const coreIco = new three.IcosahedronGeometry(1.36, 1)
  const coreEdges = new three.EdgesGeometry(coreIco)
  coreIco.dispose()
  innerCore = new three.LineSegments(
    coreEdges,
    new three.LineBasicMaterial({ color: props.palette.primary, transparent: true, opacity: 0.13 })
  )
  orbit.add(innerCore)

  // Outer graduated telemetry ticks
  const ticks = []
  for (let i = 0; i < 84; i++) {
    const theta = (i / 84) * Math.PI * 2
    const radius = i % 6 === 0 ? 2.68 : 2.6
    ticks.push(
      Math.cos(theta) * 2.54,
      Math.sin(theta) * 2.54,
      0,
      Math.cos(theta) * radius,
      Math.sin(theta) * radius,
      0
    )
  }
  const tickGeo = new three.BufferGeometry()
  tickGeo.setAttribute('position', new three.Float32BufferAttribute(ticks, 3))
  outerTrack = new three.LineSegments(
    tickGeo,
    new three.LineBasicMaterial({ color: props.palette.primary, transparent: true, opacity: 0.34 })
  )
  orbit.add(outerTrack)

  // Orbiting satellite beacon spheres + particle cloud
  satellites = new three.Group()
  const beaconMat = new three.MeshBasicMaterial({ color: props.palette.primary })
  for (let b = 0; b < 4; b++) {
    const theta = (b / 4) * Math.PI * 2
    const beacon = new three.Mesh(new three.SphereGeometry(0.055, 12, 12), beaconMat)
    beacon.position.set(Math.cos(theta) * 2.34, Math.sin(theta) * 2.34, 0)
    satellites.add(beacon)
  }

  const points = []
  for (let i = 0; i < 64; i++) {
    const theta = i * 2.39996
    const radius = 2.78 + (i % 7) * 0.068
    points.push(Math.cos(theta) * radius, Math.sin(theta) * radius, Math.sin(i * 0.9) * 0.22)
  }
  const particles = new three.BufferGeometry()
  particles.setAttribute('position', new three.Float32BufferAttribute(points, 3))
  satellites.add(
    new three.Points(
      particles,
      new three.PointsMaterial({
        color: props.palette.primary,
        size: 0.036,
        transparent: true,
        opacity: 0.68,
        sizeAttenuation: true
      })
    )
  )
  orbit.add(satellites)
  draw()
}

function draw() {
  if (!renderer || lost || disposed) return
  renderer.render(scene, camera)
}

function tick(time) {
  frame = 0
  if (!props.animated || !visible || document.hidden || lost || disposed) return
  if (time - lastFrame >= 1000 / 36) {
    phase += Math.min(time - lastFrame, 60) / 1000
    lastFrame = time
    pointer.x += (pointer.tx - pointer.x) * 0.08
    pointer.y += (pointer.ty - pointer.y) * 0.08

    orbit.rotation.z = Math.sin(phase * 0.14) * 0.08
    orbit.rotation.x = -0.38 + Math.sin(phase * 0.22) * 0.035 + pointer.y * 0.14
    orbit.rotation.y = pointer.x * 0.18
    if (satellites) satellites.rotation.z = phase * 0.12
    if (outerTrack) outerTrack.rotation.z = -phase * 0.04
    if (innerCore) {
      innerCore.rotation.y = phase * 0.18
      innerCore.rotation.x = phase * 0.11
    }
    draw()
  }
  frame = requestAnimationFrame(tick)
}

function syncAnimation() {
  cancelAnimationFrame(frame)
  frame = 0
  if (renderer && !lost && props.animated && visible && !document.hidden && !disposed) {
    lastFrame = performance.now()
    frame = requestAnimationFrame(tick)
  }
}

function resize() {
  if (!renderer || disposed || lost || !host.value) return
  const { width, height } = host.value.getBoundingClientRect()
  if (!width || !height) return
  renderer.setSize(width, height, false)
  camera.aspect = width / height
  camera.position.z = camera.aspect < 1 ? 7.2 / camera.aspect : 7.2
  camera.updateProjectionMatrix()
  draw()
}

function handlePointerMove(e) {
  if (!host.value) return
  const rect = host.value.getBoundingClientRect()
  if (!rect.width || !rect.height) return
  pointer.tx = ((e.clientX - rect.left) / rect.width) * 2 - 1
  pointer.ty = -(((e.clientY - rect.top) / rect.height) * 2 - 1)
}

function handlePointerLeave() {
  pointer.tx = 0
  pointer.ty = 0
}

function contextLost(event) {
  event.preventDefault()
  lost = true
  ready.value = false
  syncAnimation()
}

function contextRestored() {
  lost = false
  rebuild()
  resize()
  ready.value = true
  syncAnimation()
}

watch(() => props.animated, syncAnimation)
watch([() => props.segments, () => props.palette], rebuild, { deep: true })

onMounted(async () => {
  try {
    three = await import('three')
    if (disposed) return
    renderer = new three.WebGLRenderer({ canvas: canvas.value, alpha: true, antialias: true, powerPreference: 'low-power' })
    renderer.setPixelRatio(Math.min(window.devicePixelRatio || 1, 1.75))
    scene = new three.Scene()
    camera = new three.PerspectiveCamera(48, 1, 0.1, 30)
    camera.position.z = 7.2
    scene.add(new three.AmbientLight(0xffffff, 2.0))
    const keyLight = new three.DirectionalLight(0xffffff, 2.8)
    keyLight.position.set(2.5, 4.5, 5.5)
    scene.add(keyLight)
    rimLight = new three.PointLight(props.palette.primary || '#6d5dfb', 16, 20)
    rimLight.position.set(-3.5, -2.5, 3)
    scene.add(rimLight)

    rebuild()
    resize()
    ready.value = true

    resizeObserver = new ResizeObserver(resize)
    resizeObserver.observe(host.value)
    intersectionObserver = new IntersectionObserver(([entry]) => {
      visible = entry.isIntersecting
      syncAnimation()
    })
    intersectionObserver.observe(host.value)

    hostParent = host.value?.parentElement
    hostParent?.addEventListener('pointermove', handlePointerMove, { passive: true })
    hostParent?.addEventListener('pointerleave', handlePointerLeave, { passive: true })
    canvas.value.addEventListener('webglcontextlost', contextLost)
    canvas.value.addEventListener('webglcontextrestored', contextRestored)
    document.addEventListener('visibilitychange', syncAnimation)
    syncAnimation()
  } catch {
    ready.value = false
    renderer?.dispose()
    renderer = null
  }
})

onBeforeUnmount(() => {
  disposed = true
  cancelAnimationFrame(frame)
  resizeObserver?.disconnect()
  intersectionObserver?.disconnect()
  hostParent?.removeEventListener('pointermove', handlePointerMove)
  hostParent?.removeEventListener('pointerleave', handlePointerLeave)
  document.removeEventListener('visibilitychange', syncAnimation)
  canvas.value?.removeEventListener('webglcontextlost', contextLost)
  canvas.value?.removeEventListener('webglcontextrestored', contextRestored)
  disposeGroup(scene)
  renderer?.dispose()
  renderer?.forceContextLoss()
  renderer = null
})
</script>

<style scoped>
.asset-orbit { position: absolute; inset: 0; overflow: hidden; pointer-events: none; }
.asset-orbit canvas, .orbit-fallback { display: block; width: 100%; height: 100%; }
.asset-orbit canvas { opacity: 0; transition: opacity 280ms ease; }
.asset-orbit canvas.is-ready { opacity: 1; }
.orbit-fallback { position: absolute; inset: 0; }
</style>
