# shellcheck shell=bash
# Sourced by hack/e2e-box.sh at this point of the run; see its header.
# ---- the OIDC provider ------------------------------------------------------
# An app that signs in through the login dials https://<host>/auth, which resolves
# nowhere inside a cluster and is signed by the box's certificate: three things must
# hold at once -- the pod's alias, the trust root it verifies with, and a
# NetworkPolicy that lets it reach the proxy.
#
# Ready is proof of those three only for FileBrowser, whose discovery runs at start
# and is fatal (pkg/settings/config.go:562-571 at v2.1.0-stable). qui discovers on
# demand (internal/api/handlers/oidc.go:87-113 at v1.36.1) and autobrr retries in the
# background for about four minutes (internal/auth/oidc.go at v1.90.0), so for them
# the sign-in is what proves the client's configuration. The client secret is one
# Secret in this namespace and the login keeps only its digest; both are asserted.
assert_oidc() { # assert_oidc <domain> <app> <environment prefix>
  local domain=$1 app=$2 prefix=$3
  local secret_name proxy_ip alias_ip alias_host issuer client redirect ssl_dir disc
  local grant_ip cm_digest stored_digest plaintext policy provider has_hmac anchor eg_port
  local config
  # Ready proves nothing about the issuer for these clients, so the objects are read.
  $K -n "$NS" wait --for=condition=Ready "pod/${app}-0" --timeout=300s ||
    { echo "${app}-0 never became Ready"; fail=1; }
  case "$app" in
    filebrowser)
      # FileBrowser Quantum's config is a file the chart writes, which holds the client
      # id and issuer; its one secret has no file spelling, so it comes from the
      # Secret through the environment, as box wrote it.
      config=$($K -n "$NS" get configmap "${app}-config" -o jsonpath='{.data.config\.yaml}' 2>/dev/null || true)
      echo "  ${app} config: $(printf '%s' "$config" | grep -c '') lines"
      local want
      for want in 'oidc:' 'enabled: true' "clientId: \"${NS}-${app}\"" \
                  "issuerUrl: \"https://${domain}/auth\"" 'trustProxyHeaders: true' \
                  'password:' 'enabled: false'; do
        grep -qF -- "$want" <<<"$config" ||
          { echo "${app}'s config.yaml has no ${want}"; fail=1; }
      done
      grep -qF 'noauth: true' <<<"$config" &&
        { echo "${app}'s config.yaml carries noauth beside the provider"; fail=1; }
      grep -qi 'clientSecret' <<<"$config" &&
        { echo "${app}'s config.yaml carries the client secret: a ConfigMap is not a Secret"; fail=1; }
      secret_name=$($K -n "$NS" get statefulset "$app" -o jsonpath='{.spec.template.spec.containers[0].env[?(@.name=="FILEBROWSER_OIDC_CLIENT_SECRET")].valueFrom.secretKeyRef.name}' 2>/dev/null || true)
      local secret_key
      secret_key=$($K -n "$NS" get statefulset "$app" -o jsonpath='{.spec.template.spec.containers[0].env[?(@.name=="FILEBROWSER_OIDC_CLIENT_SECRET")].valueFrom.secretKeyRef.key}' 2>/dev/null || true)
      echo "  ${app} reads client secret from ${secret_name:-nothing}, key ${secret_key:-nothing}"
      if [ "$secret_name" != "s5n-oidc-${app}" ] || [ "$secret_key" != client-secret ]; then
        echo "${app} does not read the client secret box wrote"; fail=1
      fi
      ;;
    *)
      secret_name=$($K -n "$NS" get statefulset "$app" \
        -o jsonpath='{.spec.template.spec.volumes[?(@.name=="oidc")].secret.secretName}' 2>/dev/null || true)
      echo "  ${app} mounts client secret: ${secret_name:-nothing}"
      [ "$secret_name" = "s5n-oidc-${app}" ] ||
        { echo "${app} does not mount the client secret box wrote"; fail=1; }
      ;;
  esac

  proxy_ip=$($K -n envoy-gateway-system get service \
    -l 'app.kubernetes.io/name=envoy,gateway.envoyproxy.io/owning-gateway-name=s5n,gateway.envoyproxy.io/owning-gateway-namespace=s5n-gateway' \
    -o jsonpath='{.items[0].spec.clusterIP}' 2>/dev/null || true)
  alias_ip=$($K -n "$NS" get statefulset "$app" -o jsonpath='{.spec.template.spec.hostAliases[0].ip}' 2>/dev/null || true)
  alias_host=$($K -n "$NS" get statefulset "$app" -o jsonpath='{.spec.template.spec.hostAliases[0].hostnames[0]}' 2>/dev/null || true)
  echo "  ${app} alias: ${alias_host} -> ${alias_ip} (proxy Service ${proxy_ip})"
  [ -n "$proxy_ip" ] || { echo "the Gateway's proxy Service has no ClusterIP to alias"; fail=1; }
  [ "$alias_ip" = "$proxy_ip" ] ||
    { echo "${app} aliases ${alias_ip}, want the proxy Service's ${proxy_ip}"; fail=1; }
  [ "$alias_host" = "$domain" ] ||
    { echo "${app} aliases ${alias_host}, want the box's own name ${domain}"; fail=1; }

  # box wrote the address into the grant at configure: a user's apply never reads the Gateway's namespace.
  grant_ip=$(sed -n 's/^ *gatewayIP: *//p' "$WORK/grant.yaml" | head -1 || true)
  echo "  grant's gatewayIP: ${grant_ip:-absent}"
  [ "$grant_ip" = "$proxy_ip" ] ||
    { echo "the grant records ${grant_ip:-no address}, want the proxy Service's ${proxy_ip}"; fail=1; }

  # The login registered this client's redirect URI, so the client's own config must
  # agree: qui and autobrr are told theirs through the environment, and FileBrowser
  # builds it from the trusted proxy headers.
  ssl_dir=$($K -n "$NS" get statefulset "$app" -o jsonpath='{.spec.template.spec.containers[0].env[?(@.name=="SSL_CERT_DIR")].value}' 2>/dev/null || true)
  if [ "$app" != filebrowser ]; then
    issuer=$($K -n "$NS" get statefulset "$app" -o jsonpath="{.spec.template.spec.containers[0].env[?(@.name==\"${prefix}__OIDC_ISSUER\")].value}" 2>/dev/null || true)
    client=$($K -n "$NS" get statefulset "$app" -o jsonpath="{.spec.template.spec.containers[0].env[?(@.name==\"${prefix}__OIDC_CLIENT_ID\")].value}" 2>/dev/null || true)
    redirect=$($K -n "$NS" get statefulset "$app" -o jsonpath="{.spec.template.spec.containers[0].env[?(@.name==\"${prefix}__OIDC_REDIRECT_URL\")].value}" 2>/dev/null || true)
    echo "  ${app}: issuer ${issuer}, client ${client}, redirect ${redirect}, SSL_CERT_DIR ${ssl_dir}"
    [ "$issuer" = "https://${domain}/auth" ] || { echo "${app}'s issuer is ${issuer}"; fail=1; }
    [ "$client" = "${NS}-${app}" ] || { echo "${app}'s client id is ${client}"; fail=1; }
    [ "$redirect" = "https://${domain}/${app}/api/auth/oidc/callback" ] ||
      { echo "${app}'s redirect URI is ${redirect}: it must be the callback path it builds from its base URL"; fail=1; }
  else
    echo "  ${app}: issuer, client and callback are its config.yaml (asserted above), SSL_CERT_DIR ${ssl_dir}"
  fi
  [ "$ssl_dir" = /etc/s5n-host-ca ] ||
    { echo "SSL_CERT_DIR is ${ssl_dir}: the anchor is added to the bundle, never substituted for it"; fail=1; }

  # The digest the login's configuration holds is the one box stored beside the
  # signing material, and the plaintext is in this namespace. Looked up by client id:
  # two clients share the file.
  policy=$($K -n s5n-system get configmap s5n-authelia -o jsonpath='{.data.configuration\.yml}' 2>/dev/null || true)
  cm_digest=$(printf '%s' "$policy" | python3 -c 'import sys, yaml
conf = yaml.safe_load(sys.stdin.read()) or {}
for c in conf.get("identity_providers", {}).get("oidc", {}).get("clients", []):
    if c.get("client_id") == sys.argv[1]:
        print(c.get("client_secret", ""))
' "${NS}-${app}" || true)
  stored_digest=$($K -n s5n-system get secret s5n-authelia -o jsonpath="{.data.oidc-client-${NS}-${app}}" 2>/dev/null | base64 -d || true)
  plaintext=$($K -n "$NS" get secret "s5n-oidc-${app}" -o jsonpath='{.data.client-secret}' 2>/dev/null | base64 -d || true)
  echo "  ${app} client secret: ${#plaintext} characters in ${NS}/s5n-oidc-${app}, digest ${cm_digest:0:24}..."
  case "$cm_digest" in
    \$pbkdf2-sha512\$310000\$*) : ;;
    *) echo "the login's client_secret for ${app} is not a pbkdf2-sha512 digest: ${cm_digest}"; fail=1 ;;
  esac
  [ "$cm_digest" = "$stored_digest" ] ||
    { echo "the configuration's digest and the one stored in the login's Secret differ for ${app}"; fail=1; }
  [ "${#plaintext}" -ge 40 ] ||
    { echo "the client secret in ${NS} is ${#plaintext} characters, want the generated 48"; fail=1; }

  # The signing material is a file in the same Secret, which the configuration omits.
  provider=$($K -n s5n-system get secret s5n-authelia -o jsonpath='{.data.oidc\.yml}' 2>/dev/null | base64 -d || true)
  has_hmac=$(printf '%s' "$provider" | grep -c "hmac_secret:" || true)
  echo "  provider file: ${#provider} bytes, hmac_secret lines ${has_hmac}"
  [ "$has_hmac" = 1 ] || { echo "the login's Secret carries no oidc.yml with an hmac_secret"; fail=1; }
  case "$provider" in
    *"BEGIN RSA PRIVATE KEY"*) : ;;
    *) echo "the login's Secret carries no RSA signing key"; fail=1 ;;
  esac

  # The policy is this seedbox's and admits only this box's account.
  grep -q "authorization_policy: '${NS}'" <<<"$policy" ||
    { echo "${app}'s client does not name this box's authorization policy"; fail=1; }
  # shellcheck disable=SC2153 # set by hack/e2e-box.sh before this file runs
  grep -q "user:${LOGIN}" <<<"$policy" ||
    { echo "the policy admits no ${LOGIN}: the rule and the login's account disagree"; fail=1; }

  # The anchor, when the box's certificate is not publicly trusted: the root the pod mounts.
  anchor=$($K -n "$NS" get configmap s5n-host-ca -o jsonpath='{.data.ca\.crt}' 2>/dev/null || true)
  if [ -n "$anchor" ]; then
    grep -q "BEGIN CERTIFICATE" <<<"$anchor" ||
      { echo "the anchor ConfigMap carries no certificate"; fail=1; }
    grep -q "PRIVATE KEY" <<<"$anchor" &&
      { echo "the anchor ConfigMap carries a private key"; fail=1; }
    echo "  anchor: $(printf '%s' "$anchor" | grep -c 'BEGIN CERTIFICATE') certificate(s) in ${NS}/s5n-host-ca"
  else
    echo "  anchor: none, and the box's certificate is publicly trusted"
  fi

  # Discovery from inside the app's pod, over the box's own name. curl here is
  # OpenSSL, whose directory lookup finds only subject-hash names (<hash>.0), so
  # SSL_CERT_DIR -- right for a Go client -- trusts nothing in it; curl gets the file.
  local ca_args=()
  if [ -n "$anchor" ]; then
    ca_args=(--cacert /etc/s5n-host-ca/ca.crt)
  fi
  disc=$($K -n "$NS" exec "${app}-0" -- curl -sS --max-time 15 "${ca_args[@]}" \
    "https://${domain}/auth/.well-known/openid-configuration" 2>"$WORK/oidc-discovery.err" || true)
  if [ -z "$disc" ]; then
    echo "${app}'s pod got no discovery document from https://${domain}/auth: the alias, the anchor or the egress rule is wrong"
    sed 's/^/    curl: /' "$WORK/oidc-discovery.err" 2>/dev/null || true
    fail=1
  else
    printf '%s' "$disc" >"$WORK/oidc-discovery.json"
    if python3 -c 'import json, sys
