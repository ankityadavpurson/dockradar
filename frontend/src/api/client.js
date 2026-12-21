/**
 * DockRadar API Client
 * All fetch calls to the DockRadar hub.
 */

const BASE = '/api'

// Optional API key (when the backend has API_KEY set). The UI asks for it on
// the first 401 (ApiKeyPrompt) and keeps it in this browser's localStorage.
const API_KEY_STORAGE = 'dockradar_api_key'

/** Fired on window whenever the API answers 401 (missing or wrong key). */
export const AUTH_REQUIRED_EVENT = 'dockradar:auth-required'

/**
 * Fired on window after every API call. detail: null when DockRadar answered,
 * else a CONNECTION_PROBLEMS key saying why the call never reached it.
 */
export const CONNECTION_EVENT = 'dockradar:connection'

export const CONNECTION_PROBLEMS = {
  session:     'Your session may have expired. Reload the page to sign in.',
  unreachable: "Can't reach DockRadar. Check your connection, or whether the server is running.",
  unavailable: "DockRadar isn't responding. It may be restarting.",
}

export function getApiKey() {
  try { return localStorage.getItem(API_KEY_STORAGE) || '' } catch { return '' }
}

export function setApiKey(value) {
  try {
    if (value) localStorage.setItem(API_KEY_STORAGE, value)
    else localStorage.removeItem(API_KEY_STORAGE)
  } catch { /* storage blocked: the key only lasts until the page reloads */ }
}

function authHeaders() {
  const key = getApiKey()
  return key ? { 'X-Api-Key': key } : {}
}

/**
 * Why a response didn't come from DockRadar but from something in front of it
 * (a reverse proxy or login page), or null when it did. The API never
 * redirects, and its errors are always JSON.
 */
function connectionProblem(res) {
  if (res.type === 'opaqueredirect') return 'session'
  const type = res.headers.get('Content-Type') ?? ''
  if (res.ok) return type.includes('text/html') ? 'session' : null
  if (type.includes('json')) return null
  if (res.status === 401 || res.status === 403) return 'session'
  return res.status >= 502 ? 'unavailable' : null
}

/** fetch() for the API: throws an error with `connection` set when DockRadar wasn't reached. */
async function apiFetch(path, opts) {
  let res, problem
  try {
    // 'manual': a login redirect to another site would otherwise only show up
    // as "Failed to fetch".
    res = await fetch(`${BASE}${path}`, { ...opts, redirect: 'manual' })
    problem = connectionProblem(res)
  } catch (e) {
    if (e.name === 'AbortError') throw e
    problem = 'unreachable'
  }
  window.dispatchEvent(new CustomEvent(CONNECTION_EVENT, { detail: problem }))
  if (problem) {
    const error = new Error(CONNECTION_PROBLEMS[problem])
    error.connection = problem
    throw error
  }
  return res
}

/** True when `key` is accepted by the API (checked against a guarded route). */
export async function verifyApiKey(key) {
  const res = await apiFetch('/scan/status', { headers: { 'X-Api-Key': key } })
  if (res.status === 401) return false
  if (!res.ok) throw await parseError(res)
  return true
}

async function parseError(res) {
  if (res.status === 401) {
    window.dispatchEvent(new CustomEvent(AUTH_REQUIRED_EVENT, { detail: { hadKey: !!getApiKey() } }))
  }
  const err = await res.json().catch(() => ({ detail: res.statusText }))
  const detail = typeof err.detail === 'string' ? err.detail : JSON.stringify(err.detail)
  const error = new Error(detail || `HTTP ${res.status}`)
  error.status = res.status
  error.detail = err.detail   // structured detail, e.g. { errors: { KEY: msg } }
  return error
}

async function request(method, path, body) {
  const opts = {
    method,
    headers: { 'Content-Type': 'application/json', ...authHeaders() },
  }
  if (body !== undefined) opts.body = JSON.stringify(body)

  const res = await apiFetch(path, opts)
  if (!res.ok) throw await parseError(res)
  return res.json()
}

