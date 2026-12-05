#!/usr/bin/env bash
# End-to-end test of the Technitium DNS Sync plugin, entirely in Docker:
# Technitium 15.6.2 and nginx-ui v3.0.9 (with nginx) run as containers, the
# packed plugin is installed into nginx-ui, and the script drives sites and
# settings through the nginx-ui API while checking the records in Technitium.
#
#   e2e/run.sh            run the test, tear the stack down afterwards
#   e2e/run.sh --keep     run the test and leave the stack up for a look at the UI
#   e2e/run.sh --up       only start the stack, install and configure the plugin
#   e2e/run.sh --screenshots  fill the stack with demo data and capture the
#                         marketplace screenshots into docs/screenshots
#   e2e/run.sh --down     remove the stack and its volumes
#
# KEEP=1 leaves the stack running in every mode.
#
# Needs: docker (with compose), curl, python3, and the package from `make pack`.
set -euo pipefail

cd "$(dirname "$0")"
COMPOSE=(docker compose -f compose.yml)
ID=io.github.ferensz.technitium-sync
TS=http://127.0.0.1:15380
NUI=http://127.0.0.1:19080
ZONE=example.test
SITE=e2e-shop

MODE=test
KEEP=${KEEP:-0}
case "${1:-}" in
  --keep) KEEP=1 ;;
  --up) MODE=up; KEEP=1 ;;
  --screenshots) MODE=screenshots ;;
  --down) "${COMPOSE[@]}" down -v --remove-orphans; exit 0 ;;
  "") ;;
  *) echo "usage: $0 [--keep|--up|--screenshots|--down]" >&2; exit 2 ;;
esac

if ! docker info >/dev/null 2>&1; then
  echo "Docker is not running. Start Docker Desktop and try again." >&2
  exit 1
fi

PKG=$(ls -t ../out/"$ID"-*.tar.gz 2>/dev/null | head -1 || true)
if [[ -z "$PKG" ]]; then
  echo "No package in out/. Run 'make pack' first." >&2
  exit 1
fi

if [[ ! -f .env ]]; then
  {
    echo "TECHNITIUM_ADMIN_PASSWORD=$(openssl rand -hex 16)"
    echo "NGINX_UI_ADMIN_PASSWORD=$(openssl rand -hex 16)"
  } >.env
fi
set -a
# shellcheck disable=SC1091
source .env
set +a

cleanup() {
  local code=$?
  if [[ $KEEP -eq 0 ]]; then
    "${COMPOSE[@]}" down -v --remove-orphans >/dev/null 2>&1 || true
  fi
  exit $code
}
trap cleanup EXIT

# ---------------------------------------------------------------- helpers

PASS=0
FAIL=0
step() { printf '\n\033[1m== %s\033[0m\n' "$*"; }
ok() { PASS=$((PASS + 1)); printf '  \033[32m✔\033[0m %s\n' "$*"; }
bad() { FAIL=$((FAIL + 1)); printf '  \033[31m✘\033[0m %s\n' "$*"; }
die() { printf '\033[31m%s\033[0m\n' "$*" >&2; exit 1; }

# json EXPR: evaluates a Python expression over the JSON on stdin (bound to d).
json() { python3 -c "import json,sys; d=json.load(sys.stdin); r=($1); print(json.dumps(r) if isinstance(r,(dict,list,bool)) else ('' if r is None else r))"; }

wait_http() {
  local url=$1 what=$2
  for _ in $(seq 1 90); do
    if curl -s -o /dev/null --max-time 3 "$url"; then return 0; fi
    sleep 2
  done
  die "$what did not come up at $url"
}

# eventually DESCRIPTION COMMAND...: retries COMMAND for up to 45 s.
eventually() {
  local desc=$1; shift
  for _ in $(seq 1 45); do
    if "$@" >/dev/null 2>&1; then ok "$desc"; return 0; fi
    sleep 1
  done
  bad "$desc"
  return 0
}

# Technitium API, form encoded, with the admin session.
ts() {
  local path=$1; shift
  curl -sS --max-time 20 -H "Authorization: Bearer $TS_SESSION" "$TS$path" "$@"
}

grant_zone() {
  local zone=$1 write=$2 resp
  resp=$(ts /api/zones/permissions/set --data-urlencode "zone=$zone" \
    --data-urlencode "userPermissions=$SYNC_USER|true|$write|$write")
  [[ "$(json 'd["status"]' <<<"$resp")" == ok ]] || die "could not grant permissions on $zone: $resp"
}

