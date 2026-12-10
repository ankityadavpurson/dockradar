import Tabs from 'xedonium/Tabs'
import StatusDot from './StatusDot'

/** Key of the "All" tab (host ids are never empty, so '' is free). */
export const ALL_HOSTS = ''
const ALL_KEY = '__all__'

function Count({ n }) {
  return <span className="ml-1.5 text-xs text-app-muted tabular-nums">{n}</span>
}

/**
 * Host filter as tabs: "All", then one tab per Docker host with its
 * online dot and how many containers match the other filters.
 * value / onChange use the host id, or ALL_HOSTS for every host.
 */
export default function HostTabs({ hosts, counts, total, value, onChange, className = '' }) {
  const items = [
    { key: ALL_KEY, label: <>All<Count n={total} /></> },
    ...hosts.map(h => ({
      key: h.id,
      label: (
        <span className="inline-flex items-center gap-1.5" title={h.online ? undefined : `${h.name} is offline`}>
          <StatusDot color={h.online ? 'success' : 'danger'} />
          {h.name}
          <Count n={counts[h.id] ?? 0} />
        </span>
      ),
    })),
  ]
  return (
    <Tabs
      items={items}
      value={value === ALL_HOSTS ? ALL_KEY : value}
      onChange={key => onChange(key === ALL_KEY ? ALL_HOSTS : key)}
      className={className}
    />
  )
}
