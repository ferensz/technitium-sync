import { CloudSyncOutlined } from '@antdv-next/icons'
import { defineNginxUIPlugin, registerPlugin } from '@nginxui/plugin-sdk'
import { setRegistry } from './api'
import { $gettext } from './gettext'
import SettingsPanel from './settings/SettingsPanel.vue'
import SyncPage from './status/SyncPage.vue'

export const PLUGIN_ID = 'io.github.ferensz.technitium-sync'

registerPlugin(
  PLUGIN_ID,
  defineNginxUIPlugin({
    // setup runs again after a disable/enable cycle, so it only registers.
    setup(registry) {
      setRegistry(registry)

      registry.registerRoute(
        {
          path: 'technitium-sync',
          name: 'Technitium Sync',
          component: SyncPage,
          meta: {
            name: () => $gettext('Technitium Sync'),
            icon: CloudSyncOutlined,
          },
        },
        { parent: 'DNS', order: 50 },
      )

      registry.registerSettingsPanel(SettingsPanel)
    },
    teardown() {
      setRegistry(null)
    },
  }),
)