domain, path = sys.argv[1], sys.argv[2]
d = json.load(open(path))
want = "https://%s/auth" % domain
if d.get("issuer") != want:
    print("  discovery issuer is %r, want %r" % (d.get("issuer"), want)); sys.exit(1)
for key in ("authorization_endpoint", "token_endpoint", "jwks_uri", "userinfo_endpoint"):
    if not d.get(key, "").startswith(want + "/"):
        print("  %s is %r, want a URL under %r" % (key, d.get(key), want)); sys.exit(1)
print("  discovery: issuer %s, token %s, jwks %s" % (d["issuer"], d["token_endpoint"], d["jwks_uri"]))' "$domain" "$WORK/oidc-discovery.json"; then
      :
    else
      echo "the discovery document is not the one this box's issuer advertises"
      fail=1
    fi
  fi

  # Egress to the proxy's container port: 443 would admit nothing, NetworkPolicy coming after DNAT.
  eg_port=$($K -n "$NS" get networkpolicy "${app}-oidc-egress" -o jsonpath='{.spec.egress[0].ports[0].port}' 2>/dev/null || true)
  echo "  ${app}-oidc-egress port: ${eg_port:-missing}"
  [ "$eg_port" = 10443 ] || { echo "the ${app} OIDC egress rule names ${eg_port:-no port}, want 10443"; fail=1; }
}

