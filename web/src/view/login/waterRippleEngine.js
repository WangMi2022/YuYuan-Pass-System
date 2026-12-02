/**
 * Pure 2D isotropic shallow-water wave simulation engine.
 * Uses Float32 double buffers with an 8-neighbor isotropic stencil and
 * absorbing boundary damping for circular, artifact-free ripples.
 */

const EDGE_SPONGE_CELLS = 5
const DEFAULT_DAMPING = 0.986
const CALM_THRESHOLD = 0.00018

const clamp = (value, min, max) => (value < min ? min : value > max ? max : value)

export function computeSimulationSize(width, height, maxDim = 192, minDim = 48) {
  const safeW = Math.max(1, Number(width) || 1)
  const safeH = Math.max(1, Number(height) || 1)
  const aspect = safeW / safeH

  let simW
  let simH
  if (aspect >= 1) {
    simW = maxDim
    simH = Math.round(maxDim / aspect)
  } else {
    simH = maxDim
    simW = Math.round(maxDim * aspect)
  }

  return {
    width: clamp(simW, minDim, maxDim),
    height: clamp(simH, minDim, maxDim)
  }
}

export function computeCoverUVTransform(canvasW, canvasH, imageW, imageH) {
  const cW = Math.max(1, Number(canvasW) || 1)
  const cH = Math.max(1, Number(canvasH) || 1)
  const iW = Math.max(1, Number(imageW) || 1)
  const iH = Math.max(1, Number(imageH) || 1)

  const canvasAspect = cW / cH
  const imageAspect = iW / iH

  if (imageAspect > canvasAspect) {
    const scaleX = canvasAspect / imageAspect
    return {
      scaleX,
      scaleY: 1,
      offsetX: (1 - scaleX) * 0.5,
      offsetY: 0
    }
  }

  const scaleY = imageAspect / canvasAspect
  return {
    scaleX: 1,
    scaleY,
    offsetX: 0,
    offsetY: (1 - scaleY) * 0.5
  }
}

