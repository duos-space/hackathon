import { expect, it } from 'vitest'
import { empty, offer } from '@/test/adventure'
import { parseAdventure } from './adventure'

it.each([0, 0.01, 2.55, 5998.99, 5999])('принимает цену группы %s руб.', priceRub => {
  const page = { ...empty, offers: [{ ...offer(1), priceRub }] }
  expect(parseAdventure(page)).toEqual(page)
})

it.each([-1, 1.005, NaN, Infinity, Number.MAX_SAFE_INTEGER, '5999'])('отклоняет неверную цену %s', priceRub => {
  expect(() => parseAdventure({ ...empty, offers: [{ ...offer(1), priceRub }] })).toThrow()
})
