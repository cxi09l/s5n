# shellcheck shell=bash
# Sourced by hack/e2e-box.sh at this point of the run; see its header.
# ---- scenario: preinstalled --------------------------------------------------
# The state a box on k3s (servicelb), on a cloud provider, or with MetalLB installed by
# hand already has: LoadBalancer Services get addresses before box runs. box must find
# out by asking, install nothing, and leave the operator's address layer alone.
# shellcheck disable=SC2034 # read by another file of the run (hack/e2e-box.sh sources them all)
preinstalled() {
  install_metallb
  [ "$fail" = 0 ] || return 0
  pool=$MANUAL_POOL

  # The proof the cluster is in the state under test: a LoadBalancer answers before box runs.
  $K create namespace lb-check --dry-run=client -o yaml | $K apply -f - >/dev/null
  $K -n lb-check apply -f - >/dev/null <<'EOF'
apiVersion: v1
kind: Service
metadata:
  name: before-box
spec:
  type: LoadBalancer
  ports:
    - port: 80
EOF
  before_addr=""
  for i in $(seq 1 30); do
    before_addr=$($K -n lb-check get service before-box -o jsonpath='{.status.loadBalancer.ingress[0].ip}' 2>/dev/null || true)
    [ -n "$before_addr" ] && break
    sleep 1
  done
  $K delete namespace lb-check --wait=false >/dev/null
  [ -n "$before_addr" ] || { echo "the pre-installed MetalLB did not answer a LoadBalancer Service"; fail=1; }
  echo "  a LoadBalancer answers before box runs: ${before_addr}"

  # ---- a port in box's band, held by someone else -------------------------
  # The band is where the API server does not allocate, so the only way a port there
  # is taken is a Service that asked for it by number; box has to see it and pick
  # around it.
  $K create namespace port-holder --dry-run=client -o yaml | $K apply -f - >/dev/null
  $K -n port-holder apply -f - >/dev/null <<'EOF'
apiVersion: v1
kind: Service
metadata:
  name: holder
spec:
  type: NodePort
  ports:
    - port: 80
      nodePort: 30000
EOF
  held_port=$($K -n port-holder get service holder -o jsonpath='{.spec.ports[0].nodePort}' || true)
  [ "$held_port" = 30000 ] ||
    { echo "could not hold nodePort 30000 in another namespace (got ${held_port:-nothing})"; fail=1; }
  echo "  another namespace holds nodePort 30000 before box runs"

  # ---- bootstrap: box must use what answers ---------------------------------
  log "box bootstrap: the Gateway gets an address without MetalLB, so none is installed"
  if bootstrap "$WORK/bootstrap1.txt"; then
    cat "$WORK/bootstrap1.txt"
  else
    cat "$WORK/bootstrap1.txt"; fail=1
  fi
  grep -qF "? MetalLB ${METALLB_CHART_VERSION}, unless the Gateway gets an address without it" "$WORK/bootstrap1.txt" ||
    { echo "the plan did not print MetalLB as conditional"; fail=1; }
  # The plan prints the question every run; what must not happen is the answer, or a foreign release.
  if grep -q "installing metallb" "$WORK/bootstrap1.txt"; then
    echo "box installed MetalLB beside the one that was already there"; fail=1
  fi
  if grep -q "= metallb" "$WORK/bootstrap1.txt"; then
    echo "box treated the pre-installed MetalLB as its own release"; fail=1
  fi
  pre_log=$(box_log bootstrap)
  grep -q "the Gateway already has an address: " "$pre_log" ||
    { echo "the Gateway's own address did not answer the question"; fail=1; }
  if grep -qE "^✓ MetalLB  " "$WORK/bootstrap1.txt"; then
    echo "MetalLB has a row on a run that installed none"; fail=1
  fi
  has_receipt "$WORK/bootstrap1.txt" || { echo "box did not report a healthy receipt"; fail=1; }
  # kind's cluster is not box's: bootstrap's apply proved its CNI enforces
  # NetworkPolicy before it installed an app, and the record keeps the answer.
  assert_netpol_proof "$WORK/bootstrap1.txt" "$WORK/cluster.yaml"
  # One wait for the run's Certificates, not one per host: a box whose names cannot
  # issue pays one CertificateTimeout for the run, and the Done line says how many
  # came Ready.
  cert_waits=$(grep -cE "^✓ certificates +[0-9]+ of [0-9]+" "$WORK/bootstrap1.txt" || true)
  [ "$cert_waits" = 1 ] ||
    { echo "configure printed ${cert_waits} certificate rows, want one for the run's hosts"; fail=1; }
  grep -qE "^✓ certificates +[0-9]+ of [0-9]+" "$WORK/bootstrap1.txt" ||
    { echo "configure's certificate row did not say how many of the run's hosts came Ready"; fail=1; }
  grep -qE "Certificates to be Ready" "$(box_log bootstrap)" ||
    { echo "the run log does not carry the certificate wait's budget"; fail=1; }
  # A port in the band was held by an unrelated Service, and box must not have picked it.
  assert_torrent_port "the port another Service already held"
  picked=$TORRENT_PORT
  [ "$picked" != 30000 ] ||
    { echo "box picked the nodePort the holder Service was created with"; fail=1; }

  # Nothing box owns was installed: no release, pool, advertisement or probe Service.
  [ "$(helm_revision metallb-system)" = 0 ] ||
    { echo "box created a metallb Helm release beside the one that was already there"; fail=1; }
  if $K -n metallb-system get ipaddresspool s5n-pool >/dev/null 2>&1; then
    echo "box created its own IPAddressPool beside the one that was already there"; fail=1
  fi
  if $K -n metallb-system get l2advertisement s5n-l2 >/dev/null 2>&1; then
    echo "box created its own L2Advertisement beside the one that was already there"; fail=1
  fi
  no_probe_service
  # The operator's pool is untouched: still its range, not the node's /32.
  pool_now=$($K -n metallb-system get ipaddresspool pre-existing-pool -o jsonpath='{.spec.addresses[0]}')
  [ "$pool_now" = "$pool" ] || { echo "box rewrote the pool it did not own: ${pool_now}"; fail=1; }

  # The Gateway's address comes from the pre-existing pool, and box has to have said so.
  lb_addr=$($K -n s5n-gateway get gateway s5n -o jsonpath='{.status.addresses[0].value}')
  gw_programmed=$($K -n s5n-gateway get gateway s5n -o jsonpath='{.status.conditions[?(@.type=="Programmed")].status}')
  echo "  Gateway address: ${lb_addr} (Programmed ${gw_programmed})"
  [ -n "$lb_addr" ] || { echo "the Gateway has no address"; fail=1; }
  [ "$gw_programmed" = True ] || { echo "the Gateway is not Programmed"; fail=1; }
  grep -qF "the Gateway already has an address: ${lb_addr}; MetalLB and its address pool are not installed" "$pre_log" ||
    { echo "box did not say the Gateway's own address meant no MetalLB"; fail=1; }
  grep -qF "the Gateway answers on ${lb_addr}:80 (HTTP " "$pre_log" ||
    { echo "box did not report the reachability check on ${lb_addr}"; fail=1; }
  grep -qE "^✓ Gateway address  ${lb_addr} · " "$WORK/bootstrap1.txt" ||
    { echo "the Gateway's row does not carry the address that answered"; fail=1; }
  python3 - "$lb_addr" "$pool" <<'PY' || fail=1
import ipaddress, sys
addr, pool = sys.argv[1], sys.argv[2]
first, last = pool.split("-")
if not (ipaddress.ip_address(first) <= ipaddress.ip_address(addr) <= ipaddress.ip_address(last)):
    print(f"the Gateway's address {addr} is not from the pool that was already there ({pool})")
    sys.exit(1)
PY

  # ---- TLS: a name that does not resolve gets the self-signed issuer ---------
  # No CoreDNS entry and a reserved TLD: configure resolves nothing and picks
  # s5n-selfsigned. -k is the honest client behaviour for a box nobody can reach.
  cert=s5n-tls-box-internal-example
  # Every name is self-signed for the same reason, so they are one row.
  grep -qE "^· certificates +self-signed for [0-9]+ hosts · does not resolve" "$WORK/bootstrap1.txt" ||
    { echo "configure did not report that the domain does not resolve, and chose self-signed";
      grep -E "self-signed" "$WORK/bootstrap1.txt" | head -3; fail=1; }
  $K -n s5n-gateway wait --for=condition=Ready "certificate/$cert" --timeout=120s ||
    { echo "the self-signed Certificate never became Ready"; fail=1; }
  cert_issuer=$($K -n s5n-gateway get certificate "$cert" -o jsonpath='{.spec.issuerRef.name}')
  [ "$cert_issuer" = s5n-selfsigned ] || { echo "the self-signed Certificate names issuer ${cert_issuer}"; fail=1; }
  # The production issuer was not touched by this scenario: no Pebble override.
  acme_server=$($K get clusterissuer s5n-letsencrypt -o jsonpath='{.spec.acme.server}')
  [ "$acme_server" = "https://acme-v02.api.letsencrypt.org/directory" ] ||
    { echo "s5n-letsencrypt was pointed away from Let's Encrypt"; fail=1; }
  [ -z "$($K get clusterissuer s5n-letsencrypt -o jsonpath='{.spec.acme.skipTLSVerify}')" ] ||
    { echo "the production issuer skips ACME endpoint verification"; fail=1; }

  # ---- the anchor: the box root travels into the seedbox's namespace ---------
  # A self-signed host chains to one root box owns, copied into the seedbox's
  # namespace for an app fetching the login's OIDC documents from its own pod. The
  # ConfigMap carries the certificate and never a key.
  root_crt=$($K -n cert-manager get secret s5n-root-ca -o jsonpath='{.data.tls\.crt}' | base64 -d || true)
  [ -n "$root_crt" ] || { echo "the box root's Secret cert-manager/s5n-root-ca is empty or missing"; fail=1; }
  # Browsers are withdrawing trust from CA keys on P-256, so box writes a P-384 one.
  printf '%s\n' "$root_crt" >"$WORK/root-ca.pem"
  local root_text
  if ! root_text=$(openssl x509 -in "$WORK/root-ca.pem" -noout -text 2>/dev/null) ||
    ! grep -q "ASN1 OID: secp384r1" <<<"$root_text"; then
    echo "the box root's key is not ECDSA P-384"
    fail=1
  fi
  # A CA issuer over the root, not the bare self-signed one 0.3.0 shipped.
  [ "$($K get clusterissuer s5n-selfsigned -o jsonpath='{.spec.ca.secretName}' || true)" = s5n-root-ca ] ||
    { echo "s5n-selfsigned is not a CA issuer over s5n-root-ca"; fail=1; }
  anchor=$($K -n "$NS" get configmap s5n-host-ca -o jsonpath='{.data.ca\.crt}' 2>/dev/null || true)
  [ -n "$anchor" ] || { echo "root's run did not write ConfigMap ${NS}/s5n-host-ca for a self-signed host"; fail=1; }
  same_cert "$anchor" "$root_crt" ||
    { echo "s5n-host-ca does not hold the box root's certificate"; fail=1; }
  anchor_keys=$($K -n "$NS" get configmap s5n-host-ca -o json 2>/dev/null |
    python3 -c 'import json,sys;print(",".join(sorted(json.load(sys.stdin).get("data",{}).keys())))' || true)
  [ "$anchor_keys" = ca.crt ] || { echo "s5n-host-ca carries ${anchor_keys}, want the key ca.crt alone"; fail=1; }
  printf '%s\n' "$anchor" >"$WORK/anchor-ca.pem"

  # The served certificate is the root's child, verified against that ConfigMap.
  # 0.3.0's shape would pass a naive check (the leaf was its own CA), so the leaf is
  # also compared with the root.
  echo | openssl s_client -connect "${lb_addr}:443" -servername "${DOMAIN}" -showcerts \
    >"$WORK/served-chain.pem" 2>/dev/null || true
  awk '/BEGIN CERTIFICATE/{n++} n==1' "$WORK/served-chain.pem" >"$WORK/served-leaf.pem"
  if [ ! -s "$WORK/served-leaf.pem" ]; then
    echo "openssl s_client through the Gateway returned no certificate"
    fail=1
  else
    echo "  served: $(openssl x509 -in "$WORK/served-leaf.pem" -noout -subject -issuer 2>/dev/null | tr '\n' ' ')"
    if openssl verify -CAfile "$WORK/anchor-ca.pem" "$WORK/served-leaf.pem" >"$WORK/verify.txt" 2>&1; then
      echo "  verify: $(cat "$WORK/verify.txt")"
    else
      echo "the certificate ${DOMAIN} serves does not verify against s5n-host-ca"
      cat "$WORK/verify.txt"
      fail=1
    fi
    if same_cert "$(cat "$WORK/served-leaf.pem")" "$root_crt"; then
      echo "the served certificate is the root itself, not a leaf signed by it"
      fail=1
    fi
  fi
  # A client that trusts nothing but the anchor gets the app's own answer.
  verified_code=$(https_get "$lb_addr" /sonarr/ping "$WORK/anchor-ca.pem" || true)
  echo "  HTTPS ${DOMAIN}/sonarr/ping with s5n-host-ca as the only anchor: ${verified_code}"
  [ "$verified_code" = 200 ] || { echo "the host did not answer 200 with s5n-host-ca as the only anchor"; fail=1; }

  https_code=$(https_get "$lb_addr" /sonarr/ping -)
  echo "  HTTPS ${DOMAIN}/sonarr/ping (self-signed): ${https_code}"
  [ "$https_code" = 200 ] || { echo "HTTPS did not answer 200 with the self-signed certificate"; fail=1; }
  http_code=$(curl -sS -o /dev/null -w '%{http_code}' \
    --resolve "${DOMAIN}:80:${lb_addr}" "http://${DOMAIN}/sonarr/ping" || true)
  echo "  HTTP ${DOMAIN}/sonarr/ping: ${http_code}"
  [ "$http_code" = 301 ] || { echo "an app path on port 80 was not redirected"; fail=1; }
  # The host's port-80 listener carries no login, so the UI path gets the 301 too.
  http_ui=$(curl -sS -D "$WORK/preinstalled-http-headers" -o /dev/null -w '%{http_code}' \
    --resolve "${DOMAIN}:80:${lb_addr}" "http://${DOMAIN}/sonarr/" || true)
  echo "  HTTP ${DOMAIN}/sonarr/: ${http_ui}"
  [ "$http_ui" = 301 ] || { echo "an app UI path on port 80 answered ${http_ui}, want the 301"; fail=1; }
  grep -qi "^location: https://${DOMAIN}/sonarr/" "$WORK/preinstalled-http-headers" ||
    { echo "the port-80 redirect on this host does not point at HTTPS"; fail=1; }

  # An app UI is never served unauthenticated: no cookie means the portal.
  unauth_headers="$WORK/preinstalled-unauth-headers.txt"
  unauth_code=$(curl -sS -k -o /dev/null -D "$unauth_headers" -w '%{http_code}' \
    --resolve "${DOMAIN}:443:${lb_addr}" "https://${DOMAIN}/sonarr/" 2>/dev/null || true)
  unauth_location=$(grep -i '^location:' "$unauth_headers" | tr -d '\r' | sed 's/^[Ll]ocation: *//' || true)
  echo "  GET https://${DOMAIN}/sonarr/ without a cookie: ${unauth_code} -> ${unauth_location}"
  [ "$unauth_code" = 302 ] || { echo "an unauthenticated app path answered ${unauth_code}"; fail=1; }
  case "$unauth_location" in
    "https://${DOMAIN}/auth/"*) ;;
    *) echo "the redirect does not point at the portal: ${unauth_location}"; fail=1 ;;
  esac

  $K -n "$NS" wait --for=condition=Ready pod -l 'app.kubernetes.io/instance=s5n,s5n.io/app' --timeout=300s || fail=1

  # ---- the provider, on a self-signed box ----------------------------------
  # Nothing public signs this host, so root's configure copied the root into the namespace
  # and the pod trusts it with SSL_CERT_DIR. Ready on the first install is the whole
  # proof: qui does not start until it can read the discovery document.
  log "the provider on a self-signed host: the box root is the anchor"
  assert_oidc "$DOMAIN" qui QUI
  assert_oidc "$DOMAIN" autobrr AUTOBRR
  assert_oidc "$DOMAIN" filebrowser FILEBROWSER
  # The browser's side trusts s5n-host-ca alone, as it does after importing the box's root.
  log "the sign-in on a self-signed host: every client's OIDC round trips"
  oidc_login qui /qui /qui/api/auth/me "$lb_addr" "$WORK/anchor-ca.pem"
  oidc_refuses_another_login qui /qui "$lb_addr" "$WORK/anchor-ca.pem"
  oidc_login autobrr /autobrr /autobrr/api/auth/validate "$lb_addr" "$WORK/anchor-ca.pem"
  oidc_refuses_another_login autobrr /autobrr "$lb_addr" "$WORK/anchor-ca.pem"
  oidc_login filebrowser /filebrowser "/filebrowser/api/users?username=self" "$lb_addr" "$WORK/anchor-ca.pem"
  oidc_refuses_another_login filebrowser /filebrowser "$lb_addr" "$WORK/anchor-ca.pem"
  log "the front door on a self-signed host: the same three answers"
  assert_front_door "$lb_addr" "$WORK/anchor-ca.pem"

  # ---- a second bootstrap: still nothing installed -------------------------
  # box's MetalLB is not a release it can see, so the run asks the same question and
  # takes the same answer, with no install and no new revision.
  platform_state() {
    echo "releases=$(helm_revision envoy-gateway-system),$(helm_revision metallb-system),$(helm_revision "$NS")"
    echo "gatewayclass=$($K get gatewayclass eg -o json | platform_spec)"
    echo "gateway=$($K -n s5n-gateway get gateway s5n -o json | platform_spec)"
    echo "pool=$($K -n metallb-system get ipaddresspool pre-existing-pool -o json | platform_spec)"
    echo "l2=$($K -n metallb-system get l2advertisement pre-existing-l2 -o json | platform_spec)"
    echo "issuer-le=$($K get clusterissuer s5n-letsencrypt -o json | platform_spec)"
    echo "issuer-ss=$($K get clusterissuer s5n-selfsigned -o json | platform_spec)"
    for p in s5n-blessed-images s5n-granted-service s5n-granted-ids s5n-no-login-changes s5n-no-auth-routes; do
      echo "vap-${p}=$($K get validatingadmissionpolicy "$p" -o json | platform_spec)"
    done
    echo "s5n-system=$($K get namespace s5n-system -o json | platform_spec)"
  }
  platform_before=$(platform_state)
  grant_before=$(sha256sum "$WORK/grant.yaml" | cut -d' ' -f1)
  values_before=$(sha256sum "$WORK/values.yaml" | cut -d' ' -f1)
  rev1=$(revision)

  log "box bootstrap: a second run installs nothing either"
  if bootstrap "$WORK/bootstrap2.txt"; then
    cat "$WORK/bootstrap2.txt"
  else
    cat "$WORK/bootstrap2.txt"; fail=1
  fi
  grep -qF "the Gateway already has an address: " "$(box_log bootstrap)" ||
    { echo "the second run did not ask the same question"; fail=1; }
  if grep -q "installing metallb" "$WORK/bootstrap2.txt"; then
    echo "the second run installed MetalLB"; fail=1
  fi
  grep -q "nothing to change" "$WORK/bootstrap2.txt" || { echo "the second configure did not say nothing to change"; fail=1; }
  # The second run keeps the port the first one recorded.
  assert_torrent_port "after the second bootstrap" "$TORRENT_PORT"
  [ "$(helm_revision metallb-system)" = 0 ] ||
    { echo "the second run created a metallb Helm release"; fail=1; }
  if $K -n metallb-system get ipaddresspool s5n-pool >/dev/null 2>&1; then
    echo "the second run created box's pool"; fail=1
  fi
  no_probe_service
  platform_after=$(platform_state)
  if [ "$platform_after" != "$platform_before" ]; then
    echo "the second bootstrap touched the platform"
    echo "  before: ${platform_before}"
    echo "  after:  ${platform_after}"
    fail=1
  else
    echo "platform untouched: ${platform_after}"
  fi
  [ "$(sha256sum "$WORK/grant.yaml" | cut -d' ' -f1)" = "$grant_before" ] ||
    { echo "the second bootstrap rewrote the grant"; fail=1; }
  [ "$(sha256sum "$WORK/values.yaml" | cut -d' ' -f1)" = "$values_before" ] ||
    { echo "the second bootstrap rewrote the values file"; fail=1; }
  [ "$(revision)" = "$rev1" ] || { echo "the second bootstrap created a release revision"; fail=1; }


  # ---- a renewal keeps the anchor -------------------------------------------
  # Force a re-issue with the trigger box itself uses, the Issuing condition `cmctl
  # renew` sets, and prove the anchor did not move: a new leaf, one anchor, no pod
  # restarted.
  serial_before_renewal=$(tls_serial "$cert" || true)
  anchor_rv_before=$($K -n "$NS" get configmap s5n-host-ca -o jsonpath='{.metadata.resourceVersion}' || true)
  $K -n s5n-gateway get certificate "$cert" -o json | python3 -c '
