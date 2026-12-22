import { useEffect, useState } from 'react'
import Alert from 'xedonium/Alert'
import BodyText from 'xedonium/BodyText'
import Card from 'xedonium/Card'
import Flex from 'xedonium/Flex'
import Grid from 'xedonium/Grid'
import HelperText from 'xedonium/HelperText'
import AppLoader from './AppLoader'
import Stack from 'xedonium/Stack'
import { api, hostsApi } from '../api/client'
import StatusDot from './StatusDot'

/** "3 d 4 h", "5 h 12 min", "8 min" for a number of seconds. */
function duration(seconds) {
  const m = Math.floor(seconds / 60)
  const d = Math.floor(m / 1440), h = Math.floor((m % 1440) / 60)
  if (d) return `${d} d ${h} h`
  if (h) return `${h} h ${m % 60} min`
  return `${m} min`
}

function Row({ label, children }) {
  if (children === null || children === undefined || children === '') return null
  return (
    <Grid cols={1} responsive={false} gap={1} className="px-4 py-2.5 md:grid-cols-[minmax(0,2fr)_minmax(0,3fr)] md:items-center md:gap-6">
      <BodyText as="div" className="!text-[13px] font-semibold !text-app-strong">{label}</BodyText>
      <BodyText as="div" className="break-all font-mono !text-[13px] !text-app-strong">{children}</BodyText>
    </Grid>
  )
}

function Section({ title, children }) {
  return (
    <Stack gap={1}>
      <HelperText className="!text-[13px] font-semibold uppercase tracking-wide">{title}</HelperText>
      <Card padded={false} className="overflow-hidden">
        <Stack gap={0} className="divide-y divide-app-border">{children}</Stack>
      </Card>
    </Stack>
  )
}

/**
 * Settings → About: what this DockRadar is running (hub build, platform,
 * Docker on the hub's own host and the UI libraries in this page).
 */
export default function AboutCard() {
  const [about, setAbout] = useState(null)
  const [hosts, setHosts] = useState([])
  const [error, setError] = useState(null)

  useEffect(() => {
    let live = true
    api.about().then(d => live && setAbout(d)).catch(e => live && setError(e.message || 'Could not load.'))
    hostsApi.list().then(list => live && setHosts(list.hosts ?? list)).catch(() => {})
    return () => { live = false }
  }, [])

  if (error) return <Alert tone="danger">Could not load the About details: {error}</Alert>
  if (!about) return <AppLoader variant="inline" label="Loading about details…" className="px-4 py-3" />

  const local = hosts.find(h => h.is_local)
  const agents = hosts.filter(h => !h.is_local)
  const up = Math.max(0, (Date.now() - new Date(about.started_at).getTime()) / 1000)
  return (
    <Stack gap={3}>
      <Section title="DockRadar">
        <Row label="Version">{about.version === 'dev' ? 'dev (not a release build)' : `v${about.version}`}</Row>
        <Row label="Commit">{about.commit}</Row>
        <Row label="Running for">{duration(up)} (since {new Date(about.started_at).toLocaleString()})</Row>
      </Section>

      <Section title="Runtime">
        <Row label="Platform">{about.os_arch}</Row>
        <Row label="Go">{about.go_version}</Row>
        <Row label="Agent protocol">{`v${about.protocol_version}`}</Row>
        <Row label="Docker Engine">{local?.docker_version}</Row>
        <Row label="Compose CLI">{local ? (local.compose_cli ? 'available' : 'not available') : null}</Row>
      </Section>

      {agents.length > 0 && (
        <Section title="Connected hosts">
          {agents.map(h => (
            <Row key={h.id} label={<Flex align="center" gap={2}><span>{h.name}</span><StatusDot color={h.online ? 'success' : 'danger'} title={h.online ? 'Online' : 'Offline'} /></Flex>}>
              <Stack gap={0}>
                <span>{h.agent_version ? `agent v${h.agent_version}` : 'agent version unknown'}</span>
                {h.agent_started_at && (
                  <span className="text-app-muted">
                    Running for {duration((Date.now() - new Date(h.agent_started_at).getTime()) / 1000)}
                  </span>
                )}
                <span className="text-app-muted">
                  {[h.docker_version && `Docker ${h.docker_version}`, h.os_arch, !h.online && 'offline (last known)']
                    .filter(Boolean).join(' · ')}
                </span>
              </Stack>
            </Row>
          ))}
        </Section>
      )}

      <Section title="Web interface">
        <Row label="xedonium">{`v${__XEDONIUM_VERSION__}`}</Row>
        <Row label="React">{`v${__REACT_VERSION__}`}</Row>
      </Section>
    </Stack>
  )
}
