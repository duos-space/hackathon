import { CircleCheck, LoaderCircle, RefreshCw, RotateCcw, WifiOff } from 'lucide-react'
import { Button } from '@/components/ui/button'

const messages = {
  loading: {
    icon: LoaderCircle,
    title: 'Проверяем связь',
    description: 'Подключаемся к серверу приключений.',
    action: 'Подключаемся',
  },
  error: {
    icon: WifiOff,
    title: 'Поезд задерживается',
    description: 'Не удалось подключиться к серверу. Проверьте соединение и попробуйте еще раз.',
    action: 'Попробовать снова',
  },
  ready: {
    icon: CircleCheck,
    title: 'Все готово к поездке',
    description: 'Связь с сервером установлена.',
    action: 'Проверить еще раз',
  },
}

export type ConnectionState = keyof typeof messages

type ConnectionStatusProps = {
  state: ConnectionState
  onRetry: () => void
}

export function ConnectionStatus({ state, onRetry }: ConnectionStatusProps) {
  const { title, description, action, icon: Icon } = messages[state]
  const pending = state === 'loading'
  const ActionIcon = state === 'error' ? RotateCcw : RefreshCw

  return (
    <section className="connection flex flex-1 flex-col items-center justify-center px-5 text-center">
      <div className="signal mb-[2svh] flex items-center gap-4 text-primary" aria-hidden="true">
        <Icon className={pending ? 'animate-spin' : undefined} size={40} />
      </div>
      <div role={state === 'error' ? 'alert' : 'status'} aria-atomic="true">
        <h1 className="text-balance font-[750] tracking-[-0.035em]">{title}</h1>
        <p className="mx-auto mt-[min(2svh,1rem)] max-w-[26em] text-balance">{description}</p>
      </div>
      <Button
        className="mt-[min(3.5svh,1.75rem)] px-5 text-base shadow-lg shadow-blue-950/25 sm:px-8 sm:text-lg"
        aria-disabled={pending}
        onClick={pending ? undefined : onRetry}
      >
        <ActionIcon size={21} aria-hidden="true" />
        {action}
      </Button>
    </section>
  )
}