# ---- an app's own sign-in: the OIDC round trip, without a browser ----------
# An app the catalog marks `oidc: true` is a client of the login's own provider, and
# its OIDC routes sit behind the edge's login like every path on the host, so one
# visit is two sign-ins that look like one. With a cookie jar: the app page's
# redirect, the portal's first factor, the app's own start (the authorization URL,
# which sets its state), Authelia's authorization endpoint, the callback, and an
# endpoint only that session opens -- refused without it, so a 200 cannot come from
# the edge alone.
#
# Authelia is asked twice, for the flow's two arms: with the portal's cookie the
# authorization endpoint answers at once (consent is implicit, no page appears),
# and without it, 303 to the portal with flow=openid_connect&flow_id=<id>, which the
# first factor is then asked with (internal/handlers/types.go:111 Flow/FlowID;
# response.go:155-313 resumes it). The jar it is given is the signed-in one.

# portal_login <jar> <login> <password> <target url> <address> <ca-file|->: the browser's form.
portal_login() {
  local jar=$1 login=$2 password=$3 target=$4 addr=$5 ca=$6
  local ca_args=(--cacert "$ca") body
  [ "$ca" = - ] && ca_args=(-k)
  body=$(python3 -c 'import json, sys
print(json.dumps({"username": sys.argv[1], "password": sys.argv[2], "targetURL": sys.argv[3]}))' \
    "$login" "$password" "$target")
  # shellcheck disable=SC2153 # set by hack/e2e-box.sh before this file runs
  PORTAL_CODE=$(curl -sS -o "$WORK/portal-login.json" -w '%{http_code}' \
    -b "$jar" -c "$jar" -X POST "https://${DOMAIN}/auth/api/firstfactor" \
    --resolve "${DOMAIN}:443:${addr}" "${ca_args[@]}" \
    -H 'Content-Type: application/json' --data "$body" 2>"$WORK/portal-login.err" || true)
}

# json_field: one field of a JSON file, or "" for a body that is not JSON.
json_field() { # json_field <file> <dotted.path>
  python3 -c 'import json, sys
try:
    doc = json.load(open(sys.argv[1], encoding="utf-8"))
    for part in sys.argv[2].split("."):
        doc = doc[part]
    print(doc if isinstance(doc, str) else "")
except Exception:
    print("")' "$1" "$2" 2>/dev/null || true
}

# oidc_login <app> <base path> <api path> <address> <ca-file|->: an app's whole sign-in.
oidc_login() {
  local app=$1 base=$2 api=$3 addr=$4 ca=$5
  local ca_args=(--cacert "$ca")
  [ "$ca" = - ] && ca_args=(-k)
  local jar="$WORK/oidc-${app}-jar.txt"
  local expired="$WORK/oidc-${app}-expired.txt"
  local edge="$WORK/oidc-${app}-edge.txt"
  local hdrs="$WORK/oidc-${app}-headers.txt"
  local url="https://${DOMAIN}${base}"
  local code location rd auth_url flow_id redirect callback body
  rm -f "$jar" "$expired" "$edge"

  # 1. The app's page, no cookie: the edge's redirect carries where to come back.
  : >"$hdrs"
  code=$(curl -sS -o /dev/null -D "$hdrs" -w '%{http_code}' \
    --resolve "${DOMAIN}:443:${addr}" "${ca_args[@]}" "$url/" 2>"$WORK/oidc.err" || true)
  location=$(sed -n 's/^[Ll]ocation: *//p' "$hdrs" | tr -d '\r' | head -1)
  echo "  ${app}: GET ${url}/ without a cookie: ${code} -> ${location}"
  [ "$code" = 302 ] || { echo "the unauthenticated ${base}/ answered ${code}, not the portal's redirect"; fail=1; }
  case "$location" in
    "https://${DOMAIN}/auth/"*) : ;;
    *) echo "the redirect does not point at the portal: ${location}"; fail=1 ;;
  esac
  rd=$(printf '%s' "$location" | python3 -c 'import sys, urllib.parse as u
print(u.parse_qs(u.urlparse(sys.stdin.read()).query).get("rd", [""])[0])' || true)
  # A portal redirect always carries rd; without one, the app's own page.
  [ -n "$rd" ] || rd="https://${DOMAIN}${base}/"

  # 2. The portal, with the password the run generated.
  portal_login "$jar" "$LOGIN" "$AUTHELIA_PASSWORD" "$rd" "$addr" "$ca"
  echo "  ${app}: POST /auth/api/firstfactor: ${PORTAL_CODE}"
  [ "$PORTAL_CODE" = 200 ] || { echo "the portal refused the box's own account (${PORTAL_CODE})"; fail=1; }

  # 3. The app's own start, in the same jar that makes the callback (its state lives
  #    in its session). qui and autobrr answer with the URL as JSON, FileBrowser with
  #    a redirect; both set the state cookie the callback checks.
  if [ "$app" = filebrowser ]; then
    : >"$hdrs"
    code=$(curl -sS -o /dev/null -D "$hdrs" -w '%{http_code}' \
      -b "$jar" -c "$jar" --resolve "${DOMAIN}:443:${addr}" "${ca_args[@]}" \
      "$url/api/auth/oidc/login" 2>"$WORK/oidc.err" || true)
    auth_url=$(sed -n 's/^[Ll]ocation: *//p' "$hdrs" | tr -d '\r' | head -1)
    echo "  ${app}: GET ${base}/api/auth/oidc/login: ${code}, authorization URL ${auth_url%%\?*}"
    [ "$code" = 302 ] || { echo "the app's OIDC start answered ${code}, not the provider's redirect"; fail=1; }
  else
    code=$(curl -sS -o "$WORK/oidc-${app}-config.json" -w '%{http_code}' \
      -b "$jar" -c "$jar" --resolve "${DOMAIN}:443:${addr}" "${ca_args[@]}" \
      "$url/api/auth/oidc/config" 2>"$WORK/oidc.err" || true)
    body=$(cat "$WORK/oidc-${app}-config.json" 2>/dev/null || true)
    auth_url=$(json_field "$WORK/oidc-${app}-config.json" authorizationUrl)
    echo "  ${app}: GET ${base}/api/auth/oidc/config: ${code}, authorization URL ${auth_url%%\?*}"
    [ "$code" = 200 ] || { echo "the app's OIDC start answered ${code}"; fail=1; }
  fi
  printf '%s\n' "$auth_url" >"$WORK/oidc-${app}-authurl"
  case "$auth_url" in
    "https://${DOMAIN}/auth/"*) : ;;
    *) echo "the authorization URL is not this box's issuer: ${auth_url}"; fail=1 ;;
  esac
  # autobrr 1.91: its own password login must stay routable for the Job's account
  # (off, the endpoint answers 403 and no downloader is registered), and the app's
  # automatic login keeps the form from a person. One decision, asserted once.
  if [ "$app" = autobrr ]; then
    auto=$(grep -o '"autoRedirect":[a-z]*' "$WORK/oidc-${app}-config.json" || true)
    builtin=$(grep -o '"disableBuiltInLogin":[a-z]*' "$WORK/oidc-${app}-config.json" || true)
    echo "  ${app}: login page ${auto:-no autoRedirect}, ${builtin:-no disableBuiltInLogin}"
    [ "$auto" = '"autoRedirect":true' ] ||
      { echo "autobrr's login page does not send a signed-out browser to the provider, so it offers its password form"; fail=1; }
    [ "$builtin" = '"disableBuiltInLogin":false' ] ||
      { echo "autobrr was told to switch its built-in login off, which also refuses the wiring Job's password login: ${builtin:-missing}"; fail=1; }
  fi

  # 4a. Signed in at the edge: the callback and a code, consent being implicit.
  : >"$hdrs"
  code=$(curl -sS -o /dev/null -D "$hdrs" -w '%{http_code}' \
    -b "$jar" -c "$jar" --resolve "${DOMAIN}:443:${addr}" "${ca_args[@]}" \
    "$auth_url" 2>"$WORK/oidc.err" || true)
  location=$(sed -n 's/^[Ll]ocation: *//p' "$hdrs" | tr -d '\r' | head -1)
  echo "  ${app}: the authorization endpoint, signed in: ${code} -> ${location%%\?*}"
  case "$code" in
    302 | 303) : ;;
    *) echo "the authorization endpoint answered ${code} to a signed-in request"; fail=1 ;;
  esac
  case "$location" in
    "https://${DOMAIN}${base}/api/auth/oidc/callback?"*) : ;;
    *) echo "the authorization endpoint sent the browser to ${location}, not the app's callback"; fail=1 ;;
  esac
  case "$location" in
    *"code="*) : ;;
    *) echo "the redirect to the callback carries no code"; fail=1 ;;
  esac

  # 4b. The other arm: the same request with the portal's cookie dropped, the app's state kept.
  cp "$jar" "$expired"
  python3 - "$expired" <<'PY'
