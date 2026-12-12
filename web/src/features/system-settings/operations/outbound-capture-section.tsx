import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useEffect, useId, useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { Dialog } from '@/components/dialog'
import { Alert, AlertDescription } from '@/components/ui/alert'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from '@/components/ui/card'
import { Checkbox } from '@/components/ui/checkbox'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { api } from '@/lib/api'
import dayjs from '@/lib/dayjs'
import { formatBytes } from '@/lib/format'
import { requireServerSuccess } from '@/lib/server-error-message'
import { cn } from '@/lib/utils'

type CaptureTiming = {
  request_id?: string
  attempt?: number
  dns_ms?: number
  tcp_ms?: number
  tls_ms?: number
  connection_reused?: boolean
  outbound_to_first_response_byte_ms?: number
  upstream_request_id?: string
  upstream_request_id_header?: string
  http_version?: string
  tls_version?: string
  remote_peer?: string
  dns_addresses?: string[]
  tls_cipher?: string
  tls_alpn?: string
  dns_failure?: string
  tcp_dial_failure?: string
  tls_failure?: string
  tcp_connection_rtt_us?: number
  tcp_connection_total_retransmits?: number
  status?: number
  summary_only?: boolean
  transport_failed?: boolean
  start_to_outbound_ms?: number
  outbound_to_written_ms?: number
  write_to_headers_ms?: number
  outbound_to_headers_ms?: number
  headers_to_first_sse_ms?: number
  first_sse_to_first_text_ms?: number
  outbound_to_first_text_ms?: number
  outbound_to_stream_end_ms?: number
  outbound_to_scanner_end_ms?: number
  downstream_first_write_ms?: number
  downstream_last_write_ms?: number
  downstream_bytes?: number
  downstream_write_failed?: boolean
  downstream_content_available?: boolean
  upstream_event_capture?: string
  downstream_event_capture?: string
  gateway_to_route_ready_ms?: number
  gateway_to_outbound_ms?: number
  gateway_to_handler_end_ms?: number
  downstream_capture_failed?: boolean
  inbound_body_capture?: string
  outbound_body_capture?: string
  inbound_headers_capture?: string
  outbound_headers_capture?: string
  response_body_capture?: string
  inbound_request_bytes?: number
  outbound_request_bytes?: number
}


type CaptureRecord = {
  id: string
  request_id: string
  channel_id: number
  attempt: number
  started_at: string
  finished_at?: string
  state: string
  stop_reason?: string
  bytes: number
  failure?: string
  timings?: CaptureTiming | null
}

type CaptureSession = {
  id: string
  channel_id: number
  started_at: string
  ends_at: string
  ended_at?: string
  state: string
  end_reason?: string
  request_count: number
  bytes: number
  packet_capture?: { peer: string; port: number }
  packet_capture_state?: 'capturing' | 'ready' | 'unavailable'
  tls_key_log_state?: 'ready' | 'unavailable'
}

type CaptureActive = {
  session_id: string
  channel_id: number
  started_at: string
  ends_at: string
}

type CaptureStatus = {
  active: CaptureActive | null
  sessions: CaptureSession[]
  storage: { used_bytes: number; available_bytes: number; total_bytes: number }
  max_minutes: number
}

type CaptureResponse = { success: boolean; data: CaptureStatus }
type RecordsResponse = { success: boolean; data: { records: CaptureRecord[] } }

type BadgeVariant =
  | 'default'
  | 'secondary'
  | 'destructive'
  | 'warning'
  | 'outline'

const captureURL = '/api/outbound-capture'
const captureKey = ['outbound-capture'] as const
const captureOptions = { headers: { 'X-Outbound-Capture': '1' } }
const previewBytes = 512 * 1024
const lowDiskBytes = 256_000_000

function stateVariant(state: string): BadgeVariant {
  switch (state) {
    case 'active':
    case 'capturing':
      return 'default'
    case 'completed':
      return 'secondary'
    case 'error':
      return 'destructive'
    case 'expired':
    case 'interrupted':
    case 'incomplete':
      return 'warning'
    default:
      return 'outline'
  }
}

function formatTime(value?: string) {
  return value ? dayjs(value).format('YYYY-MM-DD HH:mm:ss Z') : '—'
}

function formatMilliseconds(value?: number) {
  return typeof value === 'number' ? `${value} ms` : null
}

type EventDirection = 'upstream' | 'downstream'

type CapturedEvent = {
  direction: EventDirection
  start: number
  length: number
  micros: number
  kind: 'data' | 'control' | 'partial'
}