/** Identifies a container across hosts (names are only unique per host). */
export const containerKey = (c) => `${c?.host_id ?? ''}/${c?.name}`


const hostQuery = (c) => (c.host_id ? `?host=${encodeURIComponent(c.host_id)}` : '')

/**
 * Whether a compose update can run for a container: its resolved
 * compose_source (a manual link, its own compose file, or an automatic stack
 * match) is usable.
 */
export const composeUsable = (c) => {
  const s = c?.compose_source
  return s ? !!s.mode && s.status === 'ok' : !!c?.compose
}

/** The compose service a container's update would run. */
export const composeServiceOf = (c) => c?.compose_source?.service || c?.compose?.service

/** One-line description of a container's compose source. */
export function describeComposeSource(s) {
  if (!s) return null
  switch (s.status) {
    case 'conflict':
      return `matches several stacks (${(s.candidates || []).map(x => `${x.label}/${x.service}`).join(', ')}) - pick one`
    case 'service_missing':
      return `linked to ${s.label} / ${s.service}, which the file no longer defines`
    case 'excluded':
      return 'automatic matching turned off'
    case 'none':
      return null
  }
  if (s.mode === 'labels') return `its own compose file (project ${s.project})`
  return `${s.label} / ${s.service} - ${s.via === 'manual' ? 'linked by hand' : 'matched automatically'}`
}

/**
 * Display names for stored compose files: the stack label; when two share
 * one, the project tells them apart ("docker-compose.yml · myapp"), or a
 * short id when that's shared too.
 */
export function buildFileLabels(composeFiles) {
  const nameOf = f => f.label || f.filename
  const count = {}, withProject = {}
  for (const f of composeFiles) {
    count[nameOf(f)] = (count[nameOf(f)] || 0) + 1
    const k = `${nameOf(f)}\0${f.project || ''}`
    withProject[k] = (withProject[k] || 0) + 1
  }
  return composeFiles.reduce((acc, f) => {
    const name = nameOf(f)
    if (count[name] === 1) acc[f.file_id] = name
    else if (f.project && withProject[`${name}\0${f.project}`] === 1) acc[f.file_id] = `${name} · ${f.project}`
    else acc[f.file_id] = `${name} · #${f.file_id.slice(-6)}`
    return acc
  }, {})
}

/** Path of a container route, with ?host= so names repeated across hosts resolve. */
const cpath = (c, suffix = '') => `/containers/${encodeURIComponent(c.name)}${suffix}${hostQuery(c)}`