import json, sys
crt = json.load(sys.stdin)
conds = [c for c in crt["status"].get("conditions", []) if c["type"] != "Issuing"]
conds.append({"type": "Issuing", "status": "True", "reason": "ManuallyTriggered",
              "message": "Certificate re-issuance manually triggered",
              "observedGeneration": crt["metadata"]["generation"],
              "lastTransitionTime": "2026-01-01T00:00:00Z"})
print(json.dumps({"status": {"conditions": conds}}))' >"$WORK/cert-status.json"
  $K -n s5n-gateway patch certificate "$cert" --subresource=status --type=merge \
    -p "$(cat "$WORK/cert-status.json")" >/dev/null ||
    { echo "could not set the Issuing condition on ${cert}"; fail=1; }
  serial_after_renewal=""
  for i in $(seq 1 60); do
    serial_after_renewal=$(tls_serial "$cert" || true)
    [ -n "$serial_after_renewal" ] && [ "$serial_after_renewal" != "$serial_before_renewal" ] && break
    sleep 2
  done
  $K -n s5n-gateway wait --for=condition=Ready "certificate/$cert" --timeout=120s || fail=1
  if [ -z "$serial_after_renewal" ] || [ "$serial_after_renewal" = "$serial_before_renewal" ]; then
    echo "the forced renewal did not produce a new serial (was ${serial_before_renewal})"; fail=1
  fi
  echo "  renewal serial: ${serial_before_renewal} -> ${serial_after_renewal}"
  same_cert "$($K -n "$NS" get configmap s5n-host-ca -o jsonpath='{.data.ca\.crt}' || true)" "$anchor" ||
    { echo "the anchor's certificate changed with the renewal"; fail=1; }
  [ "$($K -n "$NS" get configmap s5n-host-ca -o jsonpath='{.metadata.resourceVersion}' || true)" = "$anchor_rv_before" ] ||
    { echo "the anchor ConfigMap was rewritten by a renewal"; fail=1; }
  # And the Gateway serves the new leaf, still verifying against that anchor.
  served_serial=""
  for i in $(seq 1 30); do
    echo | openssl s_client -connect "${lb_addr}:443" -servername "${DOMAIN}" -showcerts \
      >"$WORK/renewed-chain.pem" 2>/dev/null || true
    awk '/BEGIN CERTIFICATE/{n++} n==1' "$WORK/renewed-chain.pem" >"$WORK/renewed-leaf.pem"
    served_serial=$(openssl x509 -in "$WORK/renewed-leaf.pem" -noout -serial 2>/dev/null | sed 's/^serial=//' || true)
    [ "$served_serial" = "$serial_after_renewal" ] && break
    sleep 2
  done
  [ "$served_serial" = "$serial_after_renewal" ] ||
    { echo "the Gateway still serves serial ${served_serial}, want the renewed ${serial_after_renewal}"; fail=1; }
  openssl verify -CAfile "$WORK/anchor-ca.pem" "$WORK/renewed-leaf.pem" >"$WORK/verify2.txt" 2>&1 ||
    { echo "the renewed certificate does not verify against the unchanged anchor"; cat "$WORK/verify2.txt"; fail=1; }

  # ---- a record appears before the certificate moves: the anchor stays -------
  # The operator adds the DNS record and runs `box apply` before `box configure`, so the
  # host still serves the certificate configure wrote and the anchor must stay: an apply
  # that followed DNS once took it away and every restarted app stopped trusting
  # the login.
  log "a public record and an apply: the anchor stays until the certificate moves"
  cat >"$WORK/dns-window" <<EOF
