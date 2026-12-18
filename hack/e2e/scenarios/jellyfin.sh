# shellcheck shell=bash
# Sourced by hack/e2e-box.sh at this point of the run; see its header.
# ---- scenario: jellyfin ------------------------------------------------------
# A box whose one media server is Jellyfin, not Plex. Seerr talks to exactly one server,
# so this release's request page is the Jellyfin-mode one: its owner is the person's own
# Jellyfin account -- which the Job signs in itself, because the password is in the
# release Secret -- and the libraries the release made on the server are the ones it can
# be asked for. What this asserts is the whole chain: the Job's setup, and the person
# signing in to Seerr afterwards and seeing those libraries.
# shellcheck disable=SC2034 # read by another file of the run (hack/e2e-box.sh sources them all)
jellyfin_box() {
  UNIT_ARGS=(--unit-dir "$WORK/units")

  # Nothing here resolves on this machine, so root decides on a self-signed certificate:
  # the anchor it writes into the namespace is what the curls below trust. --yes answers
  # the install's one question, so no terminal is needed.
  log "box bootstrap: the platform layer, then a Jellyfin-only seedbox"
  if bootstrap "$WORK/bootstrap1.txt"; then
    cat "$WORK/bootstrap1.txt"
  else
    cat "$WORK/bootstrap1.txt"; fail=1; return 0
  fi
  has_receipt "$WORK/bootstrap1.txt" ||
    { echo "the install printed no wiring receipt row"; fail=1; }
  apps_ready jellyfin "after the install"

  # Bazarr refreshes this box's one media server after a subtitle download: its
  # Jellyfin section is the release's URL, the box's single s5n API key, and the two
  # libraries that hold the pair's own media. Read through the app's API on a tunnel,
  # which is the same view its UI has, without needing the edge login.
  if port_forward bazarr-0 6767; then
    bazarr_key=$($K -n "$NS" get secret s5n-keys -o jsonpath='{.data.bazarr-apikey}' | base64 -d || true)
    curl -sS --max-time 30 -H "X-API-KEY: ${bazarr_key}" \
      "http://127.0.0.1:${PF_PORT}/bazarr/api/system/settings" -o "$WORK/bazarr-settings.json" 2>/dev/null || true
    port_forward_stop
  else
    fail=1
  fi
  python3 - "$WORK/bazarr-settings.json" <<'PY' || fail=1
import json, sys
try:
    doc = json.load(open(sys.argv[1], encoding="utf-8"))
except Exception as exc:
    sys.exit(f"Bazarr's settings could not be read: {exc}")
jf = doc.get("jellyfin") or {}
general = doc.get("general") or {}
problems = []
if general.get("use_jellyfin") is not True:
    problems.append("general.use_jellyfin is off")
if not str(jf.get("url") or "").startswith("http://jellyfin:"):
    problems.append(f"jellyfin.url is {jf.get('url')!r}, want the in-release Service")
if not jf.get("apikey"):
    problems.append("jellyfin.apikey is empty")
if jf.get("movie_library") != ["Movies"]:
    problems.append(f"jellyfin.movie_library is {jf.get('movie_library')!r}, want the release's Movies library")
if jf.get("series_library") != ["TV"]:
    problems.append(f"jellyfin.series_library is {jf.get('series_library')!r}, want the release's TV library")
for key in ("movie_library_ids", "series_library_ids"):
    if not jf.get(key):
        problems.append(f"jellyfin.{key} is empty, so a refresh names no library")
for key in ("update_movie_library", "update_series_library"):
    if jf.get(key) is not True:
        problems.append(f"jellyfin.{key} is off, so a subtitle download refreshes nothing")
if problems:
    print("; ".join(problems))
    sys.exit(1)
PY

  # The Job's entry for Seerr names the server this release runs, and the address people
  # reach it at: Seerr stores it and builds its own links from it.
  $K -n "$NS" get configmap s5n-wiring -o jsonpath='{.data.wiring\.json}' >"$WORK/wiring.json" ||
    { echo "the release published no wiring config"; fail=1; return 0; }
  python3 - "$WORK/wiring.json" "${JELLYFIN_HOST}" <<'PY' || fail=1
import json, sys
entries = json.load(open(sys.argv[1], encoding="utf-8"))["seerrs"]
seerr = next((e for e in entries if e.get("name") == "seerr"), {})
problems = []
if [e.get("name") for e in entries] != ["seerr"]:
    problems.append(f"the Job was given {[e.get('name') for e in entries]} for Seerr, want the one instance")
if seerr.get("mediaServer") != "jellyfin":
    problems.append(f"the Job's Seerr entry is a {seerr.get('mediaServer')!r} one")
if seerr.get("mediaServerUrl") != f"https://{sys.argv[2]}":
    problems.append(f"it names {seerr.get('mediaServerUrl')!r} as the server's address, want https://{sys.argv[2]}")
if problems:
    print("; ".join(problems))
    sys.exit(1)
PY

  # The Job's own rows: the sign-in that made the person's account the owner, the
  # libraries it switched on, the server's address, and the initialize.
  for row in seerr/ready seerr/login seerr/libraries seerr/media-server seerr/initialize; do
    result=$(status_field "[s['result'] for s in d['steps'] if s['name']=='${row}'][0]" 2>/dev/null || true)
    echo "  receipt: ${row} ${result:-missing}"
    [ "$result" = ok ] || { echo "the receipt's ${row} is ${result:-missing}, want ok"; fail=1; }
  done
  # A Plex-mode row would mean the Job treated this box as the other server's.
  if plex_row=$(status_field "[s['result'] for s in d['steps'] if s['name']=='seerr/plex'][0]" 2>/dev/null); then
    echo "a Jellyfin-only box printed a Plex-mode Seerr row (${plex_row})"
    fail=1
  fi

  # ---- the person signs in to Seerr -----------------------------------------
  jf_user_pw=$($K -n "$NS" get secret s5n-keys -o jsonpath='{.data.jellyfin-user-password}' | base64 -d || true)
  [ -n "$jf_user_pw" ] || { echo "the release Secret has no jellyfin-user-password"; fail=1; return 0; }
  anchor=$($K -n "$NS" get configmap s5n-host-ca -o jsonpath='{.data.ca\.crt}' 2>/dev/null || true)
  [ -n "$anchor" ] || { echo "a self-signed box wrote no s5n-host-ca for this namespace"; fail=1; return 0; }
  printf '%s' "$anchor" >"$WORK/anchor.pem"
  gw_addr=$($K -n s5n-gateway get gateway s5n -o jsonpath='{.status.addresses[0].value}') ||
    { echo "the Gateway has no address to ask Seerr at"; fail=1; return 0; }

  # Seerr's public settings say what this instance is: set up, against Jellyfin.
  curl -sS --max-time 30 -o "$WORK/seerr-public.json" \
    --resolve "${SEERR_HOST}:443:${gw_addr}" --cacert "$WORK/anchor.pem" \
    "https://${SEERR_HOST}/api/v1/settings/public" 2>/dev/null || true
  python3 - "$WORK/seerr-public.json" <<'PY' || fail=1
import json, sys
try:
    public = json.load(open(sys.argv[1], encoding="utf-8"))
except Exception as exc:
    sys.exit(f"Seerr's public settings could not be read: {exc}")
problems = []
if public.get("initialized") is not True:
    problems.append("the instance is not initialized")
# MediaServerType: JELLYFIN is 2 (server/constants/server.ts at v3.5.2).
if public.get("mediaServerType") != 2:
    problems.append(f"mediaServerType is {public.get('mediaServerType')!r}, want 2 (Jellyfin)")
if problems:
    print("; ".join(problems))
    sys.exit(1)
PY

  # The account box showed the person, on Seerr's own host, through the login the app's
  # form makes: username and password, and the session it answers with.
  python3 - "$LOGIN" "$jf_user_pw" >"$WORK/seerr-login.json" <<'PY'
import json, sys
print(json.dumps({"username": sys.argv[1], "password": sys.argv[2], "email": sys.argv[1]}))
PY
  login_code=$(curl -sS --max-time 30 -o "$WORK/seerr-login-out.json" -c "$WORK/seerr-cookies" \
    -w '%{http_code}' \
    --resolve "${SEERR_HOST}:443:${gw_addr}" --cacert "$WORK/anchor.pem" \
    -H 'Content-Type: application/json' --data-binary @"$WORK/seerr-login.json" \
    "https://${SEERR_HOST}/api/v1/auth/jellyfin" 2>/dev/null || true)
  echo "  POST https://${SEERR_HOST}/api/v1/auth/jellyfin as ${LOGIN}: ${login_code}"
  [ "$login_code" = 200 ] ||
    { echo "the person cannot sign in to Seerr with their own Jellyfin account: ${login_code}"; fail=1; }
  # Seerr's first user is its owner: the account that signed in is user 1.
  python3 - "$WORK/seerr-login-out.json" <<'PY' || fail=1
import json, sys
try:
    user = json.load(open(sys.argv[1], encoding="utf-8"))
except Exception as exc:
    sys.exit(f"the sign-in answered no user: {exc}")
if user.get("id") != 1:
    sys.exit(f"the account that signed in is user {user.get('id')!r}, want 1 (Seerr's owner)")
PY

  # And it sees the libraries the release made, switched on.
  libs_code=$(curl -sS --max-time 30 -o "$WORK/seerr-libs.json" -b "$WORK/seerr-cookies" \
    -w '%{http_code}' \
    --resolve "${SEERR_HOST}:443:${gw_addr}" --cacert "$WORK/anchor.pem" \
    "https://${SEERR_HOST}/api/v1/settings/jellyfin" 2>/dev/null || true)
  echo "  GET https://${SEERR_HOST}/api/v1/settings/jellyfin as ${LOGIN}: ${libs_code}"
  [ "$libs_code" = 200 ] ||
    { echo "the owner cannot read Seerr's media-server settings: ${libs_code}"; fail=1; }
  python3 - "$WORK/seerr-libs.json" "${JELLYFIN_HOST}" <<'PY' || fail=1
import json, sys
try:
    row = json.load(open(sys.argv[1], encoding="utf-8"))
except Exception as exc:
    sys.exit(f"Seerr's media-server settings could not be read: {exc}")
enabled = sorted(lib["name"] for lib in row.get("libraries") or [] if lib.get("enabled"))
problems = []
if enabled != ["Movies", "TV"]:
    problems.append(f"the libraries Seerr can be asked for are {enabled}, want the release's Movies and TV")
if row.get("externalHostname") != f"https://{sys.argv[2]}":
    problems.append(f"Seerr's external hostname is {row.get('externalHostname')!r}, want https://{sys.argv[2]}")
if problems:
    print("; ".join(problems))
    sys.exit(1)
PY

  # The page itself: a bundle that did not load is a request page nobody can use.
  seerr_ui=$(curl -sS -L -o "$WORK/seerr.html" -w '%{http_code}' --max-time 30 \
    --resolve "${SEERR_HOST}:443:${gw_addr}" --cacert "$WORK/anchor.pem" \
    "https://${SEERR_HOST}/" 2>/dev/null || true)
  echo "  GET https://${SEERR_HOST}/: ${seerr_ui}"
  if [ "$seerr_ui" != 200 ] || ! grep -qi '<!doctype html' "$WORK/seerr.html"; then
    echo "Seerr's host did not serve its UI: ${seerr_ui}"; fail=1
  fi

  # ---- a renamed host: the one it stopped serving is removed ---------------
  # The Seerr instance moves to requests.<domain>: its listener, Certificate and login rule
  # follow it, and the pair for the old name is removed rather than left answering forever.
  # Nothing redirects from the old name -- it is simply not served.
  log "box apply: Seerr moves to requests.${DOMAIN}"
  python3 - "$WORK/grant.yaml" <<'PY' || { echo "could not rename the Seerr host in the grant"; fail=1; }
import sys, yaml
path = sys.argv[1]
grant = yaml.safe_load(open(path, encoding="utf-8"))
# The instance list is the grant's to write as a whole: configure leaves the chart's default in
# place, so the rename states the list it wants. Whether the instance runs is the values' key.
seerr = grant.setdefault("apps", {}).setdefault("seerr", {})
seerr["instances"] = [{"suffix": "", "host": "requests"}]
open(path, "w", encoding="utf-8").write(yaml.safe_dump(grant, sort_keys=False))
PY
  [ "$fail" = 0 ] || return 0
  if apply "$WORK/apply-host.txt"; then
    cat "$WORK/apply-host.txt"
  else
    cat "$WORK/apply-host.txt"; fail=1; return 0
  fi
  # The row names what went, and Seerr's own setting is the person's to change.
  grep -qE '^✓ hosts +removed +seerr\.' "$WORK/apply-host.txt" ||
    { echo "box did not say it removed the old host:"; grep -iE "host|certificate" "$WORK/apply-host.txt" | head -5; fail=1; }
  grep -qF "Seerr's Application URL" "$WORK/apply-host.txt" ||
    { echo "box did not say Seerr's Application URL is the person's to update"; fail=1; }

  old_flat=$(printf '%s' "${SEERR_HOST}" | tr '.' '-')
  new_flat=$(printf 'requests.%s' "${DOMAIN}" | tr '.' '-')
  box_flat=$(printf '%s' "${DOMAIN}" | tr '.' '-')
  listeners=$($K -n s5n-gateway get gateway s5n -o jsonpath='{range .spec.listeners[*]}{.name}{"\n"}{end}')
  certs=$($K -n s5n-gateway get certificate -o jsonpath='{range .items[*]}{.metadata.name}{"\n"}{end}')
  for want in "http-${new_flat}" "https-${new_flat}" "https-${box_flat}"; do
    grep -qx -- "$want" <<<"$listeners" ||
      { echo "the Gateway has no listener ${want} after the rename:"; printf '%s\n' "$listeners"; fail=1; }
  done
  for gone in "http-${old_flat}" "https-${old_flat}"; do
    if grep -qx -- "$gone" <<<"$listeners"; then
      echo "the Gateway still has the listener ${gone} for a name box no longer serves"
      fail=1
    fi
  done
  grep -qx -- "s5n-tls-${new_flat}" <<<"$certs" ||
    { echo "requests.${DOMAIN} has no Certificate after the rename:"; printf '%s\n' "$certs"; fail=1; }
  if grep -qx -- "s5n-tls-${old_flat}" <<<"$certs"; then
    echo "the Certificate for ${SEERR_HOST} outlived the name box stopped serving"
    fail=1
  fi

  # The new name serves Seerr; the old one is not there, on 443 or as a redirect on 80.
  moved_code=$(curl -sS -L -o "$WORK/seerr-moved.html" -w '%{http_code}' --max-time 30 \
    --resolve "requests.${DOMAIN}:443:${gw_addr}" --cacert "$WORK/anchor.pem" \
    "https://requests.${DOMAIN}/" 2>/dev/null || true)
  echo "  GET https://requests.${DOMAIN}/: ${moved_code}"
  [ "$moved_code" = 200 ] || { echo "the new name does not serve Seerr: ${moved_code}"; fail=1; }
  old_code=$(curl -sS -o /dev/null -w '%{http_code}' --max-time 20 \
    --resolve "${SEERR_HOST}:443:${gw_addr}" --cacert "$WORK/anchor.pem" \
    "https://${SEERR_HOST}/" 2>/dev/null || true)
  echo "  GET https://${SEERR_HOST}/ (the old name): ${old_code:-no answer}"
  [ "$old_code" != 200 ] || { echo "the old name still serves Seerr after the rename"; fail=1; }
  old_80=$(curl -sS -o /dev/null -w '%{http_code}' --max-time 20 \
    --resolve "${SEERR_HOST}:80:${gw_addr}" "http://${SEERR_HOST}/" 2>/dev/null || true)
  echo "  GET http://${SEERR_HOST}/ (the old name, port 80): ${old_80:-no answer}"
  case "$old_80" in
    301|302|308) echo "port 80 still redirects the old name, so box wrote a redirect for a name it dropped"; fail=1 ;;
  esac

}

