import type { CheckoutState, CheckoutView, Selection } from '@/api/checkout'
import type { Session } from '@/features/account/client'
import { ownerKey } from '@/features/offline/storage'
import type { PassengerChoice } from './Passengers'

type Owner = Pick<Session, 'accountId' | 'offlineBinding'>

function context(selection: Selection, state: CheckoutView) {
  if (!('route' in state) || !state.owner || !state.order || !state.options) return
  const { order, route, options } = state
  return JSON.stringify([
    selection.generation, selection.revision, selection.destination,
    order.tripId, order.orderId, order.quote.version,
    route.adults, route.children, options,
  ])
}

// Одноразовый черновик живет только в памяти текущей вкладки до первой сверки после возврата.
export function createCheckoutDraft() {
  type Draft = { owner: string; key: string; choices: PassengerChoice[] }
  let current: Draft | undefined
  let saved: Draft | undefined
  return {
    track(selection: Selection, state: CheckoutState, choices: PassengerChoice[]) {
      const key = context(selection, state)
      current = key && state.owner ? { owner: ownerKey(state.owner), key, choices } : undefined
      return () => { current = undefined }
    },
    save() { saved = current },
    confirmOwner(owner: Owner) {
      if (saved && saved.owner !== ownerKey(owner)) saved = undefined
    },
    take(selection: Selection, state: CheckoutView) {
      const previous = saved
      saved = undefined
      if (previous && state.owner && previous.owner === ownerKey(state.owner) &&
          previous.key === context(selection, state)) return previous.choices
    },
    clear() { saved = undefined },
  }
}

export type CheckoutDraft = ReturnType<typeof createCheckoutDraft>