192.0.2.10 ${DOMAIN} ${PLEX_HOST} ${SEERR_HOST} ${PBH_HOST} ${JELLYFIN_HOST}
EOF
  anchor_rv_window=$($K -n "$NS" get configmap s5n-host-ca -o jsonpath='{.metadata.resourceVersion}')
  if "$WORK/box" apply --yes --chart-repo "$CHART_REPO" --chart-releases "$CHART_RELEASES" --chart-version "$CHART_VERSION" \
    --grant "$WORK/grant.yaml" --values "$WORK/values.yaml" \
    --dns-file "$WORK/dns-window" --paths-in-node --record "$WORK/cluster.yaml" \
    --kubeconfig "$WORK/kubeconfig" >"$WORK/apply-dns-window.txt" 2>&1; then
    cat "$WORK/apply-dns-window.txt"
  else
    cat "$WORK/apply-dns-window.txt"; fail=1
  fi
  grep -qF "nothing to change" "$WORK/apply-dns-window.txt" ||
    { echo "the apply over a self-signed host had work to do"; fail=1; }
  # The record carried the proof bootstrap's apply made.
  assert_no_netpol_proof "$WORK/apply-dns-window.txt"
  [ "$($K -n s5n-gateway get certificate "$cert" -o jsonpath='{.spec.issuerRef.name}')" = s5n-selfsigned ] ||
    { echo "the host's Certificate moved to another issuer without configure"; fail=1; }
  same_cert "$($K -n "$NS" get configmap s5n-host-ca -o jsonpath='{.data.ca\.crt}' || true)" "$anchor" ||
    { echo "a public DNS answer moved the anchor while the host still served box's own certificate"; fail=1; }
  [ "$($K -n "$NS" get configmap s5n-host-ca -o jsonpath='{.metadata.resourceVersion}')" = "$anchor_rv_window" ] ||
    { echo "the anchor ConfigMap was rewritten by an apply that saw a public record"; fail=1; }
  echo "  s5n-host-ca untouched: the certificate is still self-signed"

  # ---- an upgraded box: a leaf from 0.3.0's bare self-signed issuer ----------
  # 0.3.0 shipped s5n-selfsigned as `selfSigned: {}`, so every host certificate was
  # its own CA. This recreates that state by hand, under box's own field manager, as
  # an installed 0.3.0 box has it -- which is what lets the next apply take the field.
  if $K apply --server-side --field-manager=box --force-conflicts -f - >/dev/null <<'EOF'