function CapturedEvents(props: { url: string; upstream: boolean; downstream: boolean }) {
  const { t } = useTranslation()
  const [selected, setSelected] = useState<CapturedEvent | null>(null)
  const kindLabel = { data: t('SSE data event'), control: t('SSE control frame'), partial: t('Incomplete') }
  const events = useQuery({
    queryKey: [...captureKey, 'events', props.url, props.upstream, props.downstream],
    gcTime: 0,
    retry: false,
    queryFn: async ({ signal }) => {
      const directions = (['upstream', 'downstream'] as const).filter((direction) => props[direction])
      const lists = await Promise.all(directions.map(async (direction) => {
        const response = await api.get<string>(`${props.url}?direction=${direction}-events&preview=1`, {
          ...captureOptions, responseType: 'text', signal,
        })
        const lines = response.data.split('\n')
        lines.pop()
        const rows: CapturedEvent[] = []
        for (const line of lines) {
          const [start, length, micros, kind] = line.split(' ')
          const values = [Number(start), Number(length), Number(micros)]
          if (!values.every(Number.isSafeInteger) || values[0] < 0 || values[1] <= 0 || (kind !== 'data' && kind !== 'control' && kind !== 'partial')) continue
          rows.push({ direction, start: values[0], length: values[1], micros: values[2], kind })
        }
        return rows
      }))
      return lists.flat().sort((a, b) => a.micros - b.micros).slice(0, 200)
    },
  })
  const rawEvent = useQuery({
    queryKey: [...captureKey, 'event-body', props.url, selected?.direction, selected?.start, selected?.length],
    enabled: selected !== null,
    gcTime: 0,
    retry: false,
    queryFn: async ({ signal }) => {
      if (!selected) return ''
      const response = await api.get<string>(`${props.url}?direction=${selected.direction}&offset=${selected.start}&length=${selected.length}&preview=1`, {
        ...captureOptions, responseType: 'text', signal,
      })
      return response.data
    },
  })

  return (
    <div className='max-h-[65vh] min-w-0 space-y-2 overflow-auto'>
      <p className='text-muted-foreground text-xs'>
        {t('Up to 200 events from the captured index. Times are relative to outbound start and mark a gateway read or write, not network arrival.')}
      </p>
      {(!props.upstream || !props.downstream) && <p className='text-muted-foreground text-xs'>{t('One direction has no event index.')}</p>}
      {events.isPending && <p>{t('Loading...')}</p>}
      {events.isError && <p>{t('Unable to read this capture')}</p>}
      {events.data?.map((entry) => {
        const open = selected === entry
        return (
          <div key={`${entry.direction}-${entry.start}`} className='min-w-0 rounded border p-1'>
            <Button variant='ghost' size='sm' className='h-auto w-full justify-start whitespace-normal' aria-expanded={open} onClick={() => setSelected(open ? null : entry)}>
              {(entry.micros / 1000).toFixed(3)} ms · {entry.direction === 'upstream' ? t('Upstream read') : t('Downstream write')} · {formatBytes(entry.length)}
              {' · '}{kindLabel[entry.kind]}
            </Button>
            {open && (
              <div className='space-y-1 px-2 pb-2'>
                {rawEvent.isPending && <p>{t('Loading...')}</p>}
                {rawEvent.isError && <p>{t('Unable to read this capture')}</p>}
                {entry.length > previewBytes && <p className='text-muted-foreground text-xs'>{t('This event exceeds 512 KiB. Download the original stream to see the rest.')}</p>}
                {rawEvent.isSuccess && <pre className='bg-muted max-h-72 overflow-auto rounded p-2 text-xs break-all whitespace-pre-wrap' tabIndex={0}>{rawEvent.data}</pre>}
              </div>
            )}
          </div>
        )
      })}
    </div>
  )
}

