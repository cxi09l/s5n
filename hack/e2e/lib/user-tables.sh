# shellcheck shell=bash
# Sourced by hack/e2e-box.sh at this point of the run; see its header.
# ---- the apps that own their user table --------------------------------------
# qui and autobrr hand out an API key only to a signed-in session, so the chart
# generates a password, each init container writes it in, and the Job signs in with
# it. A receipt is the Job's own word, so these read the apps back through their APIs.

# port_forward opens an API-server tunnel to one app pod and leaves it in PF_PORT
# (process in PF_PID) -- the only way to ask these apps directly: their ingress policy
# admits the Gateway and the Job alone, and the Job's image is distroless. The tunnel
# arrives on 127.0.0.1, which curl treats as a secure context, so qui's Secure cookie
# is replayed as the Job replays it.
port_forward() { # port_forward <pod> <container-port>
  local pod=$1 port=$2 i
  PF_PORT=$(python3 -c 'import socket
s = socket.socket(); s.bind(("127.0.0.1", 0)); print(s.getsockname()[1]); s.close()')
  $K -n "$NS" port-forward "pod/${pod}" "${PF_PORT}:${port}" >"$WORK/pf-${pod}.log" 2>&1 &
  PF_PID=$!
  for i in $(seq 1 30); do
    if curl -sS -o /dev/null --max-time 2 "http://127.0.0.1:${PF_PORT}/" 2>/dev/null; then
      return 0
    fi
    sleep 1
  done
  echo "port-forward to ${pod}:${port} never answered"
  sed 's/^/    /' "$WORK/pf-${pod}.log" 2>/dev/null || true
  return 1
}

port_forward_stop() {
  kill "$PF_PID" 2>/dev/null || true
  wait "$PF_PID" 2>/dev/null || true
}

# assert_torrent_port <step> [the port a re-run must still have]
#
# box picks the torrent port at configure from the band the API server does not
# assign by itself (Kubernetes' ServiceNodePortStaticSubrange: dynamic
# allocation starts at the top of the range and only spills into this band once
# that is full), records it in the grant, and the chart hands the same number to
# the peers Service and to qBittorrent. A fixed port in the upper part of the
# range -- the chart's own 31111 -- is one any Service asking for "any free
# port" can win first, and then every apply of this seedbox fails on the peers
# Service. So the four things asserted here are: the grant has a port in the
# band, the Service forwards it, nothing else holds it, and the app announces it.
# shellcheck disable=SC2034 # read by another file of the run (hack/e2e-box.sh sources them all)
assert_torrent_port() { # assert_torrent_port <step> [expected]
  local step=$1 want=${2:-} port svc_port listen_port others password code
  port=$(python3 - "$WORK/grant.yaml" <<'PY'
import sys, yaml
grant = yaml.safe_load(open(sys.argv[1])) or {}
torrent = (grant.get("apps") or {}).get("qbittorrent", {}).get("torrent") or {}
print(torrent.get("port", ""))
PY
  ) || true
  echo "  ${step}: the grant's torrent port is ${port:-absent}"
  case "$port" in
    ''|*[!0-9]*) echo "the grant records no torrent port"; fail=1; return 0 ;;
  esac
  if [ "$port" -lt 30000 ] || [ "$port" -gt 30085 ]; then
    echo "the torrent port ${port} is outside the band box picks from (30000-30085)"; fail=1
  fi
  if [ -n "$want" ] && [ "$port" != "$want" ]; then
    echo "the torrent port moved from ${want} to ${port}"; fail=1
  fi
  TORRENT_PORT=$port
  svc_port=$($K -n "$NS" get service qbittorrent-peers -o jsonpath='{.spec.ports[0].nodePort}' 2>/dev/null || true)
  echo "  ${step}: the peers Service is on ${svc_port}"
  [ "$svc_port" = "$port" ] ||
    { echo "the peers Service is on ${svc_port}, the grant says ${port}"; fail=1; }
  # Nothing else in the cluster holds it: the collision this decision exists for.
  others=$($K get services --all-namespaces -o json | python3 -c '
import json, sys
port, ns, name = sys.argv[1], sys.argv[2], sys.argv[3]
for svc in json.load(sys.stdin)["items"]:
    meta = svc["metadata"]
    if meta["namespace"] == ns and meta["name"] == name:
        continue
    if any(str(p.get("nodePort", "")) == port for p in svc["spec"].get("ports") or []):
        print(meta["namespace"] + "/" + meta["name"])
' "$port" "$NS" qbittorrent-peers || true)
  [ -z "$others" ] ||
    { echo "the torrent port ${port} is also held by ${others}"; fail=1; }
  # The chart hands the value to both sides, but only qBittorrent's own answer proves it took.
  password=$($K -n "$NS" get secret s5n-keys -o jsonpath='{.data.qbittorrent-password}' 2>/dev/null | base64 -d || true)
  if [ -z "$password" ]; then
    echo "the release Secret holds no qBittorrent password"; fail=1; return 0
  fi
  port_forward qbittorrent-0 8080 || { fail=1; return 0; }
  : >"$WORK/qbt-port.jar"
  code=$(curl -sS -o /dev/null -w '%{http_code}' --max-time 15 -c "$WORK/qbt-port.jar" \
    --data-urlencode "username=admin" --data-urlencode "password=${password}" \
    "http://127.0.0.1:${PF_PORT}/api/v2/auth/login" || true)
  listen_port=""
  # Any 2xx is a sign-in: qBittorrent 5 answers 204 with no body.
  case "$code" in
    2??)
      listen_port=$(curl -sS --max-time 15 -b "$WORK/qbt-port.jar" \
        "http://127.0.0.1:${PF_PORT}/api/v2/app/preferences" 2>/dev/null |
        python3 -c 'import json,sys; print(json.load(sys.stdin).get("listen_port",""))' 2>/dev/null || true)
      ;;
    *)
      echo "qBittorrent's API answered ${code:-nothing} to its own password"
      ;;
  esac
  port_forward_stop
  echo "  ${step}: qBittorrent listens on ${listen_port:-unknown}"
  [ "$listen_port" = "$port" ] ||
    { echo "qBittorrent listens on ${listen_port:-unknown}, the grant says ${port}"; fail=1; }
}

