// Geometry, stroke drawing and export for MarkupCanvas. Strokes are stored in
// source image pixels, so they stay put while the view zooms, pans or resizes.

export const MAX_MARKUP_BYTES = 1024 * 1024

// Stay inside the canvas limits of mobile Safari, which returns blank or null
// output instead of throwing when they are exceeded.
const MAX_EXPORT_PIXELS = 12_000_000
const MAX_EXPORT_EDGE = 16_384
const JPEG_QUALITIES = [0.9, 0.8, 0.7]
const MAX_SHRINK_ROUNDS = 10
const FIT_MARGIN = 8
const STROKE_COLOR = '#ff3b30'
const HALO_COLOR = 'rgba(255, 255, 255, 0.85)'

export const clamp = (value, min, max) => Math.min(max, Math.max(min, value))

function clampCenter(center, size, visible) {
  return visible >= size ? size / 2 : clamp(center, visible / 2, size - visible / 2)
}

// view = { zoom, x, y }: zoom 1 fits the image; x/y is the image point shown at
// the center of the stage. Returns the clamped center and on-screen placement.
export function frameView(image, stage, view) {
  const fit = Math.min(
    1,
    Math.max(1, stage.width - FIT_MARGIN * 2) / image.width,
    Math.max(1, stage.height - FIT_MARGIN * 2) / image.height,
  )
  const scale = fit * view.zoom
  const x = clampCenter(view.x, image.width, stage.width / scale)
  const y = clampCenter(view.y, image.height, stage.height / scale)
  return { fit, scale, x, y, left: stage.width / 2 - x * scale, top: stage.height / 2 - y * scale }
}

// Moves the image point under stage point `from` to `to`, zooming by `factor`.
export function moveView(image, stage, view, from, to, factor = 1) {
  const frame = frameView(image, stage, view)
  const zoom = clamp(view.zoom * factor, 1, Math.max(8, 4 / frame.fit))
  const scale = frame.fit * zoom
  const next = {
    zoom,
    x: (from.x - frame.left) / frame.scale - (to.x - stage.width / 2) / scale,
    y: (from.y - frame.top) / frame.scale - (to.y - stage.height / 2) / scale,
  }
  const { x, y } = frameView(image, stage, next)
  return { zoom, x, y }
}

function tracePen(ctx, points) {
  const [first] = points
  ctx.moveTo(first.x, first.y)
  // A zero-length line paints nothing in some browsers; nudge it into a dot.
  if (points.length === 1) { ctx.lineTo(first.x + 0.01, first.y); return }
  for (let i = 1; i < points.length - 1; i++) {
    const point = points[i]
    const next = points[i + 1]
    ctx.quadraticCurveTo(point.x, point.y, (point.x + next.x) / 2, (point.y + next.y) / 2)
  }
  const last = points[points.length - 1]
  ctx.lineTo(last.x, last.y)
}

function traceEllipse(ctx, [start, end]) {
  ctx.ellipse((start.x + end.x) / 2, (start.y + end.y) / 2, Math.abs(end.x - start.x) / 2, Math.abs(end.y - start.y) / 2, 0, 0, Math.PI * 2)
}

function traceArrow(ctx, [start, end], width) {
  const angle = Math.atan2(end.y - start.y, end.x - start.x)
  const head = Math.min(width * 5, Math.hypot(end.x - start.x, end.y - start.y) * 0.6)
  ctx.moveTo(start.x, start.y)
  ctx.lineTo(end.x, end.y)
  ctx.moveTo(end.x - head * Math.cos(angle - Math.PI / 6), end.y - head * Math.sin(angle - Math.PI / 6))
  ctx.lineTo(end.x, end.y)
  ctx.lineTo(end.x - head * Math.cos(angle + Math.PI / 6), end.y - head * Math.sin(angle + Math.PI / 6))
}

