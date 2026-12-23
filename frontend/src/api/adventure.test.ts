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

it.each(['Широта 57.6261, долгота 39.8845', '57,6261° с. ш, 39,8845° в. д',
  'Даты 31.02, 25.12', 'Даты 24.12, 25.12. Координаты 24.12, 25.12',
  'Координаты 24.12, 25.12 и 26.12', 'Место 57.6261, 24.12, 25.12 и 26.12'])(
  'не принимает координаты за список дат в подсказке %s', hint => {
    const item = { ...offer(1), priceRub: 0.01, hints: [hint] }
    expect(() => parseAdventure({ ...empty, offers: [item] })).toThrow()
  },
)

it.each(['Даты: 29.02, 1.03', 'Ярмарка 24.12, 25.12.', 'Дни ярмарки 24.12, 25.12 и 26.12',
  'Даты показа 24.12, 25.12, 26.12', 'Выезды 24.12, 25.12 и 26.12'])(
  'принимает календарные даты из каталога в подсказке %s', hint => {
    const page = { ...empty, offers: [{ ...offer(1), priceRub: 0.01, hints: [hint] }] }
    expect(parseAdventure(page)).toEqual(page)
  },
)
