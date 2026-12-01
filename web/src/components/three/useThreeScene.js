import { onBeforeUnmount, onMounted, ref, watch } from 'vue'
import * as THREE from 'three'
import { useDocumentVisibility, usePreferredReducedMotion } from '@vueuse/core'

/**
 * Recursively disposes geometries, materials, and textures owned by a Three.js object.
 */
export function disposeObject3D(root) {
  if (!root) return
  root.traverse((obj) => {
    if (obj.geometry) {
      obj.geometry.dispose()
    }
    if (obj.material) {
      const mats = Array.isArray(obj.material) ? obj.material : [obj.material]
      mats.forEach((mat) => {
        if (!mat) return
        for (const value of Object.values(mat)) {
          if (value && typeof value === 'object' && typeof value.dispose === 'function' && value.isTexture) {
            value.dispose()
          }
        }
        mat.dispose()
      })
    }
  })
}

/**
 * Resolves a CSS custom property on documentElement with safe fallback.
 */
export function readThemeCssColor(varName, fallback = '#6d5dfb') {
  if (typeof window === 'undefined') return fallback
  const val = getComputedStyle(document.documentElement).getPropertyValue(varName).trim()
  return val || fallback
}

/**
 * useThreeScene manages Three.js scene lifecycle, container ResizeObserver,
 * IntersectionObserver viewport pausing, WebGL context loss recovery,
 * tab visibility pausing, reduced-motion single-frame rendering, and GPU cleanup.
 */