// stroke = { tool: 'pen' | 'ellipse' | 'arrow', width, points }. Pen strokes
// hold every point; ellipse and arrow hold [start, end]. The context must
// already be transformed to source image pixels.
export function drawStrokes(ctx, strokes) {
  ctx.lineCap = 'round'
  ctx.lineJoin = 'round'
  for (const { tool, width, points } of strokes) {
    ctx.beginPath()
    if (tool === 'ellipse') traceEllipse(ctx, points)
    else if (tool === 'arrow') traceArrow(ctx, points, width)
    else tracePen(ctx, points)
    // The light halo keeps the single stroke color visible on red or dark areas.
    ctx.strokeStyle = HALO_COLOR
    ctx.lineWidth = width * 1.6
    ctx.stroke()
    ctx.strokeStyle = STROKE_COLOR
    ctx.lineWidth = width
    ctx.stroke()
  }
}

function paintExport(canvas, image, size, strokes, scale, background) {
  canvas.width = Math.max(1, Math.round(size.width * scale))
  canvas.height = Math.max(1, Math.round(size.height * scale))
  const ctx = canvas.getContext('2d')
  if (!ctx) throw new Error('This browser couldn’t create a canvas for the marked image.')
  if (background) {
    ctx.fillStyle = background
    ctx.fillRect(0, 0, canvas.width, canvas.height)
  }
  ctx.imageSmoothingQuality = 'high'
  ctx.drawImage(image, 0, 0, canvas.width, canvas.height)
  ctx.setTransform(canvas.width / size.width, 0, 0, canvas.height / size.height, 0, 0)
  drawStrokes(ctx, strokes)
}

async function encodeCanvas(canvas, type, quality) {
  const blob = await new Promise(resolve => canvas.toBlob(resolve, type, quality))
  if (!blob) throw new Error('This browser couldn’t encode the marked image. Try a smaller image.')
  return blob
}

function markedFileName(title, extension) {
  const base = (title || '').replace(/\.[a-z0-9]{1,5}$/i, '').replace(/[^\w.-]+/g, '-').replace(/^[-.]+|[-.]+$/g, '').slice(0, 80)
  return `${base || 'image'}-marked.${extension}`
}

// Prefers a lossless PNG, then JPEG at falling quality, then smaller JPEGs,
// until the result fits in MAX_MARKUP_BYTES.
export async function renderMarkedFile(image, size, strokes, title, maxBytes = MAX_MARKUP_BYTES) {
  const canvas = document.createElement('canvas')
  try {
    let scale = Math.min(1, Math.sqrt(MAX_EXPORT_PIXELS / (size.width * size.height)), MAX_EXPORT_EDGE / Math.max(size.width, size.height))
    paintExport(canvas, image, size, strokes, scale)
    const png = await encodeCanvas(canvas, 'image/png')
    if (png.size <= maxBytes) return new File([png], markedFileName(title, 'png'), { type: 'image/png' })
    for (let round = 0; round < MAX_SHRINK_ROUNDS; round++) {
      // JPEG has no transparency; without a fill, clear areas turn black.
      paintExport(canvas, image, size, strokes, scale, '#ffffff')
      for (const quality of JPEG_QUALITIES) {
        const jpeg = await encodeCanvas(canvas, 'image/jpeg', quality)
        if (jpeg.size <= maxBytes) return new File([jpeg], markedFileName(title, 'jpg'), { type: 'image/jpeg' })
      }
      scale *= 0.75
    }
    throw new Error('The marked image couldn’t fit in the remaining draft space.')
  } catch (error) {
    if (error?.name === 'SecurityError') throw new Error('This image is hosted on another site, so the browser won’t allow a marked copy to be saved.', { cause: error })
    if (error?.name === 'InvalidStateError') throw new Error('The image is no longer available. Reopen it and try again.', { cause: error })
    throw error
  } finally {
    // Mobile Safari holds canvas memory until the backing store is resized.
    canvas.width = canvas.height = 0
  }
}
