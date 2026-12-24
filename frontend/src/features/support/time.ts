import { isText } from '@/api/adventure'

const clock = new Intl.DateTimeFormat('ru-RU', {
  day: 'numeric', month: 'short', hour: '2-digit', minute: '2-digit', second: '2-digit', timeZone: 'Europe/Moscow',
})

export function validTime(value: unknown): value is string {
  return isText(value) && /T.*(Z|[+-]\d\d:\d\d)$/.test(value) && Number.isFinite(Date.parse(value))
}

export function formatTime(value: string) {
  return clock.format(new Date(value))
}
