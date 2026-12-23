import { act, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import * as offline from '@/features/offline/storage'
import { StaffAccess, type StaffContext, type StaffSession } from './StaffAccess'

const binding = { accountId: 'staff-1', offlineBinding: 'session-1' }
const active = { type: 'active', ...binding }
const time = (ms: number) => new Date(Date.now() + ms).toISOString()
const tick = (ms: number) => act(() => vi.advanceTimersByTimeAsync(ms))

function setup() {
  vi.useFakeTimers()
  const sockets: Socket[] = []
  class Socket {
    url: string
    onmessage?: (event: MessageEvent) => void
    onclose?: () => void
    onerror?: () => void
    close = vi.fn()
    constructor(url: string) {
      this.url = url
      sockets.push(this)
    }
    sendFrame(frame: unknown = active) {
      return act(async () => this.onmessage?.(new MessageEvent('message', { data: JSON.stringify(frame) })))
    }
  }
  const session: StaffSession = {
    ...binding, displayName: 'Сотрудник', role: 'manager', permissions: ['view'],
    expiresAt: time(60_000), idleExpiresAt: time(30_000),
  }
  const request = vi.fn<typeof fetch>().mockImplementation(async () => Response.json(session))
  vi.stubGlobal('WebSocket', Socket)
  vi.stubGlobal('fetch', request)
  const child = vi.fn((access: StaffContext) => <p>{access.session.displayName}</p>)
  const { unmount } = render(<StaffAccess>{child}</StaffAccess>)
  return { request, session, child, unmount, socket: () => sockets.at(-1)!, access: () => child.mock.calls.at(-1)![0] }
}

afterEach(() => {
  vi.restoreAllMocks()
  localStorage.removeItem(offline.marker)
})

it.each(['manager', 'supervisor'] as const)('ждет удаления копии пассажира до показа экрана %s', async role => {
  const cleared = Promise.withResolvers<void>()
  const clear = vi.spyOn(offline, 'clearCopy').mockReturnValue(cleared.promise)
  localStorage.setItem(offline.marker, 'passenger')
  const { session, socket, child } = setup()
  session.role = role
  expect(clear).not.toHaveBeenCalled()
  await socket().sendFrame()
  expect(clear).toHaveBeenCalledOnce()
  expect(child).not.toHaveBeenCalled()
  await act(async () => cleared.resolve())
  expect(screen.getByText('Сотрудник')).toBeVisible()
})

it('сохраняет копию при несовпадении канала и сессии и обрыве повторной проверки', async () => {
  localStorage.setItem(offline.marker, 'passenger')
  const { socket, request } = setup()
  await socket().sendFrame({ ...active, offlineBinding: 'other' })
  request.mockRejectedValueOnce(new TypeError())
  await socket().sendFrame()
  expect(screen.getByRole('alert')).toBeVisible()
  expect(localStorage.getItem(offline.marker)).toBe('passenger')
})

it('ждет первый active, читает сессию один раз и не продлевает ее фоновыми кадрами', async () => {
  const { request, child, socket } = setup()
  expect(socket().url).toBe('ws://' + location.host + '/api/v1/staff/access-events')
  expect(child).not.toHaveBeenCalled()
  expect(request).not.toHaveBeenCalled()
  await socket().sendFrame()
  expect(screen.getByText('Сотрудник')).toBeVisible()
  expect(request).toHaveBeenCalledWith('/api/v1/session', expect.objectContaining({ method: 'GET', cache: 'no-store' }))
  await tick(5000)
  await socket().sendFrame()
  await tick(9999)
  expect(screen.getByText('Сотрудник')).toBeVisible()
  expect(request).toHaveBeenCalledTimes(1)
  await tick(1)
  expect(screen.queryByText('Сотрудник')).not.toBeInTheDocument()
  expect(socket().close).toHaveBeenCalledOnce()
})

it.each(['accountId', 'offlineBinding'])('после смены %s проверяет сессию заново без показа старых данных', async key => {
  const { socket, child, request } = setup()
  const first = socket()
  await first.sendFrame({ ...active, [key]: 'other' })
  expect(first.close).toHaveBeenCalledOnce()
  expect(child).not.toHaveBeenCalled()
  await socket().sendFrame()
  await first.sendFrame({ type: 'revoked' })
  expect(request).toHaveBeenCalledTimes(2)
  expect(screen.getByText('Сотрудник')).toBeVisible()
})

it.each(['revoked', 'error', 'close', 'offline', 'denied'])('закрывает сессию и команды при %s', async event => {
  const { socket, request, access } = setup()
  await socket().sendFrame()
  const context = access()
  if (event === 'revoked') await socket().sendFrame({ type: 'revoked' })
  if (event === 'close') act(() => socket().onclose?.())
  if (event === 'error') act(() => socket().onerror?.())
  if (event === 'offline') fireEvent(window, new Event('offline'))
  if (event === 'denied') act(context.deny)
  expect(context.signal.aborted).toBe(true)
  expect(screen.queryByText('Сотрудник')).not.toBeInTheDocument()
  await expect(context.activity()).rejects.toThrow()
  expect(request).toHaveBeenCalledTimes(1)
  if (event === 'offline') fireEvent(window, new Event('online'))
  else fireEvent.click(screen.getByRole('button', { name: 'Проверить доступ' }))
  expect(screen.queryByText('Сотрудник')).not.toBeInTheDocument()
  await socket().sendFrame()
  expect(screen.getByText('Сотрудник')).toBeVisible()
})

it('не принимает запоздалую сессию скрытой вкладки, при возврате открывает новый канал', async () => {
  const { socket, child, request, session } = setup()
  const pending = Promise.withResolvers<Response>()
  request.mockReturnValueOnce(pending.promise)
  const first = socket()
  await first.sendFrame()
  const hidden = vi.spyOn(document, 'hidden', 'get').mockReturnValue(true)
  fireEvent(document, new Event('visibilitychange'))
  expect(first.close).toHaveBeenCalledOnce()
  hidden.mockReturnValue(false)
  fireEvent(document, new Event('visibilitychange'))
  await act(async () => pending.resolve(Response.json(session)))
  expect(child).not.toHaveBeenCalled()
  await socket().sendFrame()
  expect(screen.getByText('Сотрудник')).toBeVisible()
})

it.each([{ role: 'user' }, { permissions: ['other'] }, { expiresAt: '2099-01-01' }, { idleExpiresAt: time(-1) }])(
  'не предоставляет доступ с недействующей сессией %o', async data => {
    const { socket, child, request, session } = setup()
    request.mockResolvedValueOnce(Response.json({ ...session, ...data }))
    await socket().sendFrame()
    expect(child).not.toHaveBeenCalled()
    expect(screen.getByRole('alert')).toBeVisible()
  },
)

it('учитывает продление после действия, но закрывает доступ в абсолютный срок', async () => {
  const { request, socket, session, access } = setup()
  session.idleExpiresAt = time(2000)
  session.expiresAt = time(5000)
  await socket().sendFrame()
  await tick(1000)
  request.mockResolvedValueOnce(Response.json({ ...session, idleExpiresAt: time(5000) }))
  await act(access().activity)
  expect(request).toHaveBeenLastCalledWith('/api/v1/session/activity', expect.objectContaining({ method: 'POST' }))
  expect(request.mock.calls[1]?.[1]?.body).toBeUndefined()
  await tick(3999)
  expect(screen.getByText('Сотрудник')).toBeVisible()
  await tick(1)
  expect(screen.queryByText('Сотрудник')).not.toBeInTheDocument()
})

it.each([401, 403, 503, 200])('отменяет действие при отказе или изменении прав, ответ %i', async status => {
  const { request, socket, session, access } = setup()
  await socket().sendFrame()
  request.mockResolvedValueOnce(Response.json({ ...session, permissions: [] }, { status }))
  await act(async () => { await expect(access().activity()).rejects.toThrow() })
  expect(access().signal.aborted).toBe(true)
  expect(request).toHaveBeenCalledTimes(2)
  expect(screen.getByRole('alert')).toBeVisible()
})

it('не разрешает действие по ответу, полученному уже после отзыва', async () => {
  const { request, socket, access, session, unmount } = setup()
  await socket().sendFrame()
  const pending = Promise.withResolvers<Response>()
  request.mockReturnValueOnce(pending.promise)
  const action = access().activity()
  await socket().sendFrame({ type: 'revoked' })
  pending.resolve(Response.json(session))
  await expect(action).rejects.toThrow()
  expect(screen.getByRole('alert')).toBeVisible()
  unmount()
  expect(socket().close).toHaveBeenCalledOnce()
})
