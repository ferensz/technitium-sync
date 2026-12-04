# Sourced by `run.sh --screenshots` once the stack is up and the plugin is
# installed: fills Technitium and nginx-ui with demo data and captures the
# marketplace screenshots (docs/screenshots, listed under "screenshots" in
# plugin.json) with Playwright in Docker, in the light and the dark theme.
# Uses the helpers and variables of run.sh.

# Managed zones, plus example.net that the settings list but leave unpicked.
DEMO_ZONES=(example.com home.arpa example.net)

# site NAME SERVER_NAMES: saves and enables a site.
site() {
  save_site "$(printf 'server {\n    listen 80;\n    server_name %s;\n    return 200 "ok";\n}\n' "$2")" "$1"
  nui POST "/sites/$1/enable" >/dev/null
}

# demo_settings DRY_RUN: the plugin settings of the demo, dry run 0 or 1.
demo_settings() {
  python3 -c '
import json, sys
print(json.dumps({
  "technitium_url": "http://technitium:5380",
  "api_token": sys.argv[1],
  "tls_skip_verify": False,
  "zones": ["example.com", "home.arpa"],
  "target_ipv4": "192.168.1.10",
  "target_ipv6": "2001:db8::10",
  "ttl": 300,
  "conflict_policy": "skip",
  "owner_id": "nginx-ui",
  "dry_run": sys.argv[2] == "1",
}))' "$API_TOKEN" "$1"
}

# zone_record ZONE NAME TYPE FIELD: one field of a record, e.g. comments.
zone_record() {
  ts /api/zones/records/get --data-urlencode "domain=$1" --data-urlencode "zone=$1" -d listZone=true |
    json "next((r.get('$4') for r in d['response']['records'] if r['name']=='$2' and r['type']=='$3'), None)"
}

preview_is() { [[ "$(nui POST "/plugins/$ID/http/preview" | json 'len(d["result"]["changes"])')" == "$1" ]]; }

# shoot SHOT...: runs the Playwright container on the stack's network.

shoot() {
  [[ $FAIL -eq 0 ]] || die "the demo data is not as expected, no screenshots taken"
  mkdir -p ../docs/screenshots
  "${COMPOSE[@]}" --profile screenshots run --rm screenshots "$@" || die "capturing $* failed"
}

step "Demo data"
ts /api/zones/delete --data-urlencode "zone=$ZONE" >/dev/null
for z in "${DEMO_ZONES[@]}"; do
  ts /api/zones/create --data-urlencode "zone=$z" -d type=Primary >/dev/null
  grant_zone "$z" true
done
# A zone the plugin cannot write to, shown as not selectable in the settings.
# (Secondary and Stub zones would need a reachable primary server.)
ts /api/zones/create --data-urlencode zone=catalog.example -d type=Catalog >/dev/null
grant_zone catalog.example false
# Records created by hand: one becomes a conflict, the other is ignored.
ts /api/zones/records/add --data-urlencode domain=git.example.com --data-urlencode zone=example.com \
  -d type=A -d ipAddress=192.0.2.40 -d ttl=3600 >/dev/null
ts /api/zones/records/add --data-urlencode domain=status.example.com --data-urlencode zone=example.com \
  -d type=A -d ipAddress=192.0.2.41 -d ttl=3600 >/dev/null

save_settings "$(demo_settings 0)" >/dev/null
site shop "shop.example.com www.example.com"
site cloud "cloud.example.com"
site git "git.example.com"
site status "status.example.com"
site grafana "grafana.home.arpa"
site media "media.home.arpa"
site blog "blog.example.org"
eventually "git.example.com A is a conflict" state_is git.example.com A conflict
for t in A AAAA; do
  nui POST "/plugins/$ID/http/records/ignore" "{\"name\":\"status.example.com\",\"type\":\"$t\"}" >/dev/null
done
# Two full syncs: the first creates what the event syncs left, the second
# finds every record in sync.
nui POST "/plugins/$ID/http/sync" >/dev/null
nui POST "/plugins/$ID/http/sync" >/dev/null
eventually "shop.example.com A is in sync" state_is shop.example.com A in_sync
# A site added last, so the page shows what the newest sync created.
site wiki "wiki.example.com"
eventually "wiki.example.com A was created" state_is wiki.example.com A created
ok "demo data in place"

step "Screenshots: status page, conflict, settings"
shoot status conflict settings

step "Dry-run changes for the preview"
save_settings "$(demo_settings 1)" >/dev/null
site vault "vault.example.com"
nui POST "/sites/media/disable" >/dev/null
# Drift: a managed record changed in Technitium goes back to the target.
comments=$(zone_record home.arpa grafana.home.arpa A comments)
ts /api/zones/records/update --data-urlencode domain=grafana.home.arpa --data-urlencode zone=home.arpa \
  -d type=A -d ipAddress=192.168.1.10 -d newIpAddress=192.168.1.99 -d ttl=300 \
  --data-urlencode "comments=$comments" >/dev/null
# Add vault A and AAAA, update grafana A, delete media A and AAAA.
eventually "the preview lists 5 changes" preview_is 5

step "Screenshot: preview"
shoot preview

ls -l ../docs/screenshots