apiVersion: cert-manager.io/v1
kind: ClusterIssuer
metadata:
  name: s5n-selfsigned
  labels:
    app.kubernetes.io/part-of: s5n
    app.kubernetes.io/managed-by: box
spec:
  selfSigned: {}
EOF
  then :; else echo "could not restore the 0.3.0 self-signed issuer"; fail=1; fi
  [ -z "$($K get clusterissuer s5n-selfsigned -o jsonpath='{.spec.ca}' || true)" ] ||
    { echo "the hand-made 0.3.0 issuer still names a CA"; fail=1; }
  $K -n s5n-gateway delete secret "$cert" --ignore-not-found >/dev/null ||
    { echo "could not delete the certificate's Secret for the 0.3.0 shape"; fail=1; }
  serial_old_shape=""
  for i in $(seq 1 60); do
    serial_old_shape=$(tls_serial "$cert" || true)
    [ -n "$serial_old_shape" ] && break
    sleep 2
  done
  $K -n s5n-gateway wait --for=condition=Ready "certificate/$cert" --timeout=180s ||
    { echo "the 0.3.0-shaped certificate never came back"; fail=1; }
  old_shape_ca=$($K -n s5n-gateway get secret "$cert" -o jsonpath='{.data.ca\.crt}' | base64 -d || true)
  old_shape_leaf=$($K -n s5n-gateway get secret "$cert" -o jsonpath='{.data.tls\.crt}' | base64 -d || true)
  same_cert "$old_shape_ca" "$old_shape_leaf" ||
    { echo "the hand-made certificate is not its own CA, so this is not the 0.3.0 shape"; fail=1; }
  echo "  pre-upgrade leaf is its own CA (serial ${serial_old_shape})"

  log "box bootstrap: an upgraded box's host certificate is re-issued from the root"
  if bootstrap "$WORK/bootstrap-upgrade.txt"; then
    cat "$WORK/bootstrap-upgrade.txt"
  else
    cat "$WORK/bootstrap-upgrade.txt"; fail=1
  fi
  grep -qF "re-issued from box's root" "$WORK/bootstrap-upgrade.txt" ||
    { echo "box did not report re-issuing the host certificate"; fail=1; }
  [ "$($K get clusterissuer s5n-selfsigned -o jsonpath='{.spec.ca.secretName}' || true)" = s5n-root-ca ] ||
    { echo "bootstrap did not restore s5n-selfsigned as a CA issuer"; fail=1; }
  $K -n s5n-gateway wait --for=condition=Ready "certificate/$cert" --timeout=180s || fail=1
  serial_after_upgrade=$(tls_serial "$cert" || true)
  if [ -z "$serial_after_upgrade" ] || [ "$serial_after_upgrade" = "$serial_old_shape" ]; then
    echo "the host certificate was not re-issued after the upgrade (still ${serial_after_upgrade})"; fail=1
  fi
  same_cert "$($K -n s5n-gateway get secret "$cert" -o jsonpath='{.data.ca\.crt}' | base64 -d || true)" "$root_crt" ||
    { echo "the re-issued certificate does not chain to the box root"; fail=1; }
  echo "  upgraded serial: ${serial_old_shape} -> ${serial_after_upgrade}, chained to s5n-root-ca"

  # ---- an upgraded box: the previous release's ECDSA P-256 root --------------
  # box writes a P-384 root now, so a box whose root is on another key gets a new
  # root once: this run re-issues every self-signed host from it and rewrites the
  # anchor. Put the old key back the way the previous release left it, then let one
  # bootstrap move the root.
  log "the previous release's root: an ECDSA P-256 key"
  $K -n cert-manager patch certificate s5n-root-ca --type=merge \
    -p '{"spec":{"privateKey":{"size":256}}}' >/dev/null ||
    { echo "could not put the root's Certificate back on P-256"; fail=1; }
  $K -n cert-manager delete secret s5n-root-ca --ignore-not-found >/dev/null ||
    { echo "could not delete the root's Secret to re-make it on P-256"; fail=1; }
  p256_root=""
  for i in $(seq 1 90); do
    p256_root=$($K -n cert-manager get secret s5n-root-ca -o jsonpath='{.data.tls\.crt}' 2>/dev/null | base64 -d || true)
    [ -n "$p256_root" ] && break
    sleep 2
  done
  [ -n "$p256_root" ] || { echo "the P-256 root never came back"; fail=1; }
  printf '%s\n' "$p256_root" >"$WORK/root-ca-p256.pem"
  local p256_text
  if ! p256_text=$(openssl x509 -in "$WORK/root-ca-p256.pem" -noout -text 2>/dev/null) ||
    ! grep -q "ASN1 OID: prime256v1" <<<"$p256_text"; then
    echo "the simulated previous root is not ECDSA P-256"
    fail=1
  fi
  # A host issued from that root is what the upgrade has to move.
  $K -n s5n-gateway delete secret "$cert" --ignore-not-found >/dev/null ||
    { echo "could not delete the host's Secret to issue it from the P-256 root"; fail=1; }
  # Wait on the Secret itself, not the Certificate's Ready condition: Ready is still
  # the deleted Secret's until cert-manager notices it is gone, so a wait on it can
  # return before the Secret exists again.
  host_ca=""
  for i in $(seq 1 90); do
    host_ca=$($K -n s5n-gateway get secret "$cert" -o jsonpath='{.data.ca\.crt}' 2>/dev/null | base64 -d 2>/dev/null || true)
    same_cert "$host_ca" "$p256_root" && break
    sleep 2
  done
  [ -n "$host_ca" ] || { echo "the host certificate never came back from the P-256 root"; fail=1; }
  same_cert "$host_ca" "$p256_root" ||
    { echo "the host certificate is not a child of the P-256 root"; fail=1; }
  echo "  a host certificate chains to the P-256 root"

  log "box bootstrap: the root is re-keyed to P-384 and the host follows it"
  if bootstrap "$WORK/bootstrap-rekey.txt"; then
    cat "$WORK/bootstrap-rekey.txt"
  else
    cat "$WORK/bootstrap-rekey.txt"; fail=1
  fi
  grep -qF "its key was P-256" "$WORK/bootstrap-rekey.txt" ||
    { echo "box did not report replacing the P-256 root"; fail=1; }
  grep -qF "box's root: P-384, replacing its P-256 key" "$WORK/bootstrap-rekey.txt" ||
    { echo "the plan did not name the root's replacement"; fail=1; }
  rekey_root=$($K -n cert-manager get secret s5n-root-ca -o jsonpath='{.data.tls\.crt}' | base64 -d || true)
  printf '%s\n' "$rekey_root" >"$WORK/root-ca-rekeyed.pem"
  local rekey_text
  if ! rekey_text=$(openssl x509 -in "$WORK/root-ca-rekeyed.pem" -noout -text 2>/dev/null) ||
    ! grep -q "ASN1 OID: secp384r1" <<<"$rekey_text"; then
    echo "the root is not ECDSA P-384 after the upgrade"
    fail=1
  fi
  [ "$rekey_root" != "$p256_root" ] ||
    { echo "bootstrap kept the P-256 root"; fail=1; }
  $K -n s5n-gateway wait --for=condition=Ready "certificate/$cert" --timeout=180s || fail=1
  serial_after_rekey=$(tls_serial "$cert" || true)
  if [ -z "$serial_after_rekey" ] || [ "$serial_after_rekey" = "$serial_after_upgrade" ]; then
    echo "the host certificate was not re-issued after the re-key (still ${serial_after_rekey})"; fail=1
  fi
  same_cert "$($K -n s5n-gateway get secret "$cert" -o jsonpath='{.data.ca\.crt}' | base64 -d || true)" "$rekey_root" ||
    { echo "the host certificate does not chain to the P-384 root"; fail=1; }
  same_cert "$($K -n "$NS" get configmap s5n-host-ca -o jsonpath='{.data.ca\.crt}' || true)" "$rekey_root" ||
    { echo "the anchor was not rewritten to the P-384 root"; fail=1; }
  echo "  re-keyed serial: ${serial_after_upgrade} -> ${serial_after_rekey}, chained to the P-384 root"

  # ---- an upgraded box: the Arr's stored qBittorrent password is cleared -----
  # The previous release's wiring wrote its own copy of the password into every Arr's
  # client. Both credential fields are now owned as empty, so the Job clears the
  # stored copy. Measured the only way an API allows: put a password back through
  # Sonarr's endpoint, run the Job, read the client again.
  log "an upgraded box: the Arr's stored qBittorrent password is cleared"
  sonarr_key=$($K -n "$NS" get secret s5n-keys -o jsonpath='{.data.sonarr-apikey}' 2>/dev/null | base64 -d || true)
  [ -n "$sonarr_key" ] || { echo "the release Secret has no sonarr API key"; fail=1; }
  $K -n "$NS" exec sonarr-0 -- curl -s -H "X-Api-Key: ${sonarr_key}" \
    "http://localhost:8989/sonarr/api/v3/downloadclient" >"$WORK/sonarr-before-upgrade.json" 2>/dev/null || true
  sonarr_client_id=$(python3 - "$WORK/sonarr-before-upgrade.json" "$WORK/sonarr-with-password.json" <<'PYSEED'
import json, sys
clients = json.load(open(sys.argv[1], encoding="utf-8"))
qbit = [c for c in clients if str(c.get("implementation", "")).lower() == "qbittorrent"]
if len(qbit) != 1:
    sys.exit("sonarr holds %d qBittorrent clients, want 1" % len(qbit))
body = qbit[0]
for field in body.get("fields") or []:
    if field.get("name") == "username":
        field["value"] = "admin"
    if field.get("name") == "password":
        field["value"] = "left-over-password"
with open(sys.argv[2], "w", encoding="utf-8") as out:
    json.dump(body, out)
print(body.get("id", ""))
PYSEED
  ) || true
  [ -n "$sonarr_client_id" ] || { echo "could not read Sonarr's qBittorrent client id"; fail=1; }
  seeded=$($K -n "$NS" exec -i sonarr-0 -- curl -s -o /dev/null -w '%{http_code}' \
    -X PUT -H "X-Api-Key: ${sonarr_key}" -H 'Content-Type: application/json' \
    --data-binary @- "http://localhost:8989/sonarr/api/v3/downloadclient/${sonarr_client_id}?forceSave=true" \
    2>/dev/null <"$WORK/sonarr-with-password.json" || true)
  echo "  PUT the previous release's credentials back into Sonarr's client ${sonarr_client_id}: ${seeded}"
  # Sonarr answers 202 Accepted on a download client PUT, not 200.
  case "$seeded" in
    200 | 201 | 202 | 204) ;;
    *) echo "Sonarr refused the seeded download client: ${seeded}"; fail=1 ;;
  esac

  # What the Arr answers for a set privacy field, so the empty form after the Job means something.
  $K -n "$NS" exec sonarr-0 -- curl -s -H "X-Api-Key: ${sonarr_key}" \
    "http://localhost:8989/sonarr/api/v3/downloadclient" >"$WORK/sonarr-seeded.json" 2>/dev/null || true
  python3 - "$WORK/sonarr-seeded.json" <<'PYSEEDREAD' || fail=1
