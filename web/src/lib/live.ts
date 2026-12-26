// Live status: every status query reads its topic ("status:<name>") from the
// shared websocket and falls back to polling every 5 s while the socket is
// down. The server pushes the same JSON the REST endpoint returns.
import { useEffect, useState } from 'react'
import { useQuery, useQueryClient, type QueryKey, type UseQueryOptions, type UseQueryResult } from '@tanstack/react-query'
import { socket } from './ws'
import { applyEvent, liveInterval } from './livelogic'

type Opts<T> = Omit<UseQueryOptions<T, Error, T, QueryKey>, 'refetchInterval'> & {
  /** The status topic, "status:<name>". */
  topic: string
  /** The REST fallback's interval while the socket is down (capped at 5000). */
  refetchInterval?: number | false
}

export function useLiveQuery<T>(opts: Opts<T>): UseQueryResult<T, Error> {
  const { topic, refetchInterval, ...rest } = opts
  const qc = useQueryClient()
  const [up, setUp] = useState(socket.up)
  const [failed, setFailed] = useState(false)
  const [visible, setVisible] = useState(typeof document === 'undefined' || !document.hidden)
  const keyStr = JSON.stringify(opts.queryKey)

  useEffect(() => {
    const off = socket.onStatus(setUp)
    return () => void off()
  }, [])
  useEffect(() => {
    const on = () => {
      setVisible(!document.hidden)
      if (!document.hidden) void qc.invalidateQueries({ queryKey: opts.queryKey })
    }
    document.addEventListener('visibilitychange', on)
    return () => document.removeEventListener('visibilitychange', on)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [keyStr, qc])
  useEffect(() => {
    if (!visible || opts.enabled === false) return
    setFailed(false)
    return socket.subscribe(topic, (e) => {
      const ok = applyEvent(
        e,
        (d) => qc.setQueryData(opts.queryKey, d),
        () => void qc.invalidateQueries({ queryKey: opts.queryKey }),
      )
      setFailed(!ok)
    })
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [topic, keyStr, visible, opts.enabled, qc])

  return useQuery<T, Error, T, QueryKey>({
    ...rest,
    refetchInterval: liveInterval(up, failed, refetchInterval),
    refetchIntervalInBackground: false,
  })
}
