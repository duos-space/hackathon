import { expect, it } from 'vitest'
import { empty, offer } from '@/test/adventure'
import { parseAdventure } from './adventure'

it.each([0.01, 2.55, 5998.99, 5999, 35184372088832.02, 70368744177663.99,
  '70368744177664.00', '90071992547409.90', '90071992547409.91'])('принимает цену группы %s руб.', priceRub => {
  const page = { ...empty, offers: [{ ...offer(1), priceRub }] }
  expect(parseAdventure(page)).toEqual(page)
})

it.each([-1, 0, 0.001, 1.005, NaN, Infinity, Number.MAX_SAFE_INTEGER, 2 ** 46, '5999',
  '70368744177663.99', '90071992547409.92', '90071992547409.9', '90071992547409x90'])('отклоняет неверную цену %s', priceRub => {
  expect(() => parseAdventure({ ...empty, offers: [{ ...offer(1), priceRub }] })).toThrow()
})

it.each([{ city: 'скрыто' }, { hints: ['55.12, 38.45'] }, { hints: ['Владимир'] }])(
  'отклоняет раскрывающие направление поля %j при дробной цене', fields => {
    const item = { ...offer(1), priceRub: 1.01, ...fields }
    expect(() => parseAdventure({ ...empty, offers: [item] })).toThrow()
  },
)