export function createWaterRippleEngine({
  width = 160,
  height = 120,
  damping = DEFAULT_DAMPING
} = {}) {
  const simW = Math.max(16, Math.floor(width))
  const simH = Math.max(16, Math.floor(height))
  const count = simW * simH

  let prev = new Float32Array(count)
  let curr = new Float32Array(count)
  let next = new Float32Array(count)
  let peakEnergy = 0

  // Precompute per-cell damping with an absorbing sponge along borders
  const dampingMap = new Float32Array(count)
  for (let y = 0; y < simH; y++) {
    const edgeY = Math.min(y, simH - 1 - y)
    for (let x = 0; x < simW; x++) {
      const edgeX = Math.min(x, simW - 1 - x)
      const edgeDist = Math.min(edgeX, edgeY)
      let cellDamping = damping
      if (edgeDist < EDGE_SPONGE_CELLS) {
        const t = edgeDist / EDGE_SPONGE_CELLS
        cellDamping = damping * (0.86 + 0.14 * t)
      }
      dampingMap[y * simW + x] = cellDamping
    }
  }

  const disturb = (u, v, radius = 4.5, strength = 0.85) => {
    if (!Number.isFinite(u) || !Number.isFinite(v)) return
    const cx = clamp(u, 0, 1) * (simW - 1)
    const cy = clamp(v, 0, 1) * (simH - 1)
    const r = Math.max(1.2, Number(radius) || 4)
    const rCeil = Math.ceil(r)

    const minX = Math.max(1, Math.floor(cx - rCeil))
    const maxX = Math.min(simW - 2, Math.ceil(cx + rCeil))
    const minY = Math.max(1, Math.floor(cy - rCeil))
    const maxY = Math.min(simH - 2, Math.ceil(cy + rCeil))

    for (let y = minY; y <= maxY; y++) {
      const dy = y - cy
      const rowOffset = y * simW
      for (let x = minX; x <= maxX; x++) {
        const dx = x - cx
        const dist = Math.hypot(dx, dy)
        if (dist >= r) continue
        const t = 1 - dist / r
        const bell = 0.5 * (1 - Math.cos(Math.PI * t))
        const idx = rowOffset + x
        curr[idx] = clamp(curr[idx] - strength * bell, -2.5, 2.5)
      }
    }

    peakEnergy = Math.max(peakEnergy, Math.abs(strength))
  }

  const disturbLine = (u0, v0, u1, v1, radius = 3.2, strength = 0.28) => {
    const dx = (u1 - u0) * simW
    const dy = (v1 - v0) * simH
    const dist = Math.hypot(dx, dy)
    const stepSize = Math.max(1.2, radius * 0.45)
    const steps = Math.max(1, Math.min(18, Math.ceil(dist / stepSize)))

    for (let i = 1; i <= steps; i++) {
      const ratio = i / steps
      disturb(
        u0 + (u1 - u0) * ratio,
        v0 + (v1 - v0) * ratio,
        radius,
        strength / Math.sqrt(steps)
      )
    }
  }

  const step = () => {
    if (peakEnergy < CALM_THRESHOLD) {
      return 0
    }

    let maxAbs = 0
    for (let y = 1; y < simH - 1; y++) {
      const row = y * simW
      const rowUp = row - simW
      const rowDown = row + simW

      for (let x = 1; x < simW - 1; x++) {
        const idx = row + x
        const cardinal =
          curr[idx - 1] + curr[idx + 1] + curr[rowUp + x] + curr[rowDown + x]
        const diagonal =
          curr[rowUp + x - 1] +
          curr[rowUp + x + 1] +
          curr[rowDown + x - 1] +
          curr[rowDown + x + 1]

        const avg = cardinal * 0.2 + diagonal * 0.05
        let val = (avg * 2 - prev[idx]) * dampingMap[idx]
        if (val > -0.00004 && val < 0.00004) {
          val = 0
        }
        next[idx] = val
        const absVal = val < 0 ? -val : val
        if (absVal > maxAbs) {
          maxAbs = absVal
        }
      }
    }

    // Rotate buffers without allocation
    const tmp = prev
    prev = curr
    curr = next
    next = tmp
    peakEnergy = maxAbs

    if (peakEnergy < CALM_THRESHOLD) {
      prev.fill(0)
      curr.fill(0)
      next.fill(0)
      peakEnergy = 0
    }

    return peakEnergy
  }

  const packNormalMap = (rgba) => {
    const out = rgba || new Uint8Array(count * 4)
    // Fill border rows/cols with exact neutral normal (128, 128, 128, 0)
    for (let x = 0; x < simW; x++) {
      const top = x * 4
      const bot = ((simH - 1) * simW + x) * 4
      out[top] = 128
      out[top + 1] = 128
      out[top + 2] = 128
      out[top + 3] = 0
      out[bot] = 128
      out[bot + 1] = 128
      out[bot + 2] = 128
      out[bot + 3] = 0
    }

    for (let y = 1; y < simH - 1; y++) {
      const row = y * simW
      const left = row * 4
      const right = (row + simW - 1) * 4
      out[left] = 128
      out[left + 1] = 128
      out[left + 2] = 128
      out[left + 3] = 0
      out[right] = 128
      out[right + 1] = 128
      out[right + 2] = 128
      out[right + 3] = 0

      for (let x = 1; x < simW - 1; x++) {
        const idx = row + x
        const p = idx * 4
        const dx = (curr[idx + 1] - curr[idx - 1]) * 0.5
        const dy = (curr[idx + simW] - curr[idx - simW]) * 0.5
        const h = curr[idx]

        const nx = clamp(dx * 1.55, -1, 1)
        const ny = clamp(dy * 1.55, -1, 1)
        const nh = clamp(h * 0.85, -1, 1)
        const slopeMag = clamp(Math.hypot(dx, dy) * 2.6, 0, 1)

        out[p] = clamp(Math.round(128 + nx * 127), 0, 255)
        out[p + 1] = clamp(Math.round(128 + ny * 127), 0, 255)
        out[p + 2] = clamp(Math.round(128 + nh * 127), 0, 255)
        out[p + 3] = clamp(Math.round(slopeMag * 255), 0, 255)
      }
    }
    return out
  }

  const reset = () => {
    prev.fill(0)
    curr.fill(0)
    next.fill(0)
    peakEnergy = 0
  }

  return {
    width: simW,
    height: simH,
    disturb,
    disturbLine,
    step,
    packNormalMap,
    reset,
    getEnergy: () => peakEnergy,
    getHeightAt: (x, y) => curr[clamp(y, 0, simH - 1) * simW + clamp(x, 0, simW - 1)]
  }
}