# qui_session signs in and leaves QUI_LOGIN_CODE and the raw cookie, captured because qui's
# is Secure and a jar would refuse it over http://.
# shellcheck disable=SC2034 # read by another file of the run (hack/e2e-box.sh sources them all)
qui_session() { # qui_session <base-url>
  local base=$1
  : >"$WORK/qui-headers"
  QUI_LOGIN_CODE=$(curl -sS -o "$WORK/qui-login.json" -D "$WORK/qui-headers" -w '%{http_code}' \
    -X POST "http://127.0.0.1:${PF_PORT}${base}/api/auth/login" \
    -H 'Content-Type: application/json' \
    --data "{\"username\":\"${QUI_USER}\",\"password\":\"${QUI_PASSWORD}\"}" 2>/dev/null || true)
  QUI_COOKIE=$(sed -n 's/^[Ss]et-[Cc]ookie: *\([^;]*\);.*/\1/p' "$WORK/qui-headers" | head -1 || true)
  QUI_LOGIN_BODY=$(head -c 300 "$WORK/qui-login.json" 2>/dev/null || true)
}

# qui_change_password changes the account as its settings page does: a PUT
# (internal/api/server.go:502), not a POST.
qui_change_password() { # qui_change_password <base-url> <current> <new>
  local base=$1 current=$2 next=$3
  curl -sS -o "$WORK/qui-change.json" -w '%{http_code}' \
    -X PUT "http://127.0.0.1:${PF_PORT}${base}/api/auth/change-password" \
    -H "Cookie: ${QUI_COOKIE}" -H 'X-Requested-With: XMLHttpRequest' \
    -H 'Content-Type: application/json' \
    --data "{\"currentPassword\":\"${current}\",\"newPassword\":\"${next}\"}" 2>/dev/null || true
}

# autobrr_session signs in with a cookie jar, its cookie not being Secure.
# shellcheck disable=SC2034 # read by another file of the run (hack/e2e-box.sh sources them all)
autobrr_session() { # autobrr_session <base-url> <jar>
  local base=$1 jar=$2
  AUTOBRR_LOGIN_CODE=$(curl -sS -c "$jar" -o /dev/null -w '%{http_code}' \
    -X POST "http://127.0.0.1:${PF_PORT}${base}/api/auth/login" \
    -H 'Content-Type: application/json' \
    --data "{\"username\":\"${AUTOBRR_USER}\",\"password\":\"${AUTOBRR_PASSWORD}\"}" 2>/dev/null || true)
}

# rerun_wiring runs the release's wiring Job again without moving the release: a helm
# upgrade would leave the release "failed" on a failing hook, and box refuses such a
# release, which would hide the rest of the run behind it.
# shellcheck disable=SC2034 # read by another file of the run (hack/e2e-box.sh sources them all)
rerun_wiring() { # rerun_wiring <output file>
  $K -n "$NS" delete job s5n-wiring-rerun --ignore-not-found >/dev/null 2>&1 || true
  $K -n "$NS" get job s5n-wiring -o json |
    python3 -c 'import json, sys
job = json.loads(sys.stdin.read())
meta = {"name": "s5n-wiring-rerun", "namespace": job["metadata"]["namespace"]}
if job["metadata"].get("labels"):
    meta["labels"] = job["metadata"]["labels"]
out = {"apiVersion": "batch/v1", "kind": "Job", "metadata": meta, "spec": job["spec"]}
# The selector belongs to the controller, so a copied Job drops it.
out["spec"].pop("selector", None)
# And the identity the controller writes into the template labels, refused twice.
for k in ("batch.kubernetes.io/controller-uid", "controller-uid",
          "batch.kubernetes.io/job-name", "job-name"):
    out["spec"]["template"]["metadata"]["labels"].pop(k, None)
print(json.dumps(out))' 2>/dev/null >"$1.json" || true
  if ! $K -n "$NS" apply -f "$1.json" >>"$1" 2>&1; then
    echo "could not create the re-run Job:"; tail -5 "$1"
    return 1
  fi
  # Complete *or* Failed: the changed-password case is deliberately a failing run.
  local i state
  for i in $(seq 1 150); do
    state=$($K -n "$NS" get job s5n-wiring-rerun \
      -o jsonpath='{.status.conditions[?(@.type=="Complete")].status}{.status.conditions[?(@.type=="Failed")].status}' \
      2>/dev/null || true)
    case "$state" in
      True* | *True) break ;;
    esac
    sleep 2
  done
  echo "s5n-wiring-rerun finished: ${state:-no condition}" >>"$1"
}

