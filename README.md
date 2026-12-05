# Technitium DNS Sync

An [nginx-ui](https://github.com/0xJacky/nginx-ui) plugin that keeps a
[Technitium DNS Server](https://technitium.com/dns/) in step with your sites.
When a site is added, changed, enabled, disabled or deleted, the plugin creates,
updates or removes DNS records for its `server_name` values. The records point
at the target IP address you configure, and only in the zones you choose.

* **A records** point at a target IPv4 address. If you also set an IPv6 address, the plugin adds **AAAA** records.
* Only **enabled** sites (and sites in maintenance mode) get records. Disabling or deleting a site removes its records.
* `www.example.com`, wildcard `*.example.com` and `.example.com` (which means
  `example.com` plus `*.example.com`) are supported. Regex names, `_`,
  `localhost`, IP addresses and names outside the managed zones are skipped.
* The plugin only touches records it created. It tags them in the Technitium record comment
  (`managed-by=nginx-ui-technitium-sync; owner=<owner id>; site=<site>`).
  Records you created by hand are left alone unless you tell the plugin to take them over.
* A **status page** under **DNS › Technitium Sync** shows every record, what
  the next sync would change, and any conflicts or errors. From there you can sync now,
  take over a conflicting record, or ignore a name.
* A **settings panel** under **System › Plugins › Technitium DNS Sync**
  tests the connection and lets you pick zones from a list it loads from Technitium.

Requires nginx-ui **3.0.9 or newer**. Tested against Technitium DNS Server **v15**.
The client also sends the token in form data for older Technitium versions.

## Screenshots

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/screenshots/1-status-dark.png">
  <img alt="Every record of your enabled sites, with its zone, target and state" src="docs/screenshots/1-status.png">
</picture>

*Every record of your enabled sites, with its zone, target and state*

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/screenshots/2-conflict-dark.png">
  <img alt="Take over or ignore a record the plugin did not create" src="docs/screenshots/2-conflict.png">
</picture>

*Take over or ignore a record the plugin did not create*

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/screenshots/3-preview-dark.png">
  <img alt="Preview what the next sync would add, update or delete" src="docs/screenshots/3-preview.png">
</picture>

*Preview what the next sync would add, update or delete*

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/screenshots/4-settings-dark.png">
  <img alt="Test the connection and pick the managed zones from Technitium" src="docs/screenshots/4-settings.png">
</picture>

*Test the connection and pick the managed zones from Technitium*

## Supported platforms

| OS | Architectures |
|---|---|
| Linux | amd64, arm64 (including the official `uozi/nginx-ui` Docker image) |
| macOS | arm64 (Apple silicon) |

The plugin is a single static Go binary with a browser bundle.

## How syncing works

The plugin never stores records itself. Every sync is a full comparison:

1. It lists the sites (`sites.read`), keeps the enabled ones, reads each
   configuration file (`nginx.config.read`) and extracts every `server_name`.
2. Each name is mapped to the closest Technitium zone visible to the token. Names whose closest zone is
   not one of your managed zones are shown as *Not managed* and get no record.
3. It reads the A, AAAA and CNAME records of the managed zones and compares:
   * a missing record is **added**;
   * a managed record with the wrong address is **updated**;
   * a managed record no enabled site needs any more is **deleted**;
   * a record the plugin did not create is a **conflict**. Depending on the
     conflict policy and your per-record choices, it is left alone (the default) or replaced.

Syncs run:
* 2 seconds after nginx-ui reports `site.saved`, `site.enabled`, `site.disabled` or `nginx.reloaded`. Bursts of events are merged into one sync.
* when the settings change, and when the plugin starts;
* every 5 minutes. This catches what nginx-ui sends no event for: site deletes and
  renames, edits made in the raw config editor, and changes made while the plugin was stopped;
* when you click **Sync now**.

The plugin cleans up its records in zones you remove from the settings. Cleanup
retries if the zone is temporarily inaccessible or a deletion fails.
If a site's configuration cannot be read or parsed, its existing records are
**kept** rather than deleted.

## Installation

### From the marketplace

In nginx-ui open **Plugins › Marketplace › Sources** and add this catalog:

```
https://ferensz.github.io/technitium-sync/v1/index.json
```

**Technitium DNS Sync** then shows up in the marketplace as a `community` plugin
(community plugins must be allowed, which is the default). Installs and updates come
from there.

### From a package file

1. Download the signed `io.github.ferensz.technitium-sync-<version>.tar.gz` from the
   [GitHub releases](https://github.com/ferensz/technitium-sync/releases) (or build it, see below).
2. In nginx-ui go to **System › Plugins** and upload the package, or run:
   ```sh
   nginx-ui plugin install io.github.ferensz.technitium-sync-0.1.0.tar.gz --enable --approve-permissions
   ```
   Unsigned packages need `DeveloperMode = true` in the `[plugin]` section of
   `app.ini`. Signed packages need the publisher key under **Preferences › Plugins ›
   Trusted Publishers** with community plugins allowed. The release packages are signed
   under this publisher key:
   ```
   RWQY1+yZB0FURi9mvFGhEQ6K1hvBs9tKw3wKewnUOpMkDnQ27mtQT+nB
   ```
3. Open the plugin's **Settings** and fill in the form (see below).

### Technitium API token

Create a dedicated user and give it the least privileges that work:

1. In Technitium, open **Administration › Users** and add a user, for example `nginx-ui-sync`.
2. Under **Administration › Permissions › Zones**, give that user (or a group) **View**
   so it can list zones. In each managed zone's permissions, grant **View**, **Modify**
   and **Delete**. Keep those permissions until cleanup has finished if you remove a zone.
3. Log in as that user and create a token under **Administration › Sessions ›
   Create Token**, or create it as an admin for that user.

Records can only be written to **Primary** and **Forwarder** zones. The settings
panel marks other zones and does not let you select them.

## Settings

| Setting | Default | Notes |
|---|---|---|
| Technitium URL | — | Base URL of the web console, e.g. `http://dns.lan:5380` |
| API token | — | Stored as a secret. Enter a new token when changing the URL or TLS verification. |
| Accept a self-signed certificate | off | Skips TLS verification for the console URL |
| Managed zones | — | The zones the plugin may write to |
| Target IPv4 address | — | A records point here |
| Target IPv6 address | empty | Optional; adds AAAA records |
| TTL | 300 | Seconds |
| When a record already exists | leave it | Or *replace it*. Per-record choices on the status page override this. |
| Owner ID | generated per installation | Written into the comment of each managed record. Leave blank to use the generated ID, which is reused after restarts and upgrades. |
| Dry run | off | Plan and show the changes, write nothing. Recommended for the first sync. |

Upgrades keep any saved owner ID, including `nginx-ui`. If an older installation
relied on the implicit `nginx-ui` default without saving it, its existing records
may appear as conflicts under the new ID. Use **Take over** to adopt the records
that belong to the installation.

## Status page

**DNS › Technitium Sync** shows:

* the last sync, counters by state, the target addresses, and whether each managed zone exists and can be written;
* a table of every record with its zone, site, target address, current value and state;
* **Preview**, which lists what the next sync would add, update or delete without writing anything,
  and **Sync now**. Starting a fresh sync from the preview rechecks current sites, settings and DNS;
* for a **conflict**: **Take over** replaces the existing record, even when the
  global policy is *leave it*. If the existing record already points at the target address,
  it is adopted in place (the plugin adds its ownership tag, with no delete and re-add).
  The request is kept until it has been applied, so in dry-run the row stays *pending*
  and **Cancel takeover** withdraws it. **Ignore** makes the plugin leave that name alone for good.
  For an **ignored** name, **Stop ignoring** undoes it.

New conflicts and errors also raise an nginx-ui notification, once per problem.

## Limitations

* nginx-ui sends no event when a site is deleted or renamed, or when a file is saved
  in the raw config editor. Those changes are picked up by the 5-minute sync.
  Deleting an enabled site is not possible in nginx-ui; the disable that has to come first does
  trigger an immediate sync.
* `server_name` values inside `include`d files are not read.
* Disabled or expiring CNAMEs must be replaced manually in Technitium.
* In an nginx-ui cluster, use one plugin instance per set of managed DNS names.
  Run it on a node with the full site inventory for those names. Multiple
  instances can write disjoint sets of names in the same zone, with a different
  owner ID on each. Sharing an owner ID lets a node delete records for sites it
  cannot see.
* Deleting an A or AAAA record in Technitium also deletes a PTR record that points at that name.

## Development

Requirements: Go 1.27+, Node 24+, the `nginx-ui` CLI (`brew install 0xjacky/tools/nginx-ui`)
for lint, conformance and packing, and Docker for the end-to-end test.

```sh
make test          # go vet + go test -race, vue-tsc
make build web     # binaries for linux/amd64, linux/arm64, darwin/arm64 + browser bundle
make lint          # nginx-ui plugin lint on the staged package
make conformance   # nginx-ui plugin conformance against this platform's binary
make pack          # out/io.github.ferensz.technitium-sync-<version>.tar.gz (KEY=signing.key to sign)
```

### Releases

CI (`.github/workflows/ci.yml`) runs the tests, lint/pack and the end-to-end test on every
push to `main` and every pull request. Pushing a tag `vX.Y.Z` that matches the `version` in
`plugin.json` runs `.github/workflows/release.yml`, which packs a **signed** package and
publishes it with a SHA-256 checksum as a GitHub release.

One-time setup: create the keys outside the repository, commit the public certificate and
store the signing key as a repository secret (the primary key stays offline):

```sh
nginx-ui plugin key init --id io.github.ferensz.technitium-sync --out ~/keys/technitium-sync
cp ~/keys/technitium-sync/plugin.signer ~/keys/technitium-sync/plugin.signer.minisig .
gh secret set PLUGIN_SIGNING_KEY < ~/keys/technitium-sync/signing.key
```

Commits follow [Conventional Commits](https://www.conventionalcommits.org/) (`feat:`, `fix:`,
`feat!:`, `chore:`…), enforced by a commit-msg hook (`make hooks`, once per clone) and by the
`commits` CI job. Versioning and `CHANGELOG.md` are handled by
[cocogitto](https://docs.cocogitto.io/) (`cog.toml`):

```sh
make changelog            # preview the next changelog section
make release              # cog bump --auto; or BUMP=--minor / --patch / --major
git push origin main vX.Y.Z
```

`make release` runs the tests, sets the version in `plugin.json`, `webapp/package.json` and
`webapp/package-lock.json`, prepends the new section to `CHANGELOG.md`, commits
`chore(version): vX.Y.Z` and tags `vX.Y.Z`. The release workflow uses that changelog section as
the GitHub release notes, which the marketplace catalog shows as the version's notes. While the
plugin is 0.x, prefer an explicit `BUMP=--minor` over `--auto` for breaking changes.

After publishing, the release workflow rebuilds the marketplace catalog
(`scripts/catalog.py` → `v1/index.json` on GitHub Pages, `.github/workflows/catalog.yml`)
from all GitHub releases. To rebuild it by hand, e.g. after editing release notes, run
`gh workflow run catalog.yml`.

### End-to-end test and dev stack

Everything runs in Docker (`e2e/compose.yml`); nothing else is installed on the host:
* `technitium/dns-server:15.6.2`, API on <http://127.0.0.1:15380>, DNS on 127.0.0.1:15353/udp;
* `uozi/nginx-ui:v3.0.9`, which includes nginx, on <http://127.0.0.1:19080>, with developer mode
  and uploads on.

```sh
make e2e       # pack, start the stack, install the plugin, run the scenarios, tear down
make dev-up    # pack, start the stack, install and configure the plugin, leave it running
make dev-down  # remove the stack and its volumes
make screenshots KEY=~/keys/technitium-sync/signing.key  # marketplace screenshots, see below
```

The scenarios cover:
* a new site getting records, and editing `server_name`;
* changing the IPv4 target and setting and clearing IPv6;
* a conflict, Ignore, Stop ignoring and Take over;
* the preview;
* disabling and deleting the site.

The generated admin passwords are kept in `e2e/.env`, which is git-ignored.

### Marketplace screenshots

`make screenshots` fills the same stack with demo sites, zones and records
(`e2e/screenshots.sh`). It then captures the status page, a conflict, the preview and the
settings panel in the light and the dark theme. Playwright runs in its own container
(`e2e/screenshots.mjs`), and the images go to `docs/screenshots/`. Pass `KEY=` so the package is
signed: the stack trusts the publisher key, and an unsigned package shows an "Unsigned" badge in
the settings screenshot. `KEEP=1 e2e/run.sh --screenshots` leaves the stack running afterwards.

The images are listed under `screenshots` in `plugin.json`. The marketplace reads them from the
repository at the tag of each release, so commit new screenshots before tagging. They show up
with the next release.

Project layout:

```
cmd/technitium-sync    plugin process: SDK wiring, events, cron method, http capability
internal/technitium    Technitium HTTP API client
internal/servernames   server_name extraction (gonginx) and normalisation
internal/config        settings parsing and validation
internal/reconcile     desired state, pure planner, syncer (apply, KV state, notifications)
internal/httpapi       JSON API used by the browser bundle
webapp/                Vue 3 + antdv-next bundle: status page and settings panel
e2e/                   Docker stack and end-to-end test
```

## License

AGPL-3.0, the license of the nginx-ui plugin SDKs this plugin is built on. See [LICENSE](LICENSE).

---

Not affiliated with or endorsed by Technitium. Technitium is a trademark of its respective owner.
