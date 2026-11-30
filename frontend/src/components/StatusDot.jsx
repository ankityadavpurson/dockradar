import Badge from 'xedonium/Badge'

// Dots sit inside text and rows, so they are round and drop Badge's outer ring.
const SHAPE = '[&>span]:!rounded-full [&>span]:!ring-0'

/** Small round status dot (xedonium's Badge dot). */
export default function StatusDot({ color = 'secondary', pulse = false, className = '', ...rest }) {
  return (
    <Badge variant="dot" color={color} {...rest}
      className={`${SHAPE} ${pulse ? 'animate-pulse_soft' : ''} ${className}`} />
  )
}