# nginx-ui API, authenticated as a cluster node with the generated node secret.
nui() {
  local method=$1 path=$2 body=${3:-}
  local args=(-sS --max-time 60 -X "$method" -H "X-Node-Secret: $NODE_SECRET" -H 'Content-Type: application/json')
  [[ -n "$body" ]] && args+=(--data "$body")
  curl "${args[@]}" "$NUI/api$path"
}

records() { ts /api/zones/records/get --data-urlencode "domain=$ZONE" --data-urlencode "zone=$ZONE" -d listZone=true; }

# has_record NAME TYPE VALUE [managed|unmanaged]
has_record() {
  records | python3 -c '
import json, sys
name, typ, value, who = sys.argv[1], sys.argv[2], sys.argv[3], sys.argv[4]
recs = json.load(sys.stdin)["response"]["records"]
for r in recs:
    if r["name"] == name and r["type"] == typ and r["rData"].get("ipAddress") == value:
        managed = "managed-by=nginx-ui-technitium-sync" in r.get("comments", "")
        sys.exit(0 if who == "any" or (who == "managed") == managed else 1)
sys.exit(1)' "$1" "$2" "$3" "${4:-managed}"
}

no_record() { ! has_record "$1" "$2" "$3" any; }

# managed_count: number of records carrying the plugin tag.
managed_count() {
  records | json 'len([r for r in d["response"]["records"] if "managed-by=nginx-ui-technitium-sync" in r.get("comments","")])'
}

resolves_to() {
  ts /api/dnsClient/resolve -d server=this-server --data-urlencode "domain=$1" -d type="$2" | grep -q "\"$3\""
}

status() { nui GET "/plugins/$ID/http/status"; }

# row_state NAME TYPE: the state of a row on the status page.
row_state() {
  status | json "next((r['state'] for r in d['result']['rows'] if r['name']=='$1' and r.get('type','')=='$2'), '')"
}
state_is() { [[ "$(row_state "$1" "$2")" == "$3" ]]; }

# row_field NAME TYPE FIELD: one field of a row on the status page.
row_field() {
  status | json "next((r.get('$3') for r in d['result']['rows'] if r['name']=='$1' and r.get('type','')=='$2'), None)"
}

# record_count NAME TYPE: how many records of that type the name has.
record_count() {
  records | json "len([r for r in d['response']['records'] if r['name']=='$1' and r['type']=='$2'])"
}

# save_site CONTENT [SITE]
save_site() {
  local content=$1 site=${2:-$SITE}
  nui POST "/sites/$site" "$(python3 -c 'import json,sys; print(json.dumps({"content": sys.argv[1], "overwrite": True}))' "$content")" >/dev/null
}

save_settings() {
  nui POST "/plugins/$ID/settings" "$(python3 -c '
import json, sys
s = json.loads(sys.argv[1])
print(json.dumps({"settings": s}))' "$1")"
}

settings_json() {
  python3 -c '
import json, sys
print(json.dumps({
  "technitium_url": "http://technitium:5380",
  "api_token": sys.argv[1],
  "tls_skip_verify": False,
  "zones": ["example.test"],
  "target_ipv4": sys.argv[2],
  "target_ipv6": sys.argv[3],
  "ttl": 60,
  "conflict_policy": sys.argv[5],
  "dry_run": sys.argv[4] == "1",
}))' "$API_TOKEN" "$1" "${2:-}" "${DRY_RUN:-0}" "${CONFLICT_POLICY:-skip}"
}

# ---------------------------------------------------------------- stack

step "Starting Technitium and nginx-ui ($(basename "$PKG"))"
"${COMPOSE[@]}" up -d --quiet-pull
wait_http "$TS/" "Technitium"
wait_http "$NUI/" "nginx-ui"