import sys
path = sys.argv[1]
lines = [l for l in open(path, encoding="utf-8") if "authelia_session" not in l]
open(path, "w", encoding="utf-8").writelines(lines)
PY
  : >"$hdrs"
  code=$(curl -sS -o /dev/null -D "$hdrs" -w '%{http_code}' \
    -b "$expired" -c "$expired" --resolve "${DOMAIN}:443:${addr}" "${ca_args[@]}" \
    "$auth_url" 2>"$WORK/oidc.err" || true)
  location=$(sed -n 's/^[Ll]ocation: *//p' "$hdrs" | tr -d '\r' | head -1)
  echo "  ${app}: the authorization endpoint without the portal's cookie: ${code} -> ${location}"
  [ "$code" = 303 ] ||
    { echo "an unauthenticated authorization request answered ${code}, want the portal's 303"; fail=1; }
  case "$location" in
    *"flow=openid_connect"*) : ;;
    *) echo "the portal's redirect carries no openid_connect flow: ${location}"; fail=1 ;;
  esac
  flow_id=$(printf '%s' "$location" | python3 -c 'import sys, urllib.parse as u
print(u.parse_qs(u.urlparse(sys.stdin.read()).query).get("flow_id", [""])[0])' || true)
  echo "  ${app}: portal flow id ${flow_id:-absent}"
  [ -n "$flow_id" ] || fail=1

  # The flow id is what makes the answer resume the OIDC request, not the app page.
  body=$(python3 -c 'import json, sys
print(json.dumps({"username": sys.argv[1], "password": sys.argv[2],
                  "flow": "openid_connect", "flowID": sys.argv[3]}))' \
    "$LOGIN" "$AUTHELIA_PASSWORD" "$flow_id")
  code=$(curl -sS -o "$WORK/oidc-${app}-flow.json" -w '%{http_code}' \
    -b "$expired" -c "$expired" -X POST "https://${DOMAIN}/auth/api/firstfactor" \
    --resolve "${DOMAIN}:443:${addr}" "${ca_args[@]}" \
    -H 'Content-Type: application/json' --data "$body" 2>"$WORK/oidc.err" || true)
  redirect=$(json_field "$WORK/oidc-${app}-flow.json" data.redirect)
  echo "  ${app}: POST /auth/api/firstfactor with the flow id: ${code}, next ${redirect%%\?*}"
  [ "$code" = 200 ] || { echo "the portal refused the flow's first factor (${code})"; fail=1; }
  [ -n "$redirect" ] ||
    { echo "the portal's first factor answered with no next step: $(head -c 200 "$WORK/oidc-${app}-flow.json" 2>/dev/null)"; fail=1; }
  case "$redirect" in
    "https://${DOMAIN}/auth/api/oidc/authorization?"*) : ;;
    *) echo "the flow's next step is ${redirect}, not the authorization endpoint"; fail=1 ;;
  esac
  # A consent step would be the page implicit consent exists to remove.
  case "$redirect" in
    *"/oidc/consent"*) echo "the flow asked for consent: ${redirect}"; fail=1 ;;
  esac

  # 5. Resume: the endpoint issues the code, the callback redeems it and opens a session.
  : >"$hdrs"
  code=$(curl -sS -o /dev/null -D "$hdrs" -w '%{http_code}' \
    -b "$expired" -c "$expired" --resolve "${DOMAIN}:443:${addr}" "${ca_args[@]}" \
    "$redirect" 2>"$WORK/oidc.err" || true)
  callback=$(sed -n 's/^[Ll]ocation: *//p' "$hdrs" | tr -d '\r' | head -1)
  echo "  ${app}: the authorization endpoint, resumed: ${code} -> ${callback%%\?*}"
  case "$code" in
    302 | 303) : ;;
    *) echo "resuming the flow answered ${code}"; fail=1 ;;
  esac
  case "$callback" in
    "https://${DOMAIN}${base}/api/auth/oidc/callback?"*) : ;;
    *) echo "the resumed flow sent the browser to ${callback}, not the app's callback"; fail=1 ;;
  esac
  : >"$hdrs"
  code=$(curl -sS -o /dev/null -D "$hdrs" -w '%{http_code}' \
    -b "$expired" -c "$expired" --resolve "${DOMAIN}:443:${addr}" "${ca_args[@]}" \
    "$callback" 2>"$WORK/oidc.err" || true)
  location=$(sed -n 's/^[Ll]ocation: *//p' "$hdrs" | tr -d '\r' | head -1)
  echo "  ${app}: GET the callback: ${code} -> ${location}"
  [ "$code" = 302 ] ||
    { echo "the callback answered ${code}: the code exchange did not complete"; fail=1; }
  # Where the app lands differs: qui answers an absolute URL, autobrr a path.
  case "$location" in
    "https://${DOMAIN}${base}"* | "${base}"*) : ;;
    *) echo "the callback sent the browser to ${location}, not back into the app"; fail=1 ;;
  esac
  # The app's session is in the jar the callback wrote, and the caller's is that one.
  cp "$expired" "$jar"

  # 6. An endpoint only the app's own session opens.
  code=$(curl -sS -o "$WORK/oidc-${app}-me.json" -w '%{http_code}' \
    -b "$expired" --resolve "${DOMAIN}:443:${addr}" "${ca_args[@]}" \
    "https://${DOMAIN}${api}" 2>"$WORK/oidc.err" || true)
  body=$(cat "$WORK/oidc-${app}-me.json" 2>/dev/null || true)
  echo "  ${app}: GET ${api} with the session: ${code} ${body}"
  [ "$code" = 200 ] || { echo "${api} answered ${code} for a signed-in user"; fail=1; }
  # qui and autobrr answer with their own session document; FileBrowser with the user row.
  if [ "$app" = filebrowser ]; then
    if ! printf '%s' "$body" | python3 -c 'import json, sys
