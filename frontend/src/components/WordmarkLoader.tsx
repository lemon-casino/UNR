import React, { useEffect, useId, useRef } from 'react'

// Strokes of the Lemon-UNR wordmark, in pen order.
// Coordinates sit in the wordmark's drawing frame
// (translate(59.524123 21.582968) scale(0.773392)).
type Stroke = { d: string; ink: 'ink' | 'dash' | 'brand' }

const STROKES: Stroke[] = [
  { ink: 'ink', d: 'M-63 27V89.5Q-63 99.5 -52 99.5H-12' },
  { ink: 'ink', d: 'M12 71H69A28.5 28.5 0 1 0 61.68 90.07' },
  { ink: 'ink', d: 'M92 99.5V71A22 28.5 0 0 1 136 71V99.5M136 71A22 28.5 0 0 1 180 71V99.5' },
  { ink: 'ink', d: 'M259 71A28.5 28.5 0 1 1 202 71A28.5 28.5 0 1 1 259 71Z' },
  { ink: 'ink', d: 'M282 99.5V71A24 28.5 0 0 1 330 71V99.5' },
  { ink: 'dash', d: 'M352 71H370' },
  { ink: 'brand', d: 'M393 27V72C393 89 404.5 99.5 421.5 99.5C438.5 99.5 450 89 450 72V27' },
  { ink: 'brand', d: 'M474 99.5V27L528 99.5V27' },
  { ink: 'brand', d: 'M552 99.5V27H575C593 27 605 34 605 48.5C605 63 593 70 575 70H552M575 70L606 99.5' },
]

// Pen timing, in ms. Writing speed is constant, so long strokes take longer.
const PX_PER_MS = 0.62
const LIFT_MS = 70 // pen lift between strokes
const HOLD_MS = 900 // finished word stays on screen
const FADE_MS = 420
const REST_MS = 260

const STROKE_EASE = 'cubic-bezier(0.45, 0.05, 0.35, 1)'

interface Props {
  /** Rendered width in px; height follows the wordmark's aspect ratio. */
  width?: number
  label?: string
  className?: string
}

/**
 * The Lemon-UNR wordmark written stroke by stroke, on a loop. Used while
 * waiting on network I/O. With reduced motion it shows the finished word
 * with a slow pulse instead.
 */
export const WordmarkLoader: React.FC<Props> = ({ width = 168, label, className }) => {
  const svgRef = useRef<SVGSVGElement>(null)
  const gid = `wm-${useId().replace(/[^a-zA-Z0-9_-]/g, '')}`

  useEffect(() => {
    const svg = svgRef.current
    if (!svg || typeof svg.animate !== 'function') return
    if (window.matchMedia?.('(prefers-reduced-motion: reduce)').matches) return

    const els = Array.from(svg.querySelectorAll<SVGGeometryElement>('[data-stroke]'))
    const spans = els.map((el) => {
      const len = typeof el.getTotalLength === 'function' ? el.getTotalLength() : 60
      return Math.max(90, len / PX_PER_MS)
    })
    const writeEnd = spans.reduce((sum, s) => sum + s, 0) + LIFT_MS * (spans.length - 1)
    const total = writeEnd + HOLD_MS + FADE_MS + REST_MS
    const at = (ms: number) => Math.min(1, ms / total)
    const holdEnd = at(writeEnd + HOLD_MS)
    const fadeEnd = at(writeEnd + HOLD_MS + FADE_MS)

    let t = 0
    const anims = els.map((el, i) => {
      const s = at(t)
      const e = at(t + spans[i])
      t += spans[i] + LIFT_MS
      // Opacity hides the round cap that a fully-offset dash still paints.
      const frames: Keyframe[] = [
        { offset: 0, opacity: 0, strokeDashoffset: 1 },
        { offset: s, opacity: 0, strokeDashoffset: 1 },
        { offset: Math.min(e, s + 0.0005), opacity: 1, strokeDashoffset: 1, easing: STROKE_EASE },
        { offset: e, opacity: 1, strokeDashoffset: 0 },
        { offset: holdEnd, opacity: 1, strokeDashoffset: 0 },
        { offset: fadeEnd, opacity: 0, strokeDashoffset: 0 },
        { offset: 1, opacity: 0, strokeDashoffset: 1 },
      ]
      return el.animate(frames, { duration: total, iterations: Infinity, fill: 'both' })
    })
    svg.dataset.animated = 'true'
    return () => {
      anims.forEach((a) => a.cancel())
      delete svg.dataset.animated
    }
  }, [])

  return (
    <div className={`wordmark-loader${className ? ` ${className}` : ''}`} role="status" aria-live="polite">
      <svg
        ref={svgRef}
        className="wordmark-loader-svg"
        viewBox="0 0 539 141"
        width={width}
        height={Math.round((width * 141) / 539)}
        aria-hidden="true"
      >
        <defs>
          <linearGradient id={gid} gradientUnits="userSpaceOnUse" x1="385.5" y1="0" x2="613.5" y2="0">
            <stop offset="0" stopColor="#3b8cff" />
            <stop offset="0.5" stopColor="#6d5dfc" />
            <stop offset="1" stopColor="#ff7a9a" />
          </linearGradient>
        </defs>
        <g
          transform="translate(59.524123 21.582968) scale(0.773392)"
          fill="none"
          strokeWidth="15"
          strokeLinecap="round"
          strokeLinejoin="round"
        >
          {STROKES.map((s, i) => (
            <path
              key={i}
              data-stroke=""
              className={`wordmark-loader-${s.ink}`}
              d={s.d}
              pathLength={1}
              strokeDasharray="1 1"
              stroke={s.ink === 'brand' ? `url(#${gid})` : undefined}
            />
          ))}
        </g>
      </svg>
      {label && <span className="wordmark-loader-label">{label}</span>}
    </div>
  )
}
