import { execFileSync, spawn } from 'node:child_process'
import { randomBytes, randomUUID } from 'node:crypto'
import { once } from 'node:events'
import { createServer } from 'node:net'
import { resolve } from 'node:path'
import { setTimeout as delay } from 'node:timers/promises'
import { createRequire } from 'node:module'
import { unlink } from 'node:fs/promises'

const root = resolve(import.meta.dirname, '../..')
const backend = resolve(root, 'backend')
const frontend = resolve(root, 'frontend')
const { build, preview } = createRequire(resolve(frontend, 'package.json'))('vite')

async function freePort() {
  const socket = createServer().listen(0, '127.0.0.1')
  await once(socket, 'listening')
  const { port } = socket.address()
  await new Promise(done => socket.close(done))
  return port
}

export default async function setup() {
  const project = 'e2e-' + randomUUID()
  const password = () => randomBytes(24).toString('hex')
  const env = {
    ...process.env, ADVENTURE_MODE: 'game-demo', TRIP_GATEWAY_KEY: '', SUPPLIER_URL: '', SUPPLIER_TOKEN: '',
    TWILIO_TEST_ACCOUNT_SID: '', TWILIO_TEST_AUTH_TOKEN: '',
    DB_NAME: 'adventure_e2e', DB_USER: 'player', DB_HOST: '127.0.0.1',
    DB_TLS: 'false', DB_PORT: '0', DB_PASSWORD: password(), MYSQL_ROOT_PASSWORD: password(),
  }
  function compose(...args) {
    return execFileSync('docker', ['compose', '-f', 'compose.yaml', '-p', project, ...args],
      { cwd: root, env, encoding: 'utf8', stdio: ['ignore', 'pipe', 'inherit'] })
  }

  const executable = resolve(backend, 'bin', project + (process.platform === 'win32' ? '.exe' : ''))
  execFileSync('go', ['build', '-o', executable, './cmd/server'], { cwd: backend, stdio: 'inherit' })
  let api, ui, composeStarted = false
  async function cleanup() {
    try {
      if (api?.pid && api.exitCode === null && api.signalCode === null) {
        const stopped = once(api, 'exit')
        api.kill()
        await stopped
      }
      await ui?.close()
      await unlink(executable)
    } finally {
      if (composeStarted) compose('down', '--volumes')
    }
  }
  try {
    await build({ root: frontend, mode: 'game-demo', logLevel: 'error' })
    console.log('Одноразовый проект Compose:', project)
    composeStarted = true
    compose('up', '-d', '--wait', '--wait-timeout', '180', 'db')
    compose('run', '--rm', 'migrate')
    const dbPort = compose('port', 'db', '3306').trim().split(':').at(-1)
    const port = await freePort()
    const target = 'http://127.0.0.1:' + port
    api = spawn(executable, [], {
      cwd: backend, stdio: 'inherit', env: { ...env, DB_PORT: dbPort, PORT: String(port) },
    })
    await once(api, 'spawn')
    for (let i = 0; i < 60; i++) {
      if (api.exitCode !== null) throw Error('Сервер завершился до старта проверок')
      const health = await fetch(target + '/health', { signal: AbortSignal.timeout(3000) }).catch(() => null)
      if (health?.ok) break
      if (i === 59) throw Error('API не готов к проверкам')
      await delay(250)
    }
    ui = await preview({ root: frontend, preview: {
      host: '127.0.0.1', port: await freePort(), strictPort: true,
      proxy: { '/api': { target, changeOrigin: false, ws: true }, '/health': target },
    } })
    process.env.E2E_URL = ui.resolvedUrls.local[0]
    return cleanup
  } catch (error) {
    await cleanup()
    throw error
  }
}
