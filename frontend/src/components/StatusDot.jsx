import Badge from 'xedonium/Badge'

// Dots sit inside text and rows, so they drop Badge's outer ring. Square like
// everything else (see the no-rounding rule in index.css).
const SHAPE = '[&>span]:!ring-0'

/** Small square status dot (xedonium's Badge dot). */
export default function StatusDot({ color = 'secondary', pulse = false, className = '', ...rest }) {
  return (
    <Badge variant="dot" color={color} {...rest}
      className={`${SHAPE} ${pulse ? 'animate-pulse_soft' : ''} ${className}`} />
  )
}
