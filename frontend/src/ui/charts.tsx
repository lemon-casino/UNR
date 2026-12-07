import React from 'react'

interface RingGaugeProps {
  /** Percentage 0..100 */
  percent: number
  /** Outer diameter in px (default 58) */
  size?: number
  /** Stroke thickness in px (default 5.5) */
  stroke?: number
  /** CSS color or variable for the active arc */
  color: string
  /** Optional center text override (defaults to rounded percent) */
  label?: string
}

export const RingGauge: React.FC<RingGaugeProps> = ({
  percent,
  size = 58,
  stroke = 5.5,
  color,
  label,
}) => {
  const clamped = Number.isFinite(percent) ? Math.min(100, Math.max(0, percent)) : 0
  const r = (size - stroke) / 2
  const c = 2 * Math.PI * r
  const offset = c - (clamped / 100) * c
  const centerText = label ?? `${Math.round(clamped)}%`

  return (
    <div className="ring-gauge" style={{ width: size, height: size }} aria-hidden="true">
      <svg width={size} height={size} viewBox={`0 0 ${size} ${size}`}>
        <circle
          className="ring-gauge-track"
          cx={size / 2}
          cy={size / 2}
          r={r}
          fill="none"
          strokeWidth={stroke}
        />
        <circle
          className="ring-gauge-arc"
          cx={size / 2}
          cy={size / 2}
          r={r}
          fill="none"
          stroke={color}
          strokeWidth={stroke}
          strokeLinecap="round"
          strokeDasharray={c}
          strokeDashoffset={offset}
          transform={`rotate(-90 ${size / 2} ${size / 2})`}
        />
      </svg>
      <span className="ring-gauge-label mono tnum">{centerText}</span>
    </div>
  )
}

interface SparklineProps {
  values: number[]
  color: string
  height?: number
  max?: number
}

export const Sparkline: React.FC<SparklineProps> = ({
  values,
  color,
  height = 24,
  max = 100,
}) => {
  const width = 180
  const pts = values.length >= 2 ? values : [0, values[0] ?? 0]
  const top = Math.max(max, 1)
  const step = width / Math.max(1, pts.length - 1)
  const coords = pts.map((v, i) => {
    const x = i * step
    const clamped = Math.min(top, Math.max(0, Number.isFinite(v) ? v : 0))
    const y = height - 2 - (clamped / top) * (height - 4)
    return `${x.toFixed(1)},${y.toFixed(1)}`
  })
  const linePath = coords.join(' ')
  const areaPath = `0,${height} ${linePath} ${width},${height}`
  const gradId = `spark-${color.replace(/[^a-zA-Z0-9]/g, '')}`

  return (
    <svg
      className="sparkline"
      viewBox={`0 0 ${width} ${height}`}
      preserveAspectRatio="none"
      aria-hidden="true"
    >
      <defs>
        <linearGradient id={gradId} x1="0" y1="0" x2="0" y2="1">
          <stop offset="0%" stopColor={color} stopOpacity="0.24" />
          <stop offset="100%" stopColor={color} stopOpacity="0.01" />
        </linearGradient>
      </defs>
      <polygon points={areaPath} fill={`url(#${gradId})`} />
      <polyline
        points={linePath}
        fill="none"
        stroke={color}
        strokeWidth="1.75"
        strokeLinecap="round"
        strokeLinejoin="round"
      />
    </svg>
  )
}