d = json.load(sys.stdin)
want = sys.argv[1]
bad = [f for f in ("username", "loginMethod") if d.get(f) != {"username": want, "loginMethod": "oidc"}[f]]
if bad:
    print("  the session says %s" % {f: d.get(f) for f in ("username", "loginMethod")})
    sys.exit(1)' "$LOGIN"; then
      echo "${api} does not identify ${LOGIN} as an OIDC session"
      fail=1
    fi
  elif ! printf '%s' "$body" | python3 -c 'import json, sys
d = json.load(sys.stdin)
want = sys.argv[1]
bad = [f for f in ("username", "auth_method") if d.get(f) != {"username": want, "auth_method": "oidc"}[f]]
if bad:
    print("  the session says %s" % {f: d.get(f) for f in ("username", "auth_method")})
    sys.exit(1)' "$LOGIN"; then
    echo "${api} does not identify ${LOGIN} as an OIDC session"
    fail=1
  fi

  # Without that session: the edge's login alone is not the app's.
  portal_login "$edge" "$LOGIN" "$AUTHELIA_PASSWORD" "https://${DOMAIN}/" "$addr" "$ca"
  code=$(curl -sS -o /dev/null -w '%{http_code}' -b "$edge" \
    --resolve "${DOMAIN}:443:${addr}" "${ca_args[@]}" "https://${DOMAIN}${api}" \
    2>"$WORK/oidc.err" || true)
  echo "  ${app}: GET ${api} with the portal's cookie and no app session: ${code}"
  case "$code" in
    401 | 403) : ;;
    *) echo "${api} answered ${code} without the app's own session, want 401 or 403"; fail=1 ;;
  esac
  # No cookie at all is the edge's redirect: the app is never reached.
  : >"$hdrs"
  code=$(curl -sS -o /dev/null -D "$hdrs" -w '%{http_code}' \
    --resolve "${DOMAIN}:443:${addr}" "${ca_args[@]}" "https://${DOMAIN}${api}" \
    2>"$WORK/oidc.err" || true)
  location=$(sed -n 's/^[Ll]ocation: *//p' "$hdrs" | tr -d '\r' | head -1)
  echo "  ${app}: GET ${api} with no cookie: ${code} -> ${location%%\?*}"
  [ "$code" = 302 ] ||
    { echo "${api} answered ${code} with no cookie: the edge's login did not stand in front of it"; fail=1; }
}