TS_SESSION=$(curl -sS "$TS/api/user/login" --data-urlencode user=admin --data-urlencode "pass=$TECHNITIUM_ADMIN_PASSWORD" | json 'd.get("token")')
[[ -n "$TS_SESSION" ]] || die "Technitium login failed"
ts /api/zones/create --data-urlencode "zone=$ZONE" -d type=Primary >/dev/null
SYNC_USER="nginx-ui-e2e"
if [[ "$(ts /api/admin/users/get --data-urlencode "user=$SYNC_USER" | json 'd["status"]')" != ok ]]; then
  resp=$(ts /api/admin/users/create --data-urlencode "user=$SYNC_USER" --data-urlencode "pass=$(openssl rand -hex 16)")
  [[ "$(json 'd["status"]' <<<"$resp")" == ok ]] || die "could not create the Technitium sync user: $resp"
fi
resp=$(ts /api/admin/permissions/set -d section=Zones --data-urlencode "userPermissions=$SYNC_USER|true|false|false")
[[ "$(json 'd["status"]' <<<"$resp")" == ok ]] || die "could not grant Zones view: $resp"
grant_zone "$ZONE" true
API_TOKEN=$(ts /api/admin/sessions/createToken --data-urlencode "user=$SYNC_USER" -d tokenName=nginx-ui-e2e | json 'd.get("response", {}).get("token")')
[[ -n "$API_TOKEN" ]] || die "could not create a Technitium API token"
ok "Technitium is up, zone $ZONE exists, scoped API token created"

NODE_SECRET=""
for _ in $(seq 1 30); do
  NODE_SECRET=$("${COMPOSE[@]}" exec -T nginx-ui awk -F' *= *' '/^\[/{sec=$0} sec=="[node]" && $1=="Secret"{print $2}' /etc/nginx-ui/app.ini 2>/dev/null | tr -d '\r' || true)
  [[ -n "$NODE_SECRET" ]] && break
  sleep 2
done
[[ -n "$NODE_SECRET" ]] || die "nginx-ui did not write a node secret"

step "Installing the plugin into nginx-ui"
resp=$(curl -sS --max-time 120 -H "X-Node-Secret: $NODE_SECRET" -F "file=@$PKG" --form-string enable=false "$NUI/api/plugins")
echo "$resp" | grep -q "\"$ID\"" || die "install failed: $resp"
echo "  enable: $(nui POST "/plugins/$ID/enable" '{"approve_permissions":true}' | head -c 300)"
eventually "plugin is installed and enabled" sh -c "curl -sS -H 'X-Node-Secret: $NODE_SECRET' $NUI/api/plugins | grep -q '$ID'"
eventually "plugin http capability answers" sh -c "curl -sfS -H 'X-Node-Secret: $NODE_SECRET' $NUI/api/plugins/$ID/http/status >/dev/null"
eventually "webapp bundle is served" sh -c "curl -sfS $NUI/plugins/$ID/webapp/main.js | grep -q 'registerPlugin('"

step "Saving the plugin settings"
resp=$(save_settings "$(settings_json 10.10.0.1)")
if echo "$resp" | grep -q '"target_ipv4"'; then ok "settings saved"; else bad "settings not saved: $resp"; fi
if echo "$resp" | grep -q "$API_TOKEN"; then bad "the API token came back to the client"; else ok "the API token is redacted in the response"; fi

if [[ $MODE == screenshots ]]; then
  # shellcheck source=e2e/screenshots.sh
  source ./screenshots.sh
  exit 0
fi

if [[ $MODE == up ]]; then
  save_site $'server {\n    listen 80;\n    server_name www.example.test api.example.test;\n    return 200 "ok";\n}\n'
  nui POST "/sites/$SITE/enable" >/dev/null
  cat <<EOF

Stack is up:
  nginx-ui    $NUI   (admin / $NGINX_UI_ADMIN_PASSWORD)
  Technitium  $TS   (admin / $TECHNITIUM_ADMIN_PASSWORD)
  The plugin is installed and configured; site $SITE is enabled.
  Open DNS › Technitium Sync in nginx-ui. Remove everything with: e2e/run.sh --down
EOF
  exit 0
fi

# ---------------------------------------------------------------- scenarios

step "A new enabled site gets A records"
save_site $'server {\n    listen 80;\n    server_name www.example.test api.example.test;\n    return 200 "ok";\n}\n'
nui POST "/sites/$SITE/enable" >/dev/null
eventually "www.example.test A 10.10.0.1 (managed)" has_record www.example.test A 10.10.0.1
eventually "api.example.test A 10.10.0.1 (managed)" has_record api.example.test A 10.10.0.1
eventually "www.example.test resolves to 10.10.0.1" resolves_to www.example.test A 10.10.0.1
owner_id=$(nui POST "/plugins/$ID/http/sync" | json '(d["result"].get("settings") or {}).get("owner_id", "")')
if [[ "$owner_id" == nginx-ui-?* ]]; then ok "a blank owner ID uses the installation default"; else bad "expected a generated owner ID, got '$owner_id'"; fi