// Container functions take the container ({ name, host_id }) from the list.
export const api = {
  // Health
  health:           ()           => request('GET',    '/health'),
  about:            ()           => request('GET',    '/about'),
  testEmail:        ()           => request('POST',   '/email/test'),

  // Containers
  listContainers:   ()           => request('GET',    '/containers'),
  getContainer:     (c)          => request('GET',    cpath(c)),
  containerDetails: (c)          => request('GET',    cpath(c, '/details')),
  deleteContainer:  (c)          => request('DELETE', cpath(c)),

  // Logs (JSON polling + WebSocket live stream)
  fetchLogs: (c, { tail = 200 } = {}) => {
    const q = new URLSearchParams({ tail: String(tail), follow: '0', format: 'json' })
    if (c.host_id) q.set('host', c.host_id)
    return request('GET', `/containers/${encodeURIComponent(c.name)}/logs?${q}`)
  },

  openLogsSocket: (c, { tail = 200, onOpen, onLine, onError, onDone } = {}) => {
    const proto = window.location.protocol === 'https:' ? 'wss:' : 'ws:'
    const q = new URLSearchParams({ tail: String(tail) })
    if (c.host_id) q.set('host', c.host_id)
    // The API key goes in the Sec-WebSocket-Protocol header (browsers can't
    // set others on a WebSocket), never in the URL, where proxies log it.
    const protocols = ['dockradar.logs']
    const key = getApiKey()
    if (key) {
      const b64url = btoa(String.fromCharCode(...new TextEncoder().encode(key)))
        .replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '')
      protocols.push(`dockradar.key.${b64url}`)
    }
    const ws = new WebSocket(`${proto}//${window.location.host}${BASE}/containers/${encodeURIComponent(c.name)}/logs/ws?${q}`, protocols)
    let closedByClient = false
    ws.onopen = () => onOpen?.()
    ws.onmessage = (ev) => {
      try {
        const msg = JSON.parse(ev.data)
        if (msg.type === 'line') onLine?.(msg.line)
        else if (msg.type === 'error') onError?.(msg.error)
        else if (msg.type === 'done') onDone?.()
      } catch {
        onLine?.(ev.data)
      }
    }
    ws.onerror = () => {
      if (!closedByClient) onError?.('WebSocket connection error')
    }
    ws.onclose = () => {
      if (!closedByClient) onDone?.()
    }
    return {
      close: () => {
        closedByClient = true
        ws.close()
      },
    }
  },

  // Logs (SSE stream)
  streamLogs: async (c, { tail = 200, follow = true, signal, onLine, onError, onDone } = {}) => {
    const q = new URLSearchParams({ tail: String(tail), follow: follow ? '1' : '0' })
    if (c.host_id) q.set('host', c.host_id)
    const res = await apiFetch(`/containers/${encodeURIComponent(c.name)}/logs?${q}`, {
      headers: { ...authHeaders() },
      signal,
    })
    if (!res.ok) throw await parseError(res)
    if (!res.body) { onDone?.(); return }
    const reader = res.body.getReader()
    const decoder = new TextDecoder()
    let buf = ''
    let eventName = 'message'
    const dispatch = (block) => {
      let data = ''
      eventName = 'message'
      for (const line of block.split(/\r?\n/)) {
        if (line.startsWith('event:')) eventName = line.slice(6).trim()
        else if (line.startsWith('data:')) data += line.slice(5).trimStart() + '\n'
      }
      data = data.replace(/\n$/, '')
      if (!data && eventName === 'message') return
      if (eventName === 'done') { onDone?.(); return }
      if (eventName === 'log_error') {
        try { onError?.(JSON.parse(data)) } catch { onError?.(data) }
        return
      }
      try { onLine?.(JSON.parse(data)) } catch { onLine?.(data) }
    }
    while (true) {
      const { value, done } = await reader.read()
      if (done) break
      buf += decoder.decode(value, { stream: true })
      const parts = buf.split(/\r?\n\r?\n/)
      buf = parts.pop() ?? ''
      for (const part of parts) {
        if (part.trim()) dispatch(part)
      }
    }
    if (buf.trim()) dispatch(buf)
    onDone?.()
  },

  // Scan
  triggerScan:      ()           => request('POST',   '/scan'),
  scanStatus:       ()           => request('GET',    '/scan/status'),
  scanContainer:    (c)          => request('POST',   cpath(c, '/scan')),

  // Updates
  updateOne:        (c)          => request('POST',   cpath(c, '/update')),
  updateSelected:   (ids)        => request('POST',   '/update/selected', { ids }),
  updateAll:        ()           => request('POST',   '/update/all'),
  /** mode: 'off' | 'pull' | 'compose' - applied after each scan that finds a new image. */
  setAutoUpdate:    (c, mode)    => request('PUT',    cpath(c, '/auto-update'), { mode }),
}

// Settings (values saved here override the env file)
export const settingsApi = {
  get:  ()                    => request('GET', '/settings'),
  save: (values, reset = [])  => request('PUT', '/settings', { values, reset }),
}

