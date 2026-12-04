// Merges the fragment the Vite preset writes (dist/manifest.webapp.json) into
// the plugin.json one directory up, keeping its key order and formatting.
import { readFileSync, writeFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'

const pluginPath = fileURLToPath(new URL('../../plugin.json', import.meta.url))
const fragmentPath = fileURLToPath(new URL('../dist/manifest.webapp.json', import.meta.url))

const plugin = JSON.parse(readFileSync(pluginPath, 'utf8'))
const fragment = JSON.parse(readFileSync(fragmentPath, 'utf8'))

const webapp = { bundle_path: fragment.bundle_path, style_path: fragment.style_path, shared: fragment.shared }
if (fragment.chunks)
  webapp.chunks = fragment.chunks

const out = {}
let placed = false
for (const [key, value] of Object.entries(plugin)) {
  if (key === 'webapp') {
    out.webapp = webapp
    placed = true
    continue
  }
  out[key] = value
  // A new webapp section goes right after the server section.
  if (key === 'server' && !('webapp' in plugin)) {
    out.webapp = webapp
    placed = true
  }
}
if (!placed)
  out.webapp = webapp

writeFileSync(pluginPath, `${JSON.stringify(out, null, 2)}\n`)
console.log(`plugin.json webapp.shared = ${JSON.stringify(webapp.shared)}`)
