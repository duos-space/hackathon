// @vitest-environment node
import { once } from 'node:events'
import { createServer } from 'node:http'
import { text } from 'node:stream/consumers'
import { createServer as createVite } from 'vite'
import { expect, it } from 'vitest'
import search from '../../docs/api/fixtures/search.json'

it('передает поиск и перезапуск через Vite с исходными Host, Origin и сессией', async ({ onTestFinished }) => {
  const backend = createServer(async (req, res) => {
    const { host, origin, cookie } = req.headers
    if (req.method === 'GET' && req.url === '/api/v1/adventure') {
      res.setHeader('Set-Cookie', 'adventure_session=test; HttpOnly; Path=/api/v1')
      res.setHeader('X-Adventure-Generation', 'a'.repeat(43))
      res.end()
      return
    }
    if (origin !== `http://${host}`) {
      res.writeHead(422).end()
      return
    }
    res.end(JSON.stringify({
      host, origin, cookie, generation: req.headers['x-adventure-generation'], method: req.method, path: req.url, body: await text(req),
    }))
  })
  backend.listen(0, '127.0.0.1')
  await once(backend, 'listening')
  onTestFinished(() => backend[Symbol.asyncDispose]())
  const address = backend.address()
  if (!address || typeof address === 'string') throw new Error('Нет адреса тестового API')
  const target = `http://127.0.0.1:${address.port}`

  const vite = await createVite({
    server: { host: '127.0.0.1', port: 0, hmr: false, watch: null },
    optimizeDeps: { noDiscovery: true },
    plugins: [{
      name: 'test-api-address',
      config({ server }) {
        // Подменяем только адрес назначения в настройках из vite.config.ts.
        const proxy = server?.proxy
        if (!proxy?.['/api']) throw new Error('Нет прокси /api')
        if (typeof proxy['/api'] === 'string') proxy['/api'] = target
        else proxy['/api'].target = target
      },
    }],
  })
  onTestFinished(() => vite.close())
  await vite.listen()
  const url = vite.resolvedUrls?.local[0]
  if (!url) throw new Error('Нет адреса Vite')
  const { host, origin } = new URL(url)
  const endpoint = '/api/v1/adventure'
  const first = await fetch(origin + endpoint)
  const cookie = first.headers.get('Set-Cookie')?.split(';')[0]
  const generation = first.headers.get('X-Adventure-Generation')
  if (!cookie || !generation) throw new Error('Прокси не вернул cookie или метку сессии')
  for (const [method, action, data] of [
    ['POST', 'restart', { revision: 0 }],
    ['PUT', 'search', search],
    ['POST', 'restart', { revision: 1 }],
  ] as const) {
    const path = endpoint + '/' + action
    const body = JSON.stringify(data)
    const response = await fetch(origin + path, {
      method,
      headers: { origin, cookie, 'X-Adventure-Generation': generation, 'Content-Type': 'application/json', 'Sec-Fetch-Site': 'same-origin' },
      body,
    })
    expect(response.status).toBe(200)
    expect(await response.json()).toEqual({ host, origin, cookie, generation, method, path, body })
  }
})