import json, sys
clients = json.load(open(sys.argv[1], encoding="utf-8"))
qbit = [c for c in clients if str(c.get("implementation", "")).lower() == "qbittorrent"]
fields = {f.get("name"): f.get("value") for f in (qbit[0].get("fields") or [])} if qbit else {}
print("  Sonarr's client with the password set: username %r, password %r"
      % (fields.get("username"), fields.get("password")))
if not fields.get("password"):
    sys.exit("the seeded password did not take: the Arr answers %r" % (fields.get("password"),))
PYSEEDREAD

  rerun_wiring "$WORK/rerun-upgrade.txt" || fail=1
  upgrade_detail=$(status_field "[s['detail'] for s in d['steps'] if s['name']=='sonarr/downloadclient'][0]" 2>/dev/null || echo missing)
  echo "  sonarr/downloadclient after the upgrade run: ${upgrade_detail}"
  [ "$upgrade_detail" = updated ] ||
    { echo "the Job did not rewrite the Arr's download client: the stored password was left in place"; fail=1; }

  $K -n "$NS" exec sonarr-0 -- curl -s -H "X-Api-Key: ${sonarr_key}" \
    "http://localhost:8989/sonarr/api/v3/downloadclient" >"$WORK/sonarr-after-upgrade.json" 2>/dev/null || true
  # A set password comes back as its mask and an empty one as empty: no plaintext is left.
  if python3 - "$WORK/sonarr-after-upgrade.json" <<'PYCHECK'