# oidc_refuses_another_login <app> <base> <address> <ca-file|->
#
# The client's authorization policy is per seedbox: it admits user:<login> and denies
# everything else. A second account signs in at the portal (/auth is the bypass) and
# the authorization endpoint refuses it before any code exists. The authorization URL
# is taken with the box's own account, since the app's start sits behind the login.
# shellcheck disable=SC2034 # read by another file of the run (hack/e2e-box.sh sources them all)
oidc_refuses_another_login() {
  local app=$1 base=$2 addr=$3 ca=$4
  local ca_args=(--cacert "$ca")
  [ "$ca" = - ] && ca_args=(-k)
  local jar="$WORK/oidc-${app}-other.txt"
  local hdrs="$WORK/oidc-${app}-other-headers.txt"
  local code auth_url location
  rm -f "$jar"
  auth_url=$(cat "$WORK/oidc-${app}-authurl" 2>/dev/null || true)
  [ -n "$auth_url" ] || { echo "no authorization URL to test the policy with"; fail=1; return 0; }
  portal_login "$jar" "$SECOND_LOGIN" "$SECOND_PASSWORD" "https://${DOMAIN}/" "$addr" "$ca"
  echo "  ${app}: ${SECOND_LOGIN} signs in at the portal: ${PORTAL_CODE}"
  [ "$PORTAL_CODE" = 200 ] ||
    { echo "the portal refused ${SECOND_LOGIN}'s first factor (${PORTAL_CODE}), so the client's policy was never asked"; fail=1; }
  code=$(curl -sS -o "$WORK/oidc-${app}-other.json" -D "$hdrs" -w '%{http_code}' \
    -b "$jar" -c "$jar" --resolve "${DOMAIN}:443:${addr}" "${ca_args[@]}" \
    "$auth_url" 2>"$WORK/oidc.err" || true)
  location=$(sed -n 's/^[Ll]ocation: *//p' "$hdrs" | tr -d '\r' | head -1)
  detail=$(printf '%s' "$location" | python3 -c 'import sys, urllib.parse as u
q = u.parse_qs(u.urlparse(sys.stdin.read()).query)
print(q.get("error", [""])[0], "-", q.get("error_description", [""])[0])' || true)
  echo "  ${app}: ${SECOND_LOGIN} at the authorization endpoint: ${code} (${detail:-no error parameter})"
  # Refused the OAuth way: the callback carries the error, and either shape is a refusal.
  case "$code" in
    302 | 303)
      case "$location" in
        "https://${DOMAIN}${base}/api/auth/oidc/callback?"*) : ;;
        *) echo "${SECOND_LOGIN} was redirected to ${location}, not the app's callback"; fail=1 ;;
      esac
      case "$location" in
        *"error=access_denied"*) : ;;
        *) echo "${SECOND_LOGIN} was not refused by the client's policy: ${location}"; fail=1 ;;
      esac
      ;;
    400 | 401 | 403) : ;;
    *) echo "${SECOND_LOGIN} got ${code} from the authorization endpoint, want a refusal"; fail=1 ;;
  esac
  case "$location" in
    *"code="*) echo "${SECOND_LOGIN} was issued a code: the client's policy admits another login"; fail=1 ;;
  esac
}

# location_path <location>: the path (and query) of a Location header, whether
# the app built it absolute or relative. Tautulli's are absolute and carry the
# scheme it is reached by inside the cluster -- http, since the pod's side of
# the Gateway is plain HTTP -- which is not the scheme a browser uses to reach
# the box. Only the path is the edge's and the app's shared business.
location_path() {
  case "$1" in
    *"://"*/*) printf '/%s\n' "${1#*://*/}" ;;
    *"://"*) printf '/\n' ;;
    *) printf '%s\n' "$1" ;;
  esac
}