step "Editing server_name moves the records"
save_site $'server {\n    listen 80;\n    server_name www.example.test shop.example.test outside.invalid;\n    return 200 "ok";\n}\n'
eventually "shop.example.test added" has_record shop.example.test A 10.10.0.1
eventually "api.example.test removed" no_record api.example.test A 10.10.0.1
eventually "outside.invalid shows as not managed" state_is outside.invalid "" out_of_scope

step "Changing the target address updates the records"
save_settings "$(settings_json 10.10.0.2)" >/dev/null
eventually "www.example.test A now 10.10.0.2" has_record www.example.test A 10.10.0.2
eventually "old address 10.10.0.1 is gone" no_record www.example.test A 10.10.0.1

step "Setting an IPv6 target adds AAAA records"
save_settings "$(settings_json 10.10.0.2 2001:db8::10)" >/dev/null
eventually "www.example.test AAAA 2001:db8::10" has_record www.example.test AAAA 2001:db8::10
eventually "shop.example.test AAAA 2001:db8::10" has_record shop.example.test AAAA 2001:db8::10
save_settings "$(settings_json 10.10.0.2)" >/dev/null
eventually "clearing IPv6 removes the AAAA records" no_record www.example.test AAAA 2001:db8::10

step "An existing unmanaged record is a conflict"
ts /api/zones/records/add --data-urlencode domain=manual.example.test --data-urlencode "zone=$ZONE" -d type=A -d ipAddress=192.0.2.50 -d ttl=300 >/dev/null
save_site $'server {\n    listen 80;\n    server_name www.example.test shop.example.test manual.example.test;\n    return 200 "ok";\n}\n'
eventually "manual.example.test is reported as conflict" state_is manual.example.test A conflict
if has_record manual.example.test A 192.0.2.50 unmanaged; then ok "the unmanaged record is left alone"; else bad "the unmanaged record was changed"; fi

resp=$(nui POST "/plugins/$ID/http/records/ignore" '{"name":"manual.example.test","type":"A"}')
if [[ "$(row_state manual.example.test A)" == ignored ]]; then ok "Ignore marks it ignored"; else bad "Ignore did not work: $resp"; fi
nui DELETE "/plugins/$ID/http/records/ignore?name=manual.example.test&type=A" >/dev/null
if [[ "$(row_state manual.example.test A)" == conflict ]]; then ok "Stop ignoring brings the conflict back"; else bad "Stop ignoring did not work"; fi

nui POST "/plugins/$ID/http/records/takeover" '{"name":"manual.example.test","type":"A"}' >/dev/null
eventually "Take over replaces it with a managed record" has_record manual.example.test A 10.10.0.2
if no_record manual.example.test A 192.0.2.50; then ok "the old unmanaged record is gone"; else bad "the old record is still there"; fi

step "A takeover in dry-run is kept, and a same-address record is adopted in place"
ts /api/zones/records/add --data-urlencode domain=same.example.test --data-urlencode "zone=$ZONE" -d type=A -d ipAddress=10.10.0.2 -d ttl=300 >/dev/null
ts /api/zones/records/add --data-urlencode domain=other.example.test --data-urlencode "zone=$ZONE" -d type=A -d ipAddress=192.0.2.60 -d ttl=300 >/dev/null
DRY_RUN=1 save_settings "$(DRY_RUN=1 settings_json 10.10.0.2)" >/dev/null
save_site $'server {\n    listen 80;\n    server_name www.example.test shop.example.test manual.example.test same.example.test other.example.test;\n    return 200 "ok";\n}\n'
eventually "same.example.test (same address, unmanaged) is a conflict" state_is same.example.test A conflict
eventually "other.example.test is a conflict" state_is other.example.test A conflict
msg=$(row_field same.example.test A message)
if [[ "$msg" == *"same address"* ]]; then ok "the conflict says the address already matches"; else bad "conflict message: $msg"; fi

