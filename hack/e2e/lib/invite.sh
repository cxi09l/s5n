# shellcheck shell=bash
# Sourced by hack/e2e-box.sh at this point of the run; see its header.
# ---- the one public page: an invite link ------------------------------------
# jfa-go's admin page and its API sit behind the box's login like every app's. Its
# invite page does not: the person opening it has no box login, which is what the app
# is for. What the login exempts is exactly the invite flow -- the page, the static
# bundle it loads, the sign-up call and the form's language list -- and each rule is
# anchored, so /invites (the admin page for the invites) is a different path.
#
# assert_jfa_go <address> <ca-file|->.
# shellcheck disable=SC2034 # read by another file of the run (hack/e2e-box.sh sources them all)
assert_jfa_go() {
  local addr=$1 ca=$2
  local ca_args=(--cacert "$ca")
  [ "$ca" = - ] && ca_args=(-k)
  $K -n "$NS" get statefulset jfa-go >/dev/null 2>&1 || return 0
  local jar="$WORK/jfa-go-jar.txt"
  local hdrs="$WORK/jfa-go-headers.txt"
  local code location token box_pw invite_code css_path

  # (c) The admin page and its API are behind the edge: without a session the answer is
  # the portal's redirect, and with the portal's cookie alone the API still refuses.
  for path in /jfa-go/ /jfa-go/accounts /jfa-go/invites /jfa-go/users; do
    : >"$hdrs"
    code=$(curl -sS -o /dev/null -D "$hdrs" -w '%{http_code}' \
      --resolve "${DOMAIN}:443:${addr}" "${ca_args[@]}" "https://${DOMAIN}${path}" \
      2>"$WORK/jfa-go.err" || true)
    location=$(sed -n 's/^[Ll]ocation: *//p' "$hdrs" | tr -d '\r' | head -1)
    echo "  jfa-go: GET ${path} with no cookie: ${code} -> ${location%%\?*}"
    case "$code:$location" in
      302:*"/auth/"*) : ;;
      *) echo "${path} answered a request with no portal session (${code} ${location})"; fail=1 ;;
    esac
  done

  # A person signs in at the portal once, and the app's own sign-in is the Jellyfin
  # account it makes users with: the box's automation account answers.
  rm -f "$jar"
  portal_login "$jar" "$LOGIN" "$AUTHELIA_PASSWORD" "https://${DOMAIN}/jfa-go/" "$addr" "$ca"
  [ "$PORTAL_CODE" = 200 ] ||
    { echo "the portal refused the box's own account (${PORTAL_CODE})"; fail=1; }
  box_pw=$($K -n "$NS" get secret s5n-keys -o jsonpath='{.data.jellyfin-box-password}' 2>/dev/null | base64 -d || true)
  [ -n "$box_pw" ] ||
    { echo "the release Secret carries no jellyfin-box-password"; fail=1; }
  code=$(curl -sS -o "$WORK/jfa-go-token.json" -w '%{http_code}' -b "$jar" \
    --user "s5n:${box_pw}" \
    --resolve "${DOMAIN}:443:${addr}" "${ca_args[@]}" "https://${DOMAIN}/jfa-go/token/login" \
    2>"$WORK/jfa-go.err" || true)
  token=$(json_field "$WORK/jfa-go-token.json" token)
  echo "  jfa-go: /token/login as the automation account, with the portal session: ${code} (${token:+a token})"
  if [ "$code" != 200 ] || [ -z "$token" ]; then
    echo "jfa-go did not sign the release Secret's Jellyfin account in: ${code}"; fail=1
  fi
  code=$(curl -sS -o /dev/null -w '%{http_code}' -b "$jar" -H "Authorization: Bearer ${token}" \
    --resolve "${DOMAIN}:443:${addr}" "${ca_args[@]}" "https://${DOMAIN}/jfa-go/users" \
    2>"$WORK/jfa-go.err" || true)
  echo "  jfa-go: GET /jfa-go/users with the portal session and the app's token: ${code}"
  [ "$code" = 200 ] ||
    { echo "jfa-go's admin API refused the account its own sign-in made (${code})"; fail=1; }
  code=$(curl -sS -o /dev/null -w '%{http_code}' -b "$jar" \
    --resolve "${DOMAIN}:443:${addr}" "${ca_args[@]}" "https://${DOMAIN}/jfa-go/users" \
    2>"$WORK/jfa-go.err" || true)
  echo "  jfa-go: GET /jfa-go/users with the portal cookie only: ${code}"
  [ "$code" = 401 ] ||
    { echo "jfa-go's admin API answered a portal session with no token of the app (${code}): it trusts the edge's cookie"; fail=1; }

  # The admin page itself: the app answers its base without the slash and redirects the
  # slash back, so the box's route must not redirect as well (a loop with no way in).
  : >"$hdrs"
  code=$(curl -sS -o /dev/null -D "$hdrs" -w '%{http_code}' -b "$jar" \
    --resolve "${DOMAIN}:443:${addr}" "${ca_args[@]}" "https://${DOMAIN}/jfa-go/" \
    2>"$WORK/jfa-go.err" || true)
  location=$(sed -n 's/^[Ll]ocation: *//p' "$hdrs" | tr -d '\r' | head -1)
  echo "  jfa-go: GET /jfa-go/ with the portal session: ${code} -> ${location}"
  case "$code:$location" in
    301:/jfa-go) : ;;
    *) echo "the admin page's trailing slash did not redirect to /jfa-go (${code} ${location}): the route and the app disagree"; fail=1 ;;
  esac
  code=$(curl -sS -o "$WORK/jfa-go-admin.html" -w '%{http_code}' -b "$jar" \
    --resolve "${DOMAIN}:443:${addr}" "${ca_args[@]}" "https://${DOMAIN}/jfa-go" \
    2>"$WORK/jfa-go.err" || true)
  echo "  jfa-go: GET /jfa-go with the portal session: ${code}"
  [ "$code" = 200 ] ||
    { echo "jfa-go's admin page did not serve a signed-in browser (${code})"; fail=1; }
  grep -qi 'jfa-go' "$WORK/jfa-go-admin.html" ||
    { echo "the 200 at /jfa-go is not jfa-go's page"; fail=1; }

  # An invite, made the way the admin page makes one.
  code=$(curl -sS -o "$WORK/jfa-go-create.json" -w '%{http_code}' -b "$jar" \
    -H "Authorization: Bearer ${token}" -H 'Content-Type: application/json' \
    -d '{"label":"e2e","days":1}' \
    --resolve "${DOMAIN}:443:${addr}" "${ca_args[@]}" "https://${DOMAIN}/jfa-go/invites" \
    2>"$WORK/jfa-go.err" || true)
  echo "  jfa-go: POST /invites with the token: ${code}"
  [ "$code" = 200 ] || { echo "jfa-go did not create an invite (${code})"; fail=1; }
  code=$(curl -sS -o "$WORK/jfa-go-invites.json" -w '%{http_code}' -b "$jar" \
    -H "Authorization: Bearer ${token}" \
    --resolve "${DOMAIN}:443:${addr}" "${ca_args[@]}" "https://${DOMAIN}/jfa-go/invites" \
    2>"$WORK/jfa-go.err" || true)
  invite_code=$(python3 - "$WORK/jfa-go-invites.json" <<'PY'
import json, sys
try:
    doc = json.load(open(sys.argv[1], encoding="utf-8"))
except ValueError:
    doc = {}
# The app answers {"invites": [...]}; an older one may answer the list itself.
invites = doc.get("invites", []) if isinstance(doc, dict) else doc
print(next((i.get("code", "") for i in invites if i.get("label") == "e2e"), ""))
PY
)
  echo "  jfa-go: GET /invites with the token: ${code}, the e2e invite ${invite_code:-missing}"
  if [ "$code" != 200 ] || [ -z "$invite_code" ]; then
    echo "the invite made through the admin API is not in the app's list (${code})"; fail=1
  fi

  # (a) The invite link opens with no portal session at all.
  code=$(curl -sS -o "$WORK/jfa-go-invite.html" -w '%{http_code}' \
    --resolve "${DOMAIN}:443:${addr}" "${ca_args[@]}" "https://${DOMAIN}/jfa-go/invite/${invite_code}" \
    2>"$WORK/jfa-go.err" || true)
  echo "  invitee: GET /jfa-go/invite/${invite_code} with no cookie: ${code}"
  [ "$code" = 200 ] ||
    { echo "the invite link did not open without a portal session (${code})"; fail=1; }
  grep -q 'id="form-create"' "$WORK/jfa-go-invite.html" ||
    { echo "the invite link served something other than the sign-up form"; fail=1; }
  # The assets the page loads are exempt too, and none of them needs a session.
  css_path=$(python3 - "$WORK/jfa-go-invite.html" <<'PY'
import re, sys
html = open(sys.argv[1], encoding="utf-8", errors="replace").read()
m = re.search(r'href="(/jfa-go/css/[^"]+)"', html)
print(m.group(1) if m else "")
PY
)
  for asset in "$css_path" "/jfa-go/invite/js/form.js" "/jfa-go/lang/form"; do
    [ -n "$asset" ] || { echo "the invite page names no stylesheet"; fail=1; continue; }
    code=$(curl -sS -o /dev/null -w '%{http_code}' \
      --resolve "${DOMAIN}:443:${addr}" "${ca_args[@]}" "https://${DOMAIN}${asset}" \
      2>"$WORK/jfa-go.err" || true)
    echo "  invitee: GET ${asset} with no cookie: ${code}"
    [ "$code" = 200 ] ||
      { echo "an asset the invite page loads is not exempt (${asset}: ${code})"; fail=1; }
  done

  # (b) A code the app never issued is refused, by the page and by the sign-up call.
  code=$(curl -sS -o "$WORK/jfa-go-unknown.html" -w '%{http_code}' \
    --resolve "${DOMAIN}:443:${addr}" "${ca_args[@]}" "https://${DOMAIN}/jfa-go/invite/this-code-was-never-issued" \
    2>"$WORK/jfa-go.err" || true)
  echo "  invitee: GET /jfa-go/invite/this-code-was-never-issued: ${code}"
  [ "$code" = 404 ] ||
    { echo "an unknown invite code drew ${code}, want the app's 404"; fail=1; }
  code=$(curl -sS -o "$WORK/jfa-go-bogus.json" -w '%{http_code}' -X POST \
    -H 'Content-Type: application/json' \
    -d '{"username":"nobody","password":"nobodypassword","code":"this-code-was-never-issued"}' \
    --resolve "${DOMAIN}:443:${addr}" "${ca_args[@]}" "https://${DOMAIN}/jfa-go/user/invite" \
    2>"$WORK/jfa-go.err" || true)
  echo "  invitee: POST /jfa-go/user/invite with a code never issued: ${code}"
  [ "$code" = 401 ] ||
    { echo "the sign-up call made an account without an invite the app issued (${code})"; fail=1; }

  # (d) A forged Remote-User is nothing: the edge asks for a session, the invite page
  # still refuses an unknown code, and the admin API is not reached.
  for path in /jfa-go/ /jfa-go/users; do
    : >"$hdrs"
    code=$(curl -sS -o /dev/null -D "$hdrs" -w '%{http_code}' -H "Remote-User: ${LOGIN}" \
      --resolve "${DOMAIN}:443:${addr}" "${ca_args[@]}" "https://${DOMAIN}${path}" \
      2>"$WORK/jfa-go.err" || true)
    location=$(sed -n 's/^[Ll]ocation: *//p' "$hdrs" | tr -d '\r' | head -1)
    echo "  jfa-go: GET ${path} with a forged Remote-User alone: ${code} -> ${location%%\?*}"
    case "$code:$location" in
      302:*"/auth/"*) : ;;
      *) echo "a forged Remote-User got ${code} from ${path}, not the portal"; fail=1 ;;
    esac
  done
  code=$(curl -sS -o "$WORK/jfa-go-forged.json" -w '%{http_code}' -X POST \
    -H "Remote-User: ${LOGIN}" -H 'Content-Type: application/json' \
    -d '{"username":"nobody","password":"nobodypassword","code":"this-code-was-never-issued"}' \
    --resolve "${DOMAIN}:443:${addr}" "${ca_args[@]}" "https://${DOMAIN}/jfa-go/user/invite" \
    2>"$WORK/jfa-go.err" || true)
  echo "  invitee: POST /jfa-go/user/invite with a forged Remote-User and no code: ${code}"
  [ "$code" = 401 ] ||
    { echo "a forged Remote-User signed someone up (${code}): the route did not remove the header"; fail=1; }

  # An admin API path written under an exempt prefix, sent as a client wrote it: the
  # edge normalizes the path before the login answers, so /user/invite/../users is the
  # admin list, and it is refused where it lands.
  code=$(curl -sS -o "$WORK/jfa-go-traversal.json" -w '%{http_code}' --path-as-is \
    -H "Remote-User: ${LOGIN}" \
    --resolve "${DOMAIN}:443:${addr}" "${ca_args[@]}" "https://${DOMAIN}/jfa-go/user/invite/../users" \
    2>"$WORK/jfa-go.err" || true)
  echo "  jfa-go: GET /jfa-go/user/invite/../users with no session: ${code}"
  case "$code" in
    200) echo "the admin API answered on a path under an exempt prefix (${code})"; fail=1 ;;
  esac
  if grep -q '"Name"' "$WORK/jfa-go-traversal.json" 2>/dev/null; then
    echo "the admin account list answered under an exempt prefix"
    fail=1
  fi

  # The sign-up the page makes works, and the code it used is spent.
  code=$(curl -sS -o "$WORK/jfa-go-signup.json" -w '%{http_code}' -X POST \
    -H 'Content-Type: application/json' \
    -d "{\"username\":\"invitee\",\"password\":\"inviteepassword\",\"code\":\"${invite_code}\"}" \
    --resolve "${DOMAIN}:443:${addr}" "${ca_args[@]}" "https://${DOMAIN}/jfa-go/user/invite" \
    2>"$WORK/jfa-go.err" || true)
  echo "  invitee: POST /jfa-go/user/invite with the admin's code: ${code}"
  [ "$code" = 200 ] ||
    { echo "the invite the admin made did not create an account (${code}): $(cat "$WORK/jfa-go-signup.json" 2>/dev/null)"; fail=1; }
  code=$(curl -sS -o /dev/null -w '%{http_code}' -X POST \
    -H 'Content-Type: application/json' \
    -d "{\"username\":\"invitee2\",\"password\":\"inviteepassword\",\"code\":\"${invite_code}\"}" \
    --resolve "${DOMAIN}:443:${addr}" "${ca_args[@]}" "https://${DOMAIN}/jfa-go/user/invite" \
    2>"$WORK/jfa-go.err" || true)
  echo "  invitee: the same code a second time: ${code}"
  [ "$code" = 401 ] ||
    { echo "an invite code made a second account (${code})"; fail=1; }
}

