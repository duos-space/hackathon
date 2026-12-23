// @vitest-environment node
import { once } from 'node:events'
import { createServer } from 'node:http'
import { text } from 'node:stream/consumers'
import { createServer as createVite } from 'vite'
import { expect, it } from 'vitest'

it('передает перезапуск через Vite с исходными Host, Origin и сессией', async ({ onTestFinished }) => {
  const backend = createServer(async (req, res) => {
    const { host, origin, cookie } = req.headers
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
  const path = '/api/v1/adventure/restart'
  const cookie = 'adventure_session=test'
  const generation = 'a'.repeat(43)
  const body = JSON.stringify({ revision: 0 })
  const response = await fetch(origin + path, {
    method: 'POST',
    headers: { origin, cookie, 'X-Adventure-Generation': generation, 'Content-Type': 'application/json', 'Sec-Fetch-Site': 'same-origin' },
    body,
  })
  expect(response.status).toBe(200)
  expect(await response.json()).toEqual({ host, origin, cookie, generation, method: 'POST', path, body })
})
