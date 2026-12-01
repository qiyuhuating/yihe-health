import { readFileSync } from 'node:fs'
import { PNG } from 'pngjs'

const [baselinePath, actualPath] = process.argv.slice(2)
if (!baselinePath || !actualPath) throw new Error('Expected baseline and actual PNG paths')

const baseline = PNG.sync.read(readFileSync(baselinePath))
const actual = PNG.sync.read(readFileSync(actualPath))
if (baseline.width !== actual.width || baseline.height !== actual.height) {
  throw new Error('Visual regression: screenshot dimensions differ')
}

const tileSize = 64
const tilesX = Math.ceil(baseline.width / tileSize)
const tilesY = Math.ceil(baseline.height / tileSize)
const tileSquaredErrors = new Float64Array(tilesX * tilesY)
const tileCounts = new Uint32Array(tilesX * tilesY)
const pixelChannelThreshold = 24
let squaredError = 0
let mismatchedPixels = 0

for (let y = 0; y < baseline.height; y++) {
  const tileRow = Math.floor(y / tileSize)
  for (let x = 0; x < baseline.width; x++) {
    const index = (y * baseline.width + x) * 4
    const tileIndex = tileRow * tilesX + Math.floor(x / tileSize)
    let pixelMaxDiff = 0
    for (let channel = 0; channel < 3; channel++) {
      const difference = Math.abs(baseline.data[index + channel] - actual.data[index + channel])
      if (difference > pixelMaxDiff) pixelMaxDiff = difference
      const sq = difference * difference
      squaredError += sq
      tileSquaredErrors[tileIndex] += sq
    }
    tileCounts[tileIndex]++
    if (pixelMaxDiff > pixelChannelThreshold) mismatchedPixels++
  }
}

const totalPixels = baseline.width * baseline.height
const normalizedRMSE = Math.sqrt(squaredError / (totalPixels * 3 * 255 ** 2))
let maxTileRMSE = 0
for (let i = 0; i < tileSquaredErrors.length; i++) {
  if (!tileCounts[i]) continue
  const tileRMSE = Math.sqrt(tileSquaredErrors[i] / (tileCounts[i] * 3 * 255 ** 2))
  if (tileRMSE > maxTileRMSE) maxTileRMSE = tileRMSE
}
const mismatchPercent = (mismatchedPixels / totalPixels) * 100

const limit = 0.08
const tileLimit = 0.25
const mismatchPercentLimit = 5.0
console.log(
  `Normalized visual RMSE: ${normalizedRMSE.toFixed(6)} (limit: ${limit.toFixed(6)}); ` +
  `Max ${tileSize}x${tileSize} tile RMSE: ${maxTileRMSE.toFixed(6)} (limit: ${tileLimit.toFixed(6)}); ` +
  `Changed pixels (>${pixelChannelThreshold}/255): ${mismatchPercent.toFixed(3)}% (limit: ${mismatchPercentLimit.toFixed(3)}%)`
)
if (normalizedRMSE > limit || maxTileRMSE > tileLimit || mismatchPercent > mismatchPercentLimit) {
  process.exitCode = 1
}