export function OutboundCaptureSection() {
  const { t } = useTranslation()
  const id = useId()
  const queryClient = useQueryClient()
  const [channel, setChannel] = useState('')
  const [minutes, setMinutes] = useState('5')
  const [confirm, setConfirm] = useState(false)
  const [requestBodies, setRequestBodies] = useState(false)
  const [requestHeaders, setRequestHeaders] = useState(false)
  const [packetCapture, setPacketCapture] = useState(false)
  const [peerOverride, setPacketPeer] = useState<string | null>(null)
  const [portOverride, setPacketPort] = useState<string | null>(null)
  const peerSuggestion = useQuery({
    queryKey: [...captureKey, 'peer', channel],
    enabled: packetCapture && /^\d+$/.test(channel) && Number(channel) > 0,
    retry: false,
    refetchOnWindowFocus: false,
    queryFn: async ({ signal }) => {
      const response = await api.get<{
        success: boolean
        data: { peer: string; port: number } | null
      }>(`${captureURL}/channels/${encodeURIComponent(channel)}/peer`, {
        ...captureOptions,
        signal,
      })
      return requireServerSuccess(response.data).data
    },
  })
  const packetPeer = peerOverride ?? peerSuggestion.data?.peer ?? ''
  const packetPort = portOverride ?? String(peerSuggestion.data?.port ?? 443)
  const [selectedSession, setSelectedSession] = useState<string | null>(null)
  const [selectedRecord, setSelectedRecord] = useState<string | null>(null)
  const [sessionToDelete, setSessionToDelete] = useState<string | null>(null)

  const status = useQuery({
    queryKey: captureKey,
    queryFn: async () => {
      const response = await api.get<CaptureResponse>(
        captureURL,
        captureOptions
      )
      return requireServerSuccess(response.data).data
    },
    refetchInterval: 3000,
    retry: false,
  })

  const sessions = status.data?.sessions ?? []
  const activeID = status.data?.active?.session_id ?? null
  const sessionID =
    selectedSession && sessions.some((item) => item.id === selectedSession)
      ? selectedSession
      : (sessions[0]?.id ?? null)

  useEffect(() => {
    if (!status.data) return
    const ids = new Set(status.data.sessions.map((item) => item.id))
    if (selectedSession && !ids.has(selectedSession)) {
      setSelectedSession(status.data.sessions[0]?.id ?? null)
    }
  }, [status.data, selectedSession])

  useEffect(() => {
    setSelectedRecord(null)
  }, [sessionID])

  const records = useQuery({
    queryKey: [...captureKey, 'records', sessionID],
    enabled: Boolean(sessionID),
    refetchInterval: sessionID && sessionID === activeID ? 3000 : false,
    retry: false,
    queryFn: async () => {
      const response = await api.get<RecordsResponse>(
        `${captureURL}/sessions/${encodeURIComponent(sessionID ?? '')}`,
        captureOptions
      )
      return requireServerSuccess(response.data).data.records
    },
  })

  const change = useMutation({
    mutationFn: async (enable: boolean) => {
      const response = enable
        ? await api.put<CaptureResponse>(
            captureURL,
            {
              channel_id: Number(channel),
              minutes: Number(minutes),
              request_bodies: requestBodies,
              request_headers: requestHeaders,
              packet_capture: packetCapture
                ? { peer: packetPeer.trim(), port: Number(packetPort) }
                : undefined,
            },
            captureOptions
          )
        : await api.delete<CaptureResponse>(captureURL, captureOptions)
      return requireServerSuccess(response.data).data
    },
    onSuccess: (data) => {
      queryClient.setQueryData(captureKey, data)
      setSelectedSession(
        data.active?.session_id ?? data.sessions[0]?.id ?? null
      )
      setConfirm(false)
      setRequestBodies(false)
      setRequestHeaders(false)
      setPacketCapture(false)
    },
    onError: () => {
      toast.error(
        packetCapture
          ? t('Unable to start packet capture')
          : t('Failed to change capture state')
      )
    },
  })

  const deleteSession = useMutation({
    mutationFn: async (id: string) => {
      const response = await api.delete<{ success: boolean }>(
        `${captureURL}/sessions/${encodeURIComponent(id)}`,
        captureOptions
      )
      requireServerSuccess(response.data)
    },
    onSuccess: async (_, id) => {
      await queryClient.cancelQueries({ queryKey: captureKey, exact: true })
      queryClient.setQueryData<CaptureStatus>(captureKey, (data) =>
        data && {
          ...data,
          sessions: data.sessions.filter((item) => item.id !== id),
        }
      )
      setSelectedSession((previous) => (previous === id ? null : previous))
      setSessionToDelete(null)
      await queryClient.invalidateQueries({ queryKey: captureKey, exact: true })
    },
    onError: () =>
      toast.error(
        t('Unable to delete capture session. Stop capture and wait for any ongoing writes.')
      ),
  })

  const record = records.data?.find((item) => item.id === selectedRecord)
  const [direction, setDirection] = useState<'upstream' | 'downstream' | 'inbound' | 'outbound' | 'inbound-headers' | 'outbound-headers' | 'response' | 'events'>('upstream')
  const rawTitle = {
    events: t('SSE event timeline'),
    upstream: t('Raw upstream SSE'),
    downstream: t('View downstream SSE'),
    inbound: t('View inbound request body'),
    outbound: t('View outbound request body'),
    'inbound-headers': t('View inbound request headers'),
    'outbound-headers': t('View outbound request headers'),
    response: t('View upstream response body'),
  }[direction]
  const rawPath = `${captureURL}/sessions/${encodeURIComponent(sessionID ?? '')}/${encodeURIComponent(record?.id ?? '')}`
  const rawURL = `${rawPath}?direction=${direction}`
  const raw = useQuery({
    queryKey: [...captureKey, 'raw', sessionID, record?.id, direction],
    enabled: Boolean(sessionID && record && direction !== 'events'),
    gcTime: 0,
    retry: false,
    refetchOnWindowFocus: false,
    queryFn: async ({ signal }) => {
      const response = await api.get<string>(
        `${rawURL}&preview=1`,
        { ...captureOptions, responseType: 'text', signal }
      )
      return response.data
    },
  })

  const maxMinutes = status.data?.max_minutes ?? 40
  const minutesNumber = Number(minutes)
  const valid =
    /^\d+$/.test(channel) &&
    /^\d+$/.test(minutes) &&
    Number(channel) > 0 &&
    Number.isInteger(minutesNumber) &&
    minutesNumber >= 1 &&
    minutesNumber <= maxMinutes &&
    (!packetCapture ||
      (packetPeer.trim() !== '' &&
        /^\d+$/.test(packetPort) &&
        Number(packetPort) >= 1 &&
        Number(packetPort) <= 65535))
  const storage = status.data?.storage
  const lowDisk = storage != null && storage.available_bytes < lowDiskBytes
  const storagePercent =
    storage && storage.total_bytes > 0
      ? Math.min(
          100,
          Math.round((storage.used_bytes / storage.total_bytes) * 100)
        )
      : 0

  const stateLabel = useMemo(
    () => (state: string) => {
      switch (state) {
        case 'active':
        case 'capturing':
          return t('Capturing')
        case 'completed':
          return t('Completed')
        case 'incomplete':
          return t('Incomplete')
        case 'stopped':
          return t('Stopped')
        case 'expired':
          return t('Expired')
        case 'interrupted':
          return t('Interrupted')
        case 'empty':
          return t('No data')
        case 'error':
          return t('Write error')
        default:
          return state
      }
    },
    [t]
  )

  const captureTimeline = (item: CaptureRecord) => {
    const timings = item.timings ?? {}
    const outbound = timings.gateway_to_outbound_ms
    const headers = timings.outbound_to_headers_ms
    const firstEvent = timings.headers_to_first_sse_ms
    const events: Array<[string, number | undefined]> = [
      [t('Request written'), timings.outbound_to_written_ms],
      [t('First upstream response byte'), timings.outbound_to_first_response_byte_ms],
      [t('Upstream response headers received'), headers],
      [
        t('First upstream SSE event'),
        headers != null && firstEvent != null ? headers + firstEvent : undefined,
      ],
      [t('First upstream visible text'), timings.outbound_to_first_text_ms],
      [t('First downstream write'), timings.downstream_first_write_ms],
      [t('Last downstream write'), timings.downstream_last_write_ms],
      [t('Upstream scanner ended'), timings.outbound_to_scanner_end_ms],
      [t('Stream handling ended'), timings.outbound_to_stream_end_ms],
    ]
    const points = events.flatMap(([label, value]) =>
      value != null ? [{ label, value: (outbound ?? 0) + value }] : []
    )
    if (outbound != null) {
      points.unshift({ label: t('Outbound started'), value: outbound })
      if (timings.gateway_to_route_ready_ms != null) {
        points.unshift({
          label: t('Route ready'),
          value: timings.gateway_to_route_ready_ms,
        })
      }
      points.unshift({ label: t('Gateway entry'), value: 0 })
      if (timings.gateway_to_handler_end_ms != null) {
        points.push({
          label: t('Gateway handler ended'),
          value: timings.gateway_to_handler_end_ms,
        })
      }
    }
    return points.sort((a, b) => a.value - b.value)
  }

  const captureMetrics = (
    item: CaptureRecord
  ): Array<{ label: string; value?: number; fallback?: string | null }> => {
    const timings = item.timings ?? {}
    const reused = timings.connection_reused === true
    const noVisibleText =
      item.state === 'completed' &&
      timings.headers_to_first_sse_ms != null &&
      timings.outbound_to_first_text_ms == null
    return [
      {
        label: 'Post-routing timestamp → outbound start',
        value: timings.start_to_outbound_ms,
      },
      {
        label: 'DNS lookup',
        value: timings.dns_ms,
        fallback: reused ? t('Reused connection') : null,
      },
      {
        label: 'TCP connect',
        value: timings.tcp_ms,
        fallback: reused ? t('Reused connection') : null,
      },
      {
        label: 'TLS handshake',
        value: timings.tls_ms,
        fallback: reused ? t('Reused connection') : null,
      },
      { label: 'Write → headers', value: timings.write_to_headers_ms },
      {
        label: 'Headers → first event',
        value: timings.headers_to_first_sse_ms,
      },
      {
        label: 'First event → visible text',
        value: timings.first_sse_to_first_text_ms,
        fallback: noVisibleText ? t('No visible text') : null,
      },
    ]
  }

  const selectedSessionInfo = sessions.find((item) => item.id === sessionID)

  const copyRaw = async () => {
    if (!raw.data) return
    try {
      await navigator.clipboard.writeText(raw.data)
      toast.success(t('Copied'))
    } catch {
      toast.error(t('Unable to copy this capture'))
    }
  }

  const downloadCapture = async (sourceURL: string, filename: string) => {
    let blob: Blob
    try {
      const response = await api.get<Blob>(sourceURL, { ...captureOptions, responseType: 'blob' })
      blob = response.data
    } catch {
      toast.error(t('Unable to read this capture'))
      return
    }
    const url = URL.createObjectURL(blob)
    const link = document.createElement('a')
    link.href = url
    link.download = filename
    link.click()
    setTimeout(() => URL.revokeObjectURL(url), 0)
  }

  const downloadRaw = () => {
    if (!raw.isSuccess) return
    let filename = `${record?.id ?? 'capture'}.${direction}.body`
    if (direction === 'upstream' || direction === 'downstream') {
      filename = `${record?.id ?? 'capture'}.${direction}.sse`
    } else if (direction === 'inbound-headers') {
      filename = `${record?.id ?? 'capture'}.inbound.headers.json`
    } else if (direction === 'outbound-headers') {
      filename = `${record?.id ?? 'capture'}.outbound.headers.json`
    } else if (direction === 'response') {
      filename = `${record?.id ?? 'capture'}.response.body`
    }
    void downloadCapture(rawURL, filename)
  }

  return (
    <section
      className='min-w-0 space-y-4'
      aria-label={t('Upstream SSE Capture')}
    >
      {status.isError && (
        <Alert variant='destructive'>
          <AlertDescription>
            {t('Unable to load capture records')}
          </AlertDescription>
        </Alert>
      )}
      {lowDisk && (
        <Alert className='border-warning/50'>
          <AlertDescription>
            {t(
              'Low disk space: only {{available}} remains. Capture continues until the disk is full.',
              { available: formatBytes(storage?.available_bytes ?? 0) }
            )}
          </AlertDescription>
        </Alert>
      )}

      <Card>
        <CardHeader className='bg-muted/20 border-b pb-4'>
          <div className='flex flex-wrap items-center justify-between gap-3'>
            <div className='flex min-w-0 items-center gap-2'>
              <span
                className={cn(
                  'size-2.5 shrink-0 rounded-full',
                  status.data?.active
                    ? 'bg-emerald-500'
                    : 'bg-muted-foreground/40'
                )}
              />
              <CardTitle>
                {status.data?.active ? t('Capturing') : t('Capture is off')}
              </CardTitle>
              {status.data?.active && (
                <Badge variant='secondary' className='font-mono'>
                  {t('Channel {{channel}}', {
                    channel: status.data.active.channel_id,
                  })}
                </Badge>
              )}
            </div>
            <span className='text-muted-foreground text-xs'>
              {t('Up to {{minutes}} minutes', { minutes: maxMinutes })}
            </span>
          </div>
          <CardDescription className='max-w-4xl text-xs leading-relaxed'>
            {t(
              'Raw upstream captures may contain sensitive text or tool arguments. They stay on the diagnostic host permanently until you remove them. Stopping capture ends recording for in-flight streams without interrupting their responses.'
            )}
          </CardDescription>
        </CardHeader>
        <CardContent className='grid gap-5 pt-4 lg:grid-cols-[minmax(0,1fr)_22rem]'>
          <div className='space-y-4'>
            <div className='grid gap-3 sm:grid-cols-3'>
              <div className='bg-muted/20 rounded-lg border px-3 py-2.5'>
                <div className='text-muted-foreground text-xs'>
                  {t('Session')}
                </div>
                <div
                  className='mt-1 truncate font-mono text-xs'
                  title={status.data?.active?.session_id}
                >
                  {status.data?.active?.session_id ?? '—'}
                </div>
              </div>
              <div className='bg-muted/20 rounded-lg border px-3 py-2.5'>
                <div className='text-muted-foreground text-xs'>
                  {t('Started')}
                </div>
                <div className='mt-1'>
                  {formatTime(status.data?.active?.started_at)}
                </div>
              </div>
              <div className='bg-muted/20 rounded-lg border px-3 py-2.5'>
                <div className='text-muted-foreground text-xs'>{t('Ends')}</div>
                <div className='mt-1'>
                  {formatTime(status.data?.active?.ends_at)}
                </div>
              </div>
            </div>

            <div className='rounded-lg border px-3 py-2.5'>
              <div className='flex flex-wrap items-center justify-between gap-x-3 gap-y-1'>
                <span className='text-muted-foreground text-xs'>
                  {t('Storage')}
                </span>
                <span className='text-xs'>
                  {storage
                    ? t('{{used}} of {{total}} used · {{available}} free', {
                        used: formatBytes(storage.used_bytes),
                        total: formatBytes(storage.total_bytes),
                        available: formatBytes(storage.available_bytes),
                      })
                    : '—'}
                </span>
              </div>
              <div className='bg-muted mt-2 h-1.5 overflow-hidden rounded-full'>
                <div
                  className='bg-primary h-full rounded-full transition-[width]'
                  style={{ width: `${storagePercent}%` }}
                />
              </div>
            </div>
          </div>

          <form
            className='bg-muted/20 space-y-3 rounded-lg border p-3'
            onSubmit={(event) => {
              event.preventDefault()
              if (valid) setConfirm(true)
            }}
          >
            <div className='grid grid-cols-2 gap-3'>
              <div className='space-y-1.5'>
                <Label htmlFor={`${id}-channel`} className='text-xs'>
                  {t('Channel ID')}
                </Label>
                <Input
                  id={`${id}-channel`}
                  type='number'
                  min='1'
                  required
                  className='w-full'
                  value={channel}
                  onChange={(event) => {
                    setChannel(event.target.value)
                    setPacketPeer(null)
                    setPacketPort(null)
                  }}
                />
              </div>
              <div className='space-y-1.5'>
                <Label htmlFor={`${id}-minutes`} className='text-xs'>
                  {t('Duration (minutes)')}
                </Label>
                <Input
                  id={`${id}-minutes`}
                  type='number'
                  min='1'
                  max={maxMinutes}
                  required
                  className='w-full'
                  value={minutes}
                  onChange={(event) => setMinutes(event.target.value)}
                />
              </div>
            </div>
            <div className='flex items-center gap-2'>
              <Checkbox id={`${id}-request-bodies`} checked={requestBodies} onCheckedChange={setRequestBodies} />
              <Label htmlFor={`${id}-request-bodies`}>{t('Save raw request bodies (credential-free tests only)')}</Label>
            </div>
            <div className='flex items-center gap-2'>
              <Checkbox id={`${id}-request-headers`} checked={requestHeaders} onCheckedChange={setRequestHeaders} />
              <Label htmlFor={`${id}-request-headers`}>{t('Save raw request headers (includes auth headers)')}</Label>
            </div>
            <div className='flex items-center gap-2'>
              <Checkbox
                id={`${id}-packet-capture`}
                checked={packetCapture}
                onCheckedChange={setPacketCapture}
              />
              <Label htmlFor={`${id}-packet-capture`}>
                {t('Save packet capture (PCAP)')}
              </Label>
            </div>
            {packetCapture && (
              <div className='space-y-2'>
                <div className='grid grid-cols-2 gap-3'>
                  <div className='space-y-1.5'>
                    <Label htmlFor={`${id}-packet-peer`}>{t('TCP peer IP')}</Label>
                    <Input
                      id={`${id}-packet-peer`}
                      required
                      value={packetPeer}
                      onChange={(event) => setPacketPeer(event.target.value)}
                    />
                  </div>
                  <div className='space-y-1.5'>
                    <Label htmlFor={`${id}-packet-port`}>{t('TCP peer port')}</Label>
                    <Input
                      id={`${id}-packet-port`}
                      required
                      type='number'
                      min='1'
                      max='65535'
                      value={packetPort}
                      onChange={(event) => setPacketPort(event.target.value)}
                    />
                  </div>
                </div>
                <p className='text-muted-foreground text-xs'>
                  {t('The PCAP can include other traffic to this peer. It stops at 4,096 packets, and packets larger than 4,096 bytes are truncated.')}
                </p>
              </div>
            )}
            <div className='flex gap-2'>
              <Button
                type='submit'
                className='flex-1'
                disabled={!valid || change.isPending}
              >
                {status.data?.active
                  ? t('Replace capture')
                  : t('Start capture')}
              </Button>
              <Button
                type='button'
                variant='outline'
                className='flex-1'
                disabled={!status.data?.active || change.isPending}
                onClick={() => change.mutate(false)}
              >
                {t('Stop capture')}
              </Button>
            </div>
          </form>
        </CardContent>
      </Card>

      <ConfirmDialog
        open={confirm}
        onOpenChange={setConfirm}
        title={t('Start capture')}
        desc={
          requestHeaders
            ? t(
                'Raw request headers including authorization credentials will be stored on this host until manually deleted. Keep captured files local only.'
              )
            : t(
                'Upstream and downstream SSE will be stored on this host until manually deleted. Do not send credentials in request bodies or test content.'
              )
        }
        handleConfirm={() => change.mutate(true)}
        isLoading={change.isPending}
        disabled={!valid}
      />

      <ConfirmDialog
        open={sessionToDelete !== null}
        onOpenChange={(open) => {
          if (!open && !deleteSession.isPending) setSessionToDelete(null)
        }}
        title={t('Delete capture session')}
        desc={t('Permanently delete session {{id}} and all its files? This cannot be undone.', {
          id: sessionToDelete,
        })}
        confirmText={t('Delete')}
        destructive
        handleConfirm={() => {
          if (sessionToDelete) deleteSession.mutate(sessionToDelete)
        }}
        isLoading={deleteSession.isPending}
      />

      <div className='grid min-w-0 gap-4 lg:grid-cols-[20rem_minmax(0,1fr)]'>
        <Card className='min-w-0'>
          <CardHeader className='pb-3'>
            <CardTitle className='flex items-center justify-between gap-2'>
              <span>{t('Capture sessions')}</span>
              <Badge variant='secondary'>{sessions.length}</Badge>
            </CardTitle>
          </CardHeader>
          <CardContent className='max-h-[70vh] space-y-2 overflow-y-auto overscroll-contain pr-1'>
            {status.isPending && (
              <p className='text-muted-foreground text-sm'>{t('Loading...')}</p>
            )}
            {!status.isPending && sessions.length === 0 && (
              <div className='text-muted-foreground flex min-h-32 items-center justify-center rounded-lg border border-dashed p-4 text-center text-sm'>
                {t('No capture sessions yet')}
              </div>
            )}
            {sessions.map((item) => (
              <button
                key={item.id}
                type='button'
                aria-pressed={item.id === sessionID}
                className='bg-muted/20 hover:bg-muted/50 aria-pressed:border-primary/60 aria-pressed:bg-muted/50 w-full min-w-0 rounded-lg border p-3 text-start transition-colors'
                onClick={() => setSelectedSession(item.id)}
              >
                <span className='flex flex-wrap items-center gap-2'>
                  <Badge variant={stateVariant(item.state)}>
                    {stateLabel(item.state)}
                  </Badge>
                  <span className='font-mono text-xs break-all'>{item.id}</span>
                </span>
                <span className='text-muted-foreground mt-1 block text-xs'>
                  {t('Channel {{channel}}', { channel: item.channel_id })} ·{' '}
                  {formatTime(item.started_at)}
                </span>
                <span className='text-muted-foreground block text-xs'>
                  {t('{{count}} requests · {{size}}', {
                    count: item.request_count,
                    size: formatBytes(item.bytes),
                  })}
                </span>
              </button>
            ))}
          </CardContent>
        </Card>

        <Card className='min-w-0'>
          <CardHeader className='pb-3'>
            <CardTitle className='flex flex-wrap items-center justify-between gap-2'>
              <span>
                {t('Records ({{count}})', {
                  count: records.data?.length ?? 0,
                })}
              </span>
              {selectedSessionInfo && (
                <span className='text-muted-foreground max-w-full truncate font-mono text-xs font-normal'>
                  {selectedSessionInfo.id}
                </span>
              )}
              {selectedSessionInfo && selectedSessionInfo.id !== activeID && (
                <Button
                  type='button'
                  variant='outline'
                  size='sm'
                  onClick={() => setSessionToDelete(selectedSessionInfo.id)}
                >
                  {t('Delete capture session')}
                </Button>
              )}
            </CardTitle>
          </CardHeader>
          <CardContent className='max-h-[70vh] space-y-3 overflow-y-auto overscroll-contain pr-1'>
            {selectedSessionInfo?.packet_capture && (
              <div className='flex flex-wrap items-center justify-between gap-2 rounded-lg border p-3 text-sm'>
                <span>
                  PCAP · {selectedSessionInfo.packet_capture.peer} ·{' '}
                  {selectedSessionInfo.packet_capture.port}
                </span>
                {selectedSessionInfo.packet_capture_state === 'ready' && (
                  <Button
                    type='button'
                    variant='outline'
                    size='sm'
                    onClick={() =>
                      void downloadCapture(
                        `${captureURL}/sessions/${encodeURIComponent(selectedSessionInfo.id)}/upstream?direction=packets`,
                        `${selectedSessionInfo.id}.pcap`
                      )
                    }
                  >
                    {t('Download PCAP')}
                  </Button>
                )}
                {selectedSessionInfo.tls_key_log_state === 'ready' && (
                  <Button
                    type='button'
                    variant='outline'
                    size='sm'
                    onClick={() =>
                      void downloadCapture(
                        `${captureURL}/sessions/${encodeURIComponent(selectedSessionInfo.id)}/upstream?direction=keys`,
                        `${selectedSessionInfo.id}.tls.keys`
                      )
                    }
                  >
                    {t('Download TLS keys')}
                  </Button>
                )}
                {selectedSessionInfo.packet_capture_state === 'capturing' && (
                  <span>{t('Capturing')}</span>
                )}
                {selectedSessionInfo.packet_capture_state === 'unavailable' && (
                  <span>{t('No packet capture file was saved')}</span>
                )}
              </div>
            )}
            {!sessionID && (
              <div className='text-muted-foreground flex min-h-32 items-center justify-center rounded-lg border border-dashed p-4 text-center text-sm'>
                {t('No capture sessions yet')}
              </div>
            )}
            {records.isError && (
              <Alert variant='destructive'>
                <AlertDescription>
                  {t('Unable to load capture records')}
                </AlertDescription>
              </Alert>
            )}
            {records.isPending && sessionID && (
              <p className='text-muted-foreground text-sm'>{t('Loading...')}</p>
            )}
            {records.data?.length === 0 && (
              <div className='text-muted-foreground flex min-h-32 items-center justify-center rounded-lg border border-dashed p-4 text-center text-sm'>
                {t('No records in this session')}
              </div>
            )}
            {records.data?.map((item) => (
              <div
                key={item.id}
                className='bg-muted/20 min-w-0 space-y-2 rounded-lg border p-3'
              >
                <div className='flex flex-wrap items-center gap-2'>
                  <Badge variant={stateVariant(item.state)}>
                    {item.timings?.transport_failed
                      ? t('Upstream transport failed')
                      : stateLabel(item.state)}
                  </Badge>
                  <span className='font-mono text-xs break-all'>
                    <span className='text-muted-foreground font-sans'>{t('Gateway request ID')}: </span>
                    {item.request_id || item.id}
                  </span>
                </div>
                <div className='text-muted-foreground flex flex-wrap gap-x-4 gap-y-1 text-xs'>
                  <span>{formatTime(item.started_at)}</span>
                  <span>
                    {t('Channel {{channel}}', { channel: item.channel_id })}
                  </span>
                  <span>
                    {t('Attempt {{attempt}}', { attempt: item.attempt })}
                  </span>
                  <span>{formatBytes(item.bytes)}</span>
                  {item.timings?.inbound_request_bytes != null && (
                    <span>{t('Incoming body: {{size}}', { size: formatBytes(item.timings.inbound_request_bytes) })}</span>
                  )}
                  {item.timings?.outbound_request_bytes != null && (
                    <span>{t('Outgoing body length: {{size}}', { size: formatBytes(item.timings.outbound_request_bytes) })}</span>
                  )}
                  {item.timings?.downstream_bytes != null && (
                    <span>{t('Downstream body written: {{size}}', { size: formatBytes(item.timings.downstream_bytes) })}</span>
                  )}
                  {item.timings?.downstream_write_failed && <span>{t('Downstream write failed')}</span>}
                  {item.timings?.downstream_capture_failed && <span>{t('Unable to save downstream SSE')}</span>}
                  {item.finished_at && (
                    <span>
                      {t('Finished')} {formatTime(item.finished_at)}
                    </span>
                  )}
                  {typeof item.timings?.connection_reused === 'boolean' && (
                    <span>
                      {item.timings.connection_reused
                        ? t('Reused connection')
                        : t('New connection')}
                    </span>
                  )}
                </div>
                {item.timings && (
                  <dl className='flex flex-wrap gap-x-4 gap-y-1 text-xs'>
                    <div className='min-w-0'>
                      <dt className='text-muted-foreground'>{t('Upstream request ID')}</dt>
                      <dd className='break-all font-mono'>
                        {item.timings.upstream_request_id ?? t('Not recorded')}
                        {item.timings.upstream_request_id_header && (
                          <span className='text-muted-foreground'> ({item.timings.upstream_request_id_header})</span>
                        )}
                      </dd>
                    </div>
                    <div>
                      <dt className='text-muted-foreground'>HTTP / TLS</dt>
                      <dd>{[item.timings.http_version, item.timings.status, item.timings.tls_version].filter(Boolean).join(' · ') || t('Not recorded')}</dd>
                    </div>
                    {[
                      [t('DNS addresses'), item.timings.dns_addresses?.join(', ')],
                      [t('TLS cipher suite'), item.timings.tls_cipher],
                      ['ALPN', item.timings.tls_alpn],
                      [t('DNS lookup'), item.timings.dns_failure],
                      [t('TCP connect'), item.timings.tcp_dial_failure],
                      [t('TLS handshake'), item.timings.tls_failure],
                      [t('TCP connection RTT'), item.timings.tcp_connection_rtt_us == null ? t('Not recorded') : `${item.timings.tcp_connection_rtt_us / 1000} ms`],
                      [t('TCP connection cumulative retransmits'), item.timings.tcp_connection_total_retransmits ?? t('Not recorded')],
                    ].map(([label, value]) => value != null && value !== '' && (
                      <div key={label} className='min-w-0'>
                        <dt className='text-muted-foreground'>{label}</dt>
                        <dd className='break-all font-mono'>{value}</dd>
                      </div>
                    ))}
                    {item.timings.remote_peer && (
                      <div>
                        <dt className='text-muted-foreground'>{t('Remote peer (may be a proxy)')}</dt>
                        <dd className='break-all font-mono'>{item.timings.remote_peer}</dd>
                      </div>
                    )}
                  </dl>
                )}
                {item.timings?.summary_only && (
                  <p className='text-muted-foreground text-xs'>{t('HTTP summary only; no SSE archive.')}</p>
                )}
                {item.failure && (
                  <p className='text-destructive text-xs'>
                    {t('Capture write failed')}: {item.failure}
                  </p>
                )}
                <p className='text-muted-foreground text-xs font-medium'>
                  {item.timings?.gateway_to_outbound_ms != null
                    ? t('Timeline from gateway entry')
                    : t('Timeline from outbound start')}
                </p>
                <ol className='space-y-1 border-s ps-3 text-xs'>
                  {captureTimeline(item).map(({ label, value }) => (
                    <li key={label} className='flex flex-wrap items-baseline gap-x-3'>
                      <span className='min-w-20 font-mono tabular-nums'>
                        {formatMilliseconds(value)}
                      </span>
                      <span>{label}</span>
                    </li>
                  ))}
                </ol>
                <p className='text-muted-foreground text-xs font-medium'>
                  {t('Phase durations')}
                </p>
                <div className='grid gap-x-4 gap-y-1 text-xs sm:grid-cols-2 xl:grid-cols-3'>
                  {captureMetrics(item).map((metric) => (
                    <div key={metric.label}>
                      <span className='text-muted-foreground'>
                        {t(metric.label)}:{' '}
                      </span>
                      {formatMilliseconds(metric.value) ??
                        metric.fallback ??
                        t('Not recorded')}
                    </div>
                  ))}
                </div>
                {item.timings?.outbound_body_capture === 'unsupported' && (
                  <p className='text-muted-foreground text-xs'>{t('Outbound body not saved: no independent reader.')}</p>
                )}
                {[item.timings?.inbound_body_capture, item.timings?.outbound_body_capture].some((state) => state && state !== 'saved' && state !== 'unsupported') && (
                  <p className='text-muted-foreground text-xs'>{t('At least one request body could not be saved.')}</p>
                )}
                {!item.timings?.summary_only && item.timings?.upstream_event_capture !== 'saved' && item.timings?.downstream_event_capture !== 'saved' && (
                  <p className='text-muted-foreground text-xs'>{t('No SSE event timeline was recorded.')}</p>
                )}
                <div className='flex flex-wrap gap-2'>
                  {([
                    ['events', t('SSE event timeline'), item.timings?.upstream_event_capture === 'saved' || item.timings?.downstream_event_capture === 'saved'],
                    ['upstream', t('View raw SSE'), !item.timings?.summary_only],
                    ['downstream', t('View downstream SSE'), item.timings?.downstream_content_available],
                    ['inbound', t('View inbound request body'), item.timings?.inbound_body_capture === 'saved'],
                    ['outbound', t('View outbound request body'), item.timings?.outbound_body_capture === 'saved'],
                    ['inbound-headers', t('View inbound request headers'), item.timings?.inbound_headers_capture === 'saved'],
                    ['outbound-headers', t('View outbound request headers'), item.timings?.outbound_headers_capture === 'saved'],
                    ['response', t('View upstream response body'), item.timings?.response_body_capture === 'saved'],
                  ] as const).map(([kind, label, available]) => available && (
                    <Button key={kind} type='button' variant='outline' size='sm' onClick={() => { setDirection(kind); setSelectedRecord(item.id) }}>
                      {label}
                    </Button>
                  ))}
                  <Button
                    type='button'
                    variant='outline'
                    size='sm'
                    onClick={() =>
                      void downloadCapture(
                        `${captureURL}/sessions/${encodeURIComponent(sessionID ?? '')}/${encodeURIComponent(item.id)}/export`,
                        `${item.id}.capture.jsonl`
                      )
                    }
                  >
                    {t('Download readable JSONL')}
                  </Button>
                </div>
              </div>
            ))}
          </CardContent>
        </Card>
      </div>

      <Dialog
        open={Boolean(record)}
        onOpenChange={(open) => {
          if (!open) setSelectedRecord(null)
        }}
        title={rawTitle}
        description={record?.request_id || record?.id}
        contentClassName='sm:max-w-4xl'
        footer={record && (
          <>
            {direction === 'events' ? (
              (['upstream', 'downstream'] as const).map((side) => record.timings?.[`${side}_event_capture`] === 'saved' && (
                <Button key={side} type='button' variant='outline' onClick={() => void downloadCapture(`${rawPath}?direction=${side}&annotated=1`, `${record.id}.${side}.timed-sse.txt`)}>
                  {side === 'upstream' ? t('Download timed upstream SSE') : t('Download timed downstream SSE')}
                </Button>
              ))
            ) : (
              <>
                <Button type='button' variant='outline' onClick={copyRaw} disabled={!raw.data}>
                  {t('Copy')}
                </Button>
                <Button type='button' variant='outline' onClick={downloadRaw} disabled={!raw.data}>
                  {t('Download')}
                </Button>
              </>
            )}
            <Button type='button' onClick={() => setSelectedRecord(null)}>{t('Close')}</Button>
          </>
        )}
      >
        {direction === 'events' ? (
          <CapturedEvents key={rawPath} url={rawPath} upstream={record?.timings?.upstream_event_capture === 'saved'} downstream={record?.timings?.downstream_event_capture === 'saved'} />
        ) : <>
        {raw.isPending && <p>{t('Loading...')}</p>}
        {raw.isError && (
          <Alert variant='destructive'>
            <AlertDescription>
              {t('Unable to read this capture')}
            </AlertDescription>
          </Alert>
        )}
        {raw.isSuccess && (
          <div className='min-w-0 space-y-2'>
            <p className='text-muted-foreground text-xs'>{t('Preview and copy are limited to the first 512 KiB. Download includes the complete file.')}</p>
            <pre
              tabIndex={0}
              className='bg-muted max-h-[60vh] max-w-full overflow-auto rounded p-3 text-xs break-all whitespace-pre-wrap'
            >
              {raw.data.slice(0, previewBytes)}
            </pre>
          </div>
        )}
        </>}
      </Dialog>
    </section>
  )
}