// Registry credentials for private images (passwords are never returned)
export const registriesApi = {
  list:   ()                          => request('GET',    '/registries'),
  save:   (host, username, password)  => request('PUT',    `/registries/${encodeURIComponent(host)}`, { username, password: password || null }),
  remove: (host)                      => request('DELETE', `/registries/${encodeURIComponent(host)}`),
  test:   ({ host, username, password, image }) =>
    request('POST', '/registries/test', { host, username, password: password || null, image: image || null }),
}

/** Registry host of an image repository: 'nginx' → 'docker.io', 'ghcr.io/o/a' → 'ghcr.io'. */
export function registryHostOf(repository = '') {
  const first = repository.split('/')[0]
  if (repository.includes('/') && (first.includes('.') || first.includes(':') || first === 'localhost')) {
    const host = first.toLowerCase()
    return ['index.docker.io', 'registry-1.docker.io'].includes(host) ? 'docker.io' : host
  }
  return 'docker.io'
}

// Compose
export const composeApi = {
  list:          ()                              => request('GET',    '/compose'),
  upload:        async (file) => {
    const fd = new FormData()
    fd.append('file', file)
    const res = await apiFetch('/compose', { method: 'POST', body: fd, headers: authHeaders() })
    if (!res.ok) throw await parseError(res)
    return res.json()
  },
  deleteFile:    (fileId)                        => request('DELETE', `/compose/${fileId}`),
  associations:  ()                              => request('GET',    '/compose/associations'),
  associate:     (c, fileId, svc)                => request('POST',   '/compose/associate', { container_name: c.name, host_id: c.host_id, file_id: fileId, service_name: svc }),
  disassociate:  (c)                             => request('DELETE', `/compose/associate/${encodeURIComponent(c.name)}${hostQuery(c)}`),
  resetLink:     (c)                             => request('POST',   `/compose/associate/${encodeURIComponent(c.name)}/reset${hostQuery(c)}`),
  patch:         (fileId, meta)                  => request('PATCH',  `/compose/${fileId}`, meta),
  links:         (fileId)                        => request('GET',    `/compose/${fileId}/links`),
  check:         (fileId, hostId)                => request('GET',    `/compose/${fileId}/check${hostId ? `?host=${encodeURIComponent(hostId)}` : ''}`),
  putCompanion:  (fileId, path, content)         => request('PUT',    `/compose/${fileId}/companions`, { path, content }),
  deleteCompanion: (fileId, path)                => request('DELETE', `/compose/${fileId}/companions/${path.split('/').map(encodeURIComponent).join('/')}`),
  updateViaCompose: (c)                          => request('POST',   cpath(c, '/compose-update')),
  getContent:        (fileId)                        => request('GET',    `/compose/${fileId}/content`),
  updateContent:     (fileId, text)                  => request('PUT',    `/compose/${fileId}`, { content: text }),
  diff:              (c)                             => request('GET',    cpath(c, '/compose-diff')),
}

// Docker hosts and their agents. Adding a host or rotating its token returns
// the token once, with ready-to-paste install commands.
export const hostsApi = {
  list:        ()                => request('GET',    '/hosts'),
  create:      (name)            => request('POST',   '/hosts', { name }),
  update:      (id, values)      => request('PATCH',  `/hosts/${encodeURIComponent(id)}`, values),
  remove:      (id)              => request('DELETE', `/hosts/${encodeURIComponent(id)}`),
  rotateToken: (id)              => request('POST',   `/hosts/${encodeURIComponent(id)}/rotate-token`),
}

// Webhooks that update the containers running one image. Creating one or
// rotating its token returns the token once, with ready-to-paste calls.
export const webhooksApi = {
  list:        ()                => request('GET',    '/webhooks'),
  create:      (name, image)     => request('POST',   '/webhooks', { name, image }),
  remove:      (id)              => request('DELETE', `/webhooks/${encodeURIComponent(id)}`),
  rotateToken: (id)              => request('POST',   `/webhooks/${encodeURIComponent(id)}/rotate-token`),
}
