import { expect, it } from 'vitest'
import { originalText, readOfflineOriginal } from './original'

function response(type: string, body: string | Uint8Array<ArrayBuffer>) {
  return new Response(body, { headers: { 'Content-Type': type } })
}

it('сохраняет текст симулятора с переносами и разметкой как текст', async () => {
  const text = 'ДЕМО\r\nКвитанция <билет>\n'
  const bytes = await readOfflineOriginal(response('text/plain; charset=utf-8', text))
  expect(originalText(bytes)).toBe(text)
  expect([...new Uint8Array(bytes).subarray(1)]).toEqual([...new TextEncoder().encode(text)])
})

it('оставляет формат ранее сохраненных PDF без изменений', async () => {
  const pdf = '%PDF-1.7\n%%EOF\n'
  const bytes = await readOfflineOriginal(response('application/pdf', pdf))
  expect(originalText(bytes)).toBeUndefined()
  expect([...new Uint8Array(bytes)]).toEqual([...new TextEncoder().encode(pdf)])
})

it.each([
  ['text/plain', '  '], ['text/plain', new Uint8Array([0xd0])],
  ['text/plain; charset=utf-16', 'ДЕМО'], ['text/html', '<b>билет</b>'],
  ['application/pdf', '%PDF-1.7'], ['application/pdf', 'текст\n%%EOF'],
] as const)('отклоняет поврежденный или неподдерживаемый оригинал %s', async (type, data) => {
  await expect(readOfflineOriginal(response(type, data))).rejects.toThrow()
})
