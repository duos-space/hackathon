// Сохраняем байты оригинала. Имя поставщика может раскрыть направление.
export async function readOriginal(response: Response) {
  const type = response.headers.get('Content-Type')?.trim().toLowerCase() ?? ''
  const pdf = type.split(';', 1)[0]?.trim() === 'application/pdf'
  if (!pdf && !/^text\/plain(?:;\s*charset=utf-8)?$/.test(type)) throw new Error()
  const file = await response.blob()
  if (!file.size) throw new Error()
  return { file, pdf, filename: pdf ? 'document.pdf' : 'document.txt' }
}
