import { ArrowRight, CloudOff, LoaderCircle, MailOpen, RefreshCw, RotateCcw, WifiOff } from 'lucide-react'
import { OfflineLink } from '@/features/offline/OfflineBoundary'
import { Button } from '@/components/ui/button'

const messages = {
  loading: {
    icon: LoaderCircle,
    title: 'Проверяем связь',
    description: 'Подключаемся к серверу приключений.',
    action: 'Подключаемся',
  },
  network: {
    icon: WifiOff,
    title: 'Поезд задерживается',
    description: 'Не удалось подключиться к серверу. Проверьте соединение и попробуйте еще раз.',
    action: 'Попробовать снова',
  },
  service: {
    icon: CloudOff,
    title: 'Поезд задерживается',
    description: 'Сервис временно недоступен. Попробуйте подключиться чуть позже.',
    action: 'Попробовать снова',
  },
  ready: {
    icon: MailOpen,
    title: 'Поездка с\u00a0сюрпризом',
    description: 'Откройте конверт и узнайте, куда едет поезд. В пути читайте истории и собирайте открытки за верные ответы.',
    action: 'Проверить связь',
  },
}

export type ConnectionState =
  | { status: 'loading' | 'ready' }
  | { status: 'error'; reason: 'service' | 'network' }

type ConnectionStatusProps = {
  state: ConnectionState
  onRetry: () => void
}

export function ConnectionStatus({ state, onRetry }: ConnectionStatusProps) {
  const failed = state.status === 'error'
  const { title, description, action, icon: Icon } = messages[failed ? state.reason : state.status]
  const pending = state.status === 'loading'
  const ready = state.status === 'ready'
  const ActionIcon = failed ? RotateCcw : RefreshCw

  return (
    <section className="connection flex-1 text-center">
      <div className="connection-intro flex flex-col items-center px-5">
        <div className="signal mb-[2svh] flex items-center gap-4 text-primary" aria-hidden="true">
          <Icon className={pending ? 'animate-spin' : undefined} size={40} />
        </div>
        <div role={failed ? 'alert' : 'status'} aria-atomic="true">
          <h1 className="text-balance font-bold tracking-[-0.025em]">{title}</h1>
          <p className="mx-auto mt-[min(2svh,1rem)] max-w-[31em] text-balance">{description}</p>
        </div>
        {ready && (
          <Button asChild className="mt-6 px-6 shadow-lg shadow-blue-950/25 sm:px-8">
            <a href="?search">Начать приключение <ArrowRight size={21} aria-hidden="true" /></a>
          </Button>
        )}
      </div>
      <div className={ready ? 'connection-footer flex flex-wrap items-center justify-center gap-x-3 bg-blue-950 px-2 sm:gap-x-6' : 'contents'}>
        <Button
          variant={ready ? 'ghost' : 'default'}
          size={ready ? 'sm' : 'default'}
          className={ready
            ? 'gap-2 px-0 text-blue-100 underline-offset-4 hover:bg-transparent hover:underline sm:text-sm'
            : 'connection-retry mt-6 justify-self-center px-5 text-base shadow-lg shadow-blue-950/25 sm:px-8 sm:text-lg'}
          aria-disabled={pending}
          onClick={pending ? undefined : onRetry}
        >
          <ActionIcon size={ready ? 16 : 21} aria-hidden="true" />{action}
        </Button>
        <OfflineLink />
      </div>
    </section>
  )
}