nui POST "/plugins/$ID/http/records/takeover" '{"name":"same.example.test","type":"A"}' >/dev/null
nui POST "/plugins/$ID/http/records/takeover" '{"name":"other.example.test","type":"A"}' >/dev/null
if state_is same.example.test A pending; then ok "the first takeover stays pending after a second one"; else bad "same.example.test is $(row_state same.example.test A)"; fi
nui POST "/plugins/$ID/http/sync" >/dev/null
if state_is same.example.test A pending && state_is other.example.test A pending; then ok "both takeovers survive a dry-run sync"; else bad "after sync: same=$(row_state same.example.test A) other=$(row_state other.example.test A)"; fi
if [[ "$(row_field same.example.test A takeover_requested)" == true ]]; then ok "the row is marked as a requested takeover"; else bad "takeover_requested is not set"; fi
if has_record same.example.test A 10.10.0.2 unmanaged && has_record other.example.test A 192.0.2.60 unmanaged; then ok "dry-run wrote nothing"; else bad "dry-run changed records"; fi

nui DELETE "/plugins/$ID/http/records/takeover?name=other.example.test&type=A" >/dev/null
if state_is other.example.test A conflict; then ok "Cancel takeover brings the conflict back"; else bad "after cancel: $(row_state other.example.test A)"; fi

save_settings "$(settings_json 10.10.0.2)" >/dev/null
eventually "leaving dry-run adopts same.example.test (now managed)" has_record same.example.test A 10.10.0.2 managed
if [[ "$(record_count same.example.test A)" == 1 ]]; then ok "same.example.test still has exactly one A record"; else bad "same.example.test has $(record_count same.example.test A) A records"; fi
if has_record other.example.test A 192.0.2.60 unmanaged; then ok "the cancelled takeover left other.example.test alone"; else bad "other.example.test was changed"; fi
nui POST "/plugins/$ID/http/sync" >/dev/null
if state_is same.example.test A in_sync; then ok "the adopted record is in sync"; else bad "same.example.test is $(row_state same.example.test A)"; fi
nui POST "/plugins/$ID/http/records/ignore" '{"name":"other.example.test","type":"A"}' >/dev/null

step "Preview and sync from the status API"
pending=$(nui POST "/plugins/$ID/http/preview" | json 'len(d["result"]["changes"])')
if [[ "$pending" == 0 ]]; then ok "preview shows nothing left to do"; else bad "preview still has $pending changes"; fi

step "Dual-stack takeover replaces a CNAME in one sync"
resp=$(ts /api/zones/records/add --data-urlencode domain=alias.example.test --data-urlencode "zone=$ZONE" \
  -d type=CNAME -d cname=external.example.net -d ttl=300)
[[ "$(json 'd["status"]' <<<"$resp")" == ok ]] || die "could not create the CNAME: $resp"
save_site 'server { listen 80; server_name alias.example.test; return 200 "ok"; }'
eventually "alias.example.test is a conflict" state_is alias.example.test A conflict
save_settings "$(CONFLICT_POLICY=takeover settings_json 10.10.0.2 2001:db8::10)" >/dev/null
eventually "CNAME takeover creates both addresses in the same run" \
  state_is alias.example.test AAAA taken_over
if has_record alias.example.test A 10.10.0.2 && has_record alias.example.test AAAA 2001:db8::10; then
  ok "both replacement records are managed"
else
  bad "a replacement record is missing"
fi

step "Disabling and deleting the site removes its records"
nui POST "/sites/$SITE/disable" >/dev/null
for _ in $(seq 1 45); do
  [[ "$(managed_count)" == 0 ]] && break
  sleep 1
done
if [[ "$(managed_count)" == 0 ]]; then ok "disabling removed every managed record"; else bad "$(managed_count) managed records left after disable"; fi
nui DELETE "/sites/$SITE" >/dev/null
sleep 3
resp=$(nui POST "/plugins/$ID/http/sync")
if [[ "$(managed_count)" == 0 ]]; then ok "nothing reappears after delete and a full sync"; else bad "records reappeared after delete"; fi

step "Result"
printf '%d passed, %d failed\n' "$PASS" "$FAIL"
if [[ $KEEP -eq 1 ]]; then
  echo "Stack left running: nginx-ui $NUI (admin / $NGINX_UI_ADMIN_PASSWORD), Technitium $TS. Remove with: e2e/run.sh --down"
fi
[[ $FAIL -eq 0 ]]