import json, sys
clients = json.load(open(sys.argv[1], encoding="utf-8"))
qbit = [c for c in clients if str(c.get("implementation", "")).lower() == "qbittorrent"]
if len(qbit) != 1:
    sys.exit("sonarr holds %d qBittorrent clients, want 1" % len(qbit))
fields = {f.get("name"): f.get("value") for f in qbit[0].get("fields") or []}
password = fields.get("password")
print("  Sonarr's client after the upgrade: username %r, password %r"
      % (fields.get("username"), password))
if fields.get("username") or password not in (None, ""):
    print("  Sonarr still holds a credential: the Job's empty owned fields did not reach it")
    sys.exit(1)
sys.exit(0)
PYCHECK
  then :; else fail=1; fi

  # ---- the no-DNS card, then the move to an issued certificate --------------
  # Run 1 had no DNS answers: configure installed self-signed certificates and its final
  # card said per host that the name has no record and a re-run moves it.
  log "the no-DNS final card names every host and its record"
  cert=$(host_cert "$DOMAIN")
  app_cert=$(host_cert "$SEERR_HOST")
  # Every name this scenario installs for, and each one's Certificate. The move to
  # ACME is asserted on all of them: a name left out of the cluster's DNS never
  # issues, and the install stays green while it serves its self-signed one.
  hosts=("$DOMAIN" "$PLEX_HOST" "$SEERR_HOST" "$PBH_HOST" "$JELLYFIN_HOST")
  certs=()
  for host in "${hosts[@]}"; do certs+=("$(host_cert "$host")"); done
  # What the run leaves: one to-finish block, a row per thing, and the command that clears it.
  rows_of "$WORK/bootstrap1.txt" >"$WORK/bootstrap1-rows.txt"
  grep -qxF "! to finish" "$WORK/bootstrap1.txt" ||
    { echo "the run left no to-finish block:"; tail -6 "$WORK/bootstrap1.txt"; fail=1; }
  no_dns_lines=$(grep -c "add a DNS record for" "$WORK/bootstrap1-rows.txt" || true)
  [ "$no_dns_lines" = 1 ] ||
    { echo "the final card prints ${no_dns_lines:-no} no-DNS rows, want one naming every host:";
      grep "DNS record" "$WORK/bootstrap1.txt" || true; fail=1; }
  no_dns_line=$(grep "add a DNS record for" "$WORK/bootstrap1-rows.txt" | head -1 || true)
  for host in "${hosts[@]}"; do
    case "$no_dns_line" in
      *"$host"*) ;;
      *) echo "the one no-DNS row does not name ${host}: ${no_dns_line}"; fail=1 ;;
    esac
  done
  case "$no_dns_line" in
    *"box configure"*) ;;
    *) echo "the no-DNS row does not name the command that moves them: ${no_dns_line}"; fail=1 ;;
  esac
  $K -n s5n-gateway wait --for=condition=Ready "certificate/$app_cert" --timeout=120s ||
    { echo "the app host's self-signed Certificate never became Ready"; fail=1; }
  [ "$($K -n s5n-gateway get certificate "$app_cert" -o jsonpath='{.spec.issuerRef.name}')" = s5n-selfsigned ] ||
    { echo "the app host's Certificate is not self-signed on a box with no records"; fail=1; }
  old_serial=$(tls_serial "$cert")
  old_app_serial=$(tls_serial "$app_cert")
  echo "  self-signed serials: ${DOMAIN} ${old_serial}, ${SEERR_HOST} ${old_app_serial}"
  # The serial every name holds before the move, so the assertion after is per name.
  : >"$WORK/serials-before.txt"
  for name in "${certs[@]}"; do printf '%s %s\n' "$name" "$(tls_serial "$name")" >>"$WORK/serials-before.txt"; done

  # --dns-file is the test's own answer for the host's resolver: one file for every
  # name, a public address, so configure's rule (public answer -> Let's Encrypt) has
  # something real to decide on. Pebble and cert-manager resolve through CoreDNS.
  log "a record exists: configure again moves the same hosts to Let's Encrypt"
  cat >"$WORK/dns" <<EOF
