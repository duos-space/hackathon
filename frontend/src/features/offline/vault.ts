import type { Original } from './snapshot'

export type Encrypted = { doc: Original; salt: Uint8Array<ArrayBuffer>; iv: Uint8Array<ArrayBuffer>; data: ArrayBuffer }

export function identity(doc: Original) {
  return JSON.stringify([doc.documentId, doc.version, doc.serviceId, doc.passengerId, doc.kind])
}

async function parameters(password: string, context: string, file: Omit<Encrypted, 'data'>) {
  const encode = new TextEncoder()
  const material = await crypto.subtle.importKey('raw', encode.encode(password), 'PBKDF2', false, ['deriveKey'])
  const key = await crypto.subtle.deriveKey(
    { name: 'PBKDF2', salt: file.salt, iterations: 600_000, hash: 'SHA-256' }, material,
    { name: 'AES-GCM', length: 256 }, false, ['encrypt', 'decrypt'],
  )
  const additionalData = encode.encode(JSON.stringify([context, identity(file.doc)]))
  return { key, algorithm: { name: 'AES-GCM', iv: file.iv, additionalData } }
}

export async function protect(doc: Original, bytes: ArrayBuffer, password: string, context: string): Promise<Encrypted> {
  const file = { doc, salt: crypto.getRandomValues(new Uint8Array(16)), iv: crypto.getRandomValues(new Uint8Array(12)) }
  const { key, algorithm } = await parameters(password, context, file)
  return { ...file, data: await crypto.subtle.encrypt(algorithm, key, bytes) }
}

export async function unlock(file: Encrypted, password: string, context: string) {
  const { key, algorithm } = await parameters(password, context, file)
  return crypto.subtle.decrypt(algorithm, key, file.data)
}