export function useThreeScene(containerRef, options = {}) {
  const isAvailable = ref(false)
  const isRunning = ref(false)
  const isIntersecting = ref(true)
  const visibility = useDocumentVisibility()
  const motionPreference = usePreferredReducedMotion()

  let scene = null
  let camera = null
  let renderer = null
  let animationFrameId = null
  let resizeObserver = null
  let intersectionObserver = null
  let contextLost = false
  let lastRenderTime = 0
  const clock = new THREE.Clock()

  const {
    fov = 55,
    near = 0.5,
    far = 1000,
    cameraPos = [0, 45, 110],
    lookAt = [0, 0, 0],
    alpha = true,
    antialias = true,
    maxDpr = 2,
    targetFps = 60,
    powerPreference = 'high-performance',
    onInit = null,
    onRender = null,
    onResize = null,
    onDispose = null
  } = options

  const minFrameInterval = targetFps > 0 && targetFps < 60 ? 1000 / targetFps : 0

  function checkWebGLSupport() {
    try {
      const canvas = document.createElement('canvas')
      return Boolean(window.WebGLRenderingContext && (canvas.getContext('webgl2') || canvas.getContext('webgl')))
    } catch {
      return false
    }
  }

  function handleContextLost(event) {
    event.preventDefault()
    contextLost = true
    stop()
  }

  function handleContextRestored() {
    contextLost = false
    if (visibility.value === 'visible' && isIntersecting.value) {
      start()
    }
  }

  function init() {
    if (!containerRef.value || !checkWebGLSupport()) return false

    const container = containerRef.value
    const width = container.clientWidth || 300
    const height = container.clientHeight || 150

    scene = new THREE.Scene()
    camera = new THREE.PerspectiveCamera(fov, width / Math.max(height, 1), near, far)
    camera.position.set(...cameraPos)
    camera.lookAt(...lookAt)

    try {
      renderer = new THREE.WebGLRenderer({
        alpha,
        antialias,
        powerPreference
      })
      renderer.setSize(width, height)
      renderer.setPixelRatio(Math.min(window.devicePixelRatio || 1, maxDpr))
      renderer.domElement.addEventListener('webglcontextlost', handleContextLost, false)
      renderer.domElement.addEventListener('webglcontextrestored', handleContextRestored, false)
      container.appendChild(renderer.domElement)
    } catch (e) {
      console.warn('Three.js WebGL initialization skipped:', e)
      return false
    }

    if (typeof onInit === 'function') {
      onInit({ scene, camera, renderer, THREE, width, height })
    }

    resizeObserver = new ResizeObserver((entries) => {
      for (const entry of entries) {
        const { width: newW, height: newH } = entry.contentRect
        if (newW > 0 && newH > 0 && camera && renderer) {
          camera.aspect = newW / newH
          camera.updateProjectionMatrix()
          renderer.setSize(newW, newH)
          if (typeof onResize === 'function') {
            onResize({ width: newW, height: newH, camera, renderer })
          }
          if (!isRunning.value && !contextLost) {
            renderSingleFrame()
          }
        }
      }
    })
    resizeObserver.observe(container)

    if (typeof IntersectionObserver !== 'undefined') {
      intersectionObserver = new IntersectionObserver(
        ([entry]) => {
          isIntersecting.value = Boolean(entry?.isIntersecting)
          syncPlayback()
        },
        { threshold: 0.01 }
      )
      intersectionObserver.observe(container)
    }

    isAvailable.value = true
    return true
  }

  function tick(now) {
    if (!isRunning.value || contextLost) return
    animationFrameId = requestAnimationFrame(tick)

    if (minFrameInterval > 0 && now - lastRenderTime < minFrameInterval) {
      return
    }
    lastRenderTime = now

    const delta = Math.min(clock.getDelta(), 0.05)
    const elapsed = clock.getElapsedTime()

    if (typeof onRender === 'function') {
      onRender({ scene, camera, renderer, delta, elapsed, THREE, clock })
    }

    if (renderer && scene && camera) {
      renderer.render(scene, camera)
    }
  }

  function renderSingleFrame() {
    if (!renderer || !scene || !camera || contextLost) return
    if (typeof onRender === 'function') {
      onRender({ scene, camera, renderer, delta: 0, elapsed: clock.getElapsedTime(), THREE, clock })
    }
    renderer.render(scene, camera)
  }

  function start() {
    if (!isAvailable.value || isRunning.value || contextLost) return
    if (motionPreference.value === 'reduce') {
      renderSingleFrame()
      return
    }
    isRunning.value = true
    lastRenderTime = performance.now()
    clock.start()
    animationFrameId = requestAnimationFrame(tick)
  }

  function stop() {
    isRunning.value = false
    if (animationFrameId) {
      cancelAnimationFrame(animationFrameId)
      animationFrameId = null
    }
  }

  function syncPlayback() {
    if (!isAvailable.value || contextLost) return
    if (visibility.value === 'visible' && isIntersecting.value && motionPreference.value !== 'reduce') {
      start()
    } else {
      stop()
      if (motionPreference.value === 'reduce') {
        renderSingleFrame()
      }
    }
  }

  function cleanup() {
    stop()
    if (resizeObserver) {
      resizeObserver.disconnect()
      resizeObserver = null
    }
    if (intersectionObserver) {
      intersectionObserver.disconnect()
      intersectionObserver = null
    }
    if (typeof onDispose === 'function') {
      onDispose({ scene, camera, renderer })
    }
    if (scene) {
      disposeObject3D(scene)
      scene.clear()
      scene = null
    }
    if (renderer) {
      if (renderer.domElement) {
        renderer.domElement.removeEventListener('webglcontextlost', handleContextLost)
        renderer.domElement.removeEventListener('webglcontextrestored', handleContextRestored)
        if (renderer.domElement.parentNode) {
          renderer.domElement.parentNode.removeChild(renderer.domElement)
        }
      }
      renderer.dispose()
      renderer = null
    }
    camera = null
    isAvailable.value = false
  }

  onMounted(() => {
    if (init()) {
      if (visibility.value === 'visible' && isIntersecting.value) {
        start()
      } else {
        renderSingleFrame()
      }
    }
  })

  onBeforeUnmount(() => {
    cleanup()
  })

  watch([visibility, motionPreference], () => {
    syncPlayback()
  })

  return {
    isAvailable,
    isRunning,
    start,
    stop,
    renderSingleFrame,
    getScene: () => scene,
    getCamera: () => camera,
    getRenderer: () => renderer
  }
}