192.0.2.10 ${DOMAIN} ${PLEX_HOST} ${SEERR_HOST} ${PBH_HOST} ${JELLYFIN_HOST}
EOF
  install_pebble
  [ "$fail" = 0 ] || return 0
  # Pebble's root is this scenario's anchor: an ACME Secret carries no ca.crt.
  CA_ARGS=(--ca-file "$WORK/pebble-root.pem")
  # Every name the install serves: one missing from CoreDNS never validates.
  patch_coredns "$lb_addr" "${hosts[@]}" ||
    { echo "could not patch CoreDNS for the box's names"; fail=1; }
  ACME_ARGS=(--acme-server "https://pebble.pebble.svc:14000/dir")
  DNS_ARGS=(--dns-file "$WORK/dns")
  log "box bootstrap: the names answer now, so the same certificates are issued"
  if bootstrap "$WORK/bootstrap3.txt"; then
    cat "$WORK/bootstrap3.txt"
  else
    cat "$WORK/bootstrap3.txt"; fail=1
  fi
  # One row for the names the move is about: all five resolve to one address.
  grep -qE "^· certificates +Let's Encrypt for 5 hosts · resolves to 192\.0\.2\.10$" "$WORK/bootstrap3.txt" ||
    { echo "configure did not move the box's names to Let's Encrypt";
      grep -E "^· (certificates|[a-z.]+ +Let's)" "$WORK/bootstrap3.txt" | head -3; fail=1; }
  if grep -qE "add a DNS record for" "$WORK/bootstrap3.txt"; then
    echo "the card still says a name has no record after the record was added"
    fail=1
  fi
  # Every name the move re-issued, not two: Ready means Ready for the current
  # generation (a previous certificate's Ready made this look done once), and the
  # serial is polled because issuance is asynchronous.
  for name in "${certs[@]}"; do
    got=$($K -n s5n-gateway get certificate "$name" -o jsonpath='{.spec.issuerRef.name}')
    [ "$got" = s5n-letsencrypt ] || { echo "${name} still names issuer ${got}"; fail=1; }
    was=$(awk -v n="$name" '$1 == n {print $2}' "$WORK/serials-before.txt")
    new_serial=""
    for _ in $(seq 1 60); do
      new_serial=$(tls_serial "$name")
      [ -n "$new_serial" ] && [ "$new_serial" != "$was" ] && break
      sleep 2
    done
    echo "  ${name}: serial ${was} -> ${new_serial:-none}"
    if [ -z "$new_serial" ] || [ "$new_serial" = "$was" ]; then
      echo "the certificate ${name} serves was not re-issued: the name has no answer in the cluster's DNS, so its challenge cannot validate"
      fail=1
      continue
    fi
    $K -n s5n-gateway wait --for=condition=Ready "certificate/$name" --timeout=60s ||
      { echo "${name} was re-issued but is not Ready"; fail=1; }
  done

  # --ca-file is the anchor's only source: an ACME Secret carries no ca.crt.
  same_cert "$($K -n "$NS" get configmap s5n-host-ca -o jsonpath='{.data.ca\.crt}' 2>/dev/null || true)" \
    "$(cat "$WORK/pebble-root.pem")" ||
    { echo "the anchor after the move is not the one --ca-file gave"; fail=1; }

  # --ca-file is the same writer with another source, for the one mode with nothing
  # to copy. A configure run without the flag takes the ConfigMap away again, so the flag
  # feeds the product path rather than adding a test-only one.
  $K -n "$NS" delete configmap s5n-host-ca --ignore-not-found >/dev/null
  log "box configure --ca-file: an ACME host's anchor comes from the file"
  started=$(date +%s)
  if configure "$WORK/configure-ca.txt" --ca-file "$WORK/pebble-root.pem"; then
    grep -qE "^✓ host CA +written +box's root certificate$" "$WORK/configure-ca.txt" ||
      { echo "box did not report writing the anchor from --ca-file"; cat "$WORK/configure-ca.txt"; fail=1; }
  else
    cat "$WORK/configure-ca.txt"; fail=1
  fi
  configure_took "with --ca-file" $(( $(date +%s) - started ))
  same_cert "$($K -n "$NS" get configmap s5n-host-ca -o jsonpath='{.data.ca\.crt}' 2>/dev/null || true)" \
    "$(cat "$WORK/pebble-root.pem")" ||
    { echo "--ca-file did not reach ${NS}/s5n-host-ca"; fail=1; }
  log "box configure: an ACME host's anchor goes again"
  # Without the dev flag: a public host carries no anchor.
  CA_ARGS=()
  started=$(date +%s)
  if configure "$WORK/configure-noca.txt"; then :; else cat "$WORK/configure-noca.txt"; fail=1; fi
  configure_took "without --ca-file" $(( $(date +%s) - started ))
  if $K -n "$NS" get configmap s5n-host-ca >/dev/null 2>&1; then
    echo "the anchor survived a configure run without --ca-file on an ACME host"; fail=1
  fi
  https_code=$(https_get "$lb_addr" /sonarr/ping "$WORK/pebble-root.pem")
  echo "  HTTPS ${DOMAIN}/sonarr/ping with Pebble's CA: ${https_code}"
  [ "$https_code" = 200 ] || { echo "HTTPS did not answer 200 with Pebble's CA after the move"; fail=1; }
  seerr_https=$(curl -sS -L -o /dev/null -w '%{http_code}' \
    --resolve "${SEERR_HOST}:443:${lb_addr}" --cacert "$WORK/pebble-root.pem" \
    "https://${SEERR_HOST}/" 2>/dev/null || true)
  echo "  HTTPS ${SEERR_HOST}/ with Pebble's CA (following Seerr's redirect): ${seerr_https}"
  [ "$seerr_https" = 200 ] || { echo "the app host did not serve the issued certificate"; fail=1; }

  # The holder Service was this scenario's setup, not part of the install.
  $K delete namespace port-holder --wait=false >/dev/null 2>&1 || true
}

