import Loader from 'xedonium/Loader'
import radarLoader from '../../assets/radar-loader.svg'

// The radar mark is the only loading indicator in the app: every place that
// loads something uses this instead of xedonium's own fan or ring, so they all
// look alike. The radar animates itself, so the icon motion is off.
const MARK = {
  stacked: '[&_img]:h-16 [&_img]:w-16',
  card:    '[&_img]:h-10 [&_img]:w-10',
  inline:  '[&_img]:h-5 [&_img]:w-5',
  spinner: '[&_img]:h-4 [&_img]:w-4',
}

/** xedonium Loader with the DockRadar radar. Takes the same props, less `icon`. */
export default function AppLoader({ variant = 'inline', className = '', ...rest }) {
  return (
    <Loader variant={variant} icon={radarLoader} iconMotion="none"
      className={`${MARK[variant] ?? ''} ${className}`} {...rest} />
  )
}
