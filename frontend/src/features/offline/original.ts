import { readOriginal } from '@/api/original'
import { check } from './snapshot'

// Ранее сохраненные PDF начинаются с %PDF-. Метка TXT хранится внутри шифруемых данных.
const textTag = 0

export async function readOfflineOriginal(response: Response) {
  const { file, pdf } = await readOriginal(response)
  const data = await file.arrayBuffer()
  if (pdf) {
    const decode = new TextDecoder()
    check(decode.decode(data.slice(0, 5)) === '%PDF-' && decode.decode(data.slice(-1024)).trimEnd().endsWith('%%EOF'))
    return data
  }
  check(new TextDecoder('utf-8', { fatal: true }).decode(data).trim().length > 0)
  const tagged = new Uint8Array(data.byteLength + 1)
  tagged[0] = textTag
  tagged.set(new Uint8Array(data), 1)
  return tagged.buffer
}

export function originalText(data: ArrayBuffer) {
  const bytes = new Uint8Array(data)
  if (bytes[0] === textTag) return new TextDecoder().decode(bytes.subarray(1))
}
