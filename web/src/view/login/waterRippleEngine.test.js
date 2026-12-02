import test from 'node:test'
import assert from 'node:assert/strict'
import {
  computeCoverUVTransform,
  computeSimulationSize,
  createWaterRippleEngine
} from './waterRippleEngine.js'

test('calm engine packs exact neutral normal map (128, 128, 128, 0) for zero UV drift', () => {
  const engine = createWaterRippleEngine({ width: 32, height: 24 })
  const rgba = engine.packNormalMap()

  assert.equal(rgba.length, 32 * 24 * 4)
  for (let i = 0; i < rgba.length; i += 4) {
    assert.equal(rgba[i], 128)
    assert.equal(rgba[i + 1], 128)
    assert.equal(rgba[i + 2], 128)
    assert.equal(rgba[i + 3], 0)
  }
})

test('center disturbance propagates radially with isotropic symmetry and decays cleanly', () => {
  const engine = createWaterRippleEngine({ width: 65, height: 65 })
  engine.disturb(0.5, 0.5, 4, 1.0)

  for (let i = 0; i < 10; i++) {
    engine.step()
  }

  // Cardinal and symmetric opposite points should match closely
  const east = engine.getHeightAt(40, 32)
  const west = engine.getHeightAt(24, 32)
  const north = engine.getHeightAt(32, 24)
  const south = engine.getHeightAt(32, 40)

  assert.ok(Math.abs(east - west) < 1e-5)
  assert.ok(Math.abs(north - south) < 1e-5)
  assert.ok(Math.abs(east - north) < 1e-5)

  const rgba = engine.packNormalMap()
  let hasActiveSlope = false
  for (let i = 3; i < rgba.length; i += 4) {
    if (rgba[i] > 10) {
      hasActiveSlope = true
      break
    }
  }
  assert.equal(hasActiveSlope, true)

  // Advance many steps and verify numerical stability & calm decay
  for (let i = 0; i < 900; i++) {
    const energy = engine.step()
    assert.ok(Number.isFinite(energy))
    assert.ok(energy < 5)
  }
  assert.equal(engine.getEnergy(), 0)
})

test('disturbLine creates continuous wave energy along a pointer stroke', () => {
  const engine = createWaterRippleEngine({ width: 64, height: 48 })
  engine.disturbLine(0.2, 0.5, 0.8, 0.5, 3, 0.4)

  assert.ok(engine.getEnergy() > 0)
  assert.ok(engine.getHeightAt(32, 24) < 0)
})

test('computeCoverUVTransform matches CSS object-fit cover for wide and tall images', () => {
  const widerImage = computeCoverUVTransform(1000, 800, 1920, 1080)
  assert.ok(Math.abs(widerImage.scaleY - 1) < 1e-6)
  assert.ok(widerImage.scaleX < 1)
  assert.ok(Math.abs(widerImage.offsetX * 2 + widerImage.scaleX - 1) < 1e-6)

  const tallerImage = computeCoverUVTransform(1200, 600, 1000, 1000)
  assert.ok(Math.abs(tallerImage.scaleX - 1) < 1e-6)
  assert.ok(Math.abs(tallerImage.scaleY - 0.5) < 1e-6)
  assert.ok(Math.abs(tallerImage.offsetY - 0.25) < 1e-6)
})

test('computeSimulationSize preserves aspect ratio within bounds', () => {
  const desktop = computeSimulationSize(1280, 800, 192, 48)
  assert.equal(desktop.width, 192)
  assert.equal(desktop.height, 120)

  const narrowBanner = computeSimulationSize(800, 160, 192, 48)
  assert.equal(narrowBanner.width, 192)
  assert.equal(narrowBanner.height, 48)
})
