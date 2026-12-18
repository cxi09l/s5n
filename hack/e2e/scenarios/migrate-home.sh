# shellcheck shell=bash
# Sourced by hack/e2e-box.sh at this point of the run; see its header.
# ---- scenario: migrate-home ------------------------------------------------
# A Syncthing whose folders live in its home, with that home on another filesystem
# from the data root. A folder moves only by a rename, so apply refuses before it
# moves anything and prints the mkdir and mv that do it; the run after the operator
# follows them finishes and the box serves the folder. The home is a directory on
# this host's tmpfs, mounted into box's container at the same path, so the scenario
# needs no mount of root's. The source runs at 0 replicas and its configs are
# written by hand: what a stopped source leaves is all discovery reads.
# shellcheck disable=SC2034 # read by another file of the run (hack/e2e-box.sh sources them all)
migrate_home_box() {
  local src="$WORK/hostfs/legacy" puid pgid folder file command snapshot revision state
  local sync_home before after home_report
  puid=$(id -u)
  pgid=$(id -g)
  DATA_PATH="$src/var/data"
  CONFIG_PATH="$WORK/hostfs/config"
  # /dev/shm is a tmpfs on the host and on every Linux runner, and a filesystem the
  # data root is not.
  MIGRATE_HOME_TMP=$(mktemp -d /dev/shm/s5n-e2e-home-XXXXXX)
  sync_home="$MIGRATE_HOME_TMP/syncthing"
  BOX_ROOT_EXTRA_MOUNT=$MIGRATE_HOME_TMP

  BOX_TMP="$WORK/box-tmp"
  rm -rf "$BOX_TMP"
  mkdir -p "$BOX_TMP"
  chmod 700 "$BOX_TMP"
  BOX_ROOT_TMPFS=64m
  mkdir -p "$WORK/boxroot"
  cp "$WORK/box" "$WORK/boxroot/box" || { echo "could not stage box for the root runs"; fail=1; return 0; }
  printf 'FROM scratch\nCOPY box /box\n' >"$WORK/boxroot/Dockerfile"
  docker build -q -t "$BOX_ROOT_IMAGE" "$WORK/boxroot" >/dev/null || {
    echo "could not build the image box runs in as root"; fail=1; return 0; }

  log "the source install's host tree: the configs on the data root, the Syncthing home on a tmpfs"
  docker exec "${CLUSTER}-control-plane" bash -c "
    rm -rf '$CONFIG_PATH' '$WORK/hostfs/data'
    mkdir -p '$CONFIG_PATH'
    chown -R '${puid}:${pgid}' '$WORK/hostfs'"
  mkdir -p "$src/var/data/qbittorrent/qBittorrent" "$src/var/data/Downloads" \
    "$src/var/data/library/Synced" "$sync_home/config" "$sync_home/Ace" "$sync_home/Switch Games"
  cat >"$src/var/data/qbittorrent/qBittorrent/qBittorrent.conf" <<'EOF'
[BitTorrent]
Session\DefaultSavePath=/downloads

[WebUI]
Port=8080
EOF
  # A folder in the home, stored the way the image writes one, and a second whose
  # name holds a space: the refusal's mv has to quote it.
  cat >"$sync_home/config/config.xml" <<'EOF'
<?xml version="1.0" encoding="utf-8"?>
<configuration version="52">
    <gui enabled="true" tls="false">
        <address>0.0.0.0:8384</address>
        <apikey>0123456789abcdef0123456789abcdef</apikey>
    </gui>
    <folder id="ace" label="Ace" path="~/Ace" type="sendreceive"></folder>
    <folder id="switch" label="Switch Games" path="/var/syncthing/Switch Games" type="sendreceive"></folder>
</configuration>
EOF
  printf 'the device certificate\n' >"$sync_home/config/cert.pem"
  printf 'the device key\n' >"$sync_home/config/key.pem"
  printf 'a folder kept in the source home\n' >"$sync_home/Ace/ace.txt"
  printf 'a folder whose name holds a space\n' >"$sync_home/Switch Games/switch.txt"
  printf 'the source library\n' >"$src/var/data/library/Synced/synced.txt"
  chown -R "${puid}:${pgid}" "$MIGRATE_HOME_TMP"

  # The source install: the objects discovery reads, at 0 replicas, so no image of
  # the source's is pulled. qBittorrent's mount beside the downloads names the
  # library, and the Syncthing home is the tmpfs.
  cat >"$WORK/source-manifests.yaml" <<EOF
apiVersion: v1
kind: Namespace
metadata:
  name: ${MIGRATE_LEGACY_NS}
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: qbittorrent
  namespace: ${MIGRATE_LEGACY_NS}
spec:
  replicas: 0
  selector:
    matchLabels:
      app: qbittorrent
  template:
    metadata:
      labels:
        app: qbittorrent
    spec:
      securityContext:
        runAsUser: ${puid}
        runAsGroup: ${pgid}
        fsGroup: ${pgid}
      containers:
        - name: qbittorrent
          image: $(chart_image qbittorrent)
          ports:
            - name: http
              containerPort: 8080
          volumeMounts:
            - name: config
              mountPath: /config
            - name: downloads
              mountPath: /downloads
            - name: library
              mountPath: /library
      volumes:
        - name: config
          hostPath:
            path: ${src}/var/data/qbittorrent
            type: Directory
        - name: downloads
          hostPath:
            path: ${src}/var/data/Downloads
            type: Directory
        - name: library
          hostPath:
            path: ${src}/var/data/library
            type: Directory
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: syncthing
  namespace: ${MIGRATE_LEGACY_NS}
spec:
  replicas: 0
  selector:
    matchLabels:
      app: syncthing
  template:
    metadata:
      labels:
        app: syncthing
    spec:
      securityContext:
        runAsUser: ${puid}
        runAsGroup: ${pgid}
        fsGroup: ${pgid}
      containers:
        - name: syncthing
          image: $(chart_image syncthing)
          ports:
            - name: http
              containerPort: 8384
          volumeMounts:
            - name: config
              mountPath: /var/syncthing
      volumes:
        - name: config
          hostPath:
            path: ${sync_home}
            type: Directory
EOF
  log "the source install: two workloads at 0 replicas, in namespace ${MIGRATE_LEGACY_NS}"
  if ! $K apply -f "$WORK/source-manifests.yaml" >"$WORK/source-apply.txt" 2>&1; then
    cat "$WORK/source-apply.txt"; fail=1; return 0
  fi

  snapshot="$WORK/final.tar.gz"
  log "box migrate cutover --replace-cluster: the final snapshot with the home on the tmpfs"
  if ! box_migrate migrate cutover --replace-cluster --yes --no-prior-discover --out "$snapshot" \
    --kubeconfig "$WORK/kubeconfig" --namespace "$MIGRATE_LEGACY_NS" --root / \
    --chart-repo "$CHART_REPO" --chart-releases "$CHART_RELEASES" --chart-version "$CHART_VERSION" \
    --values "$WORK/values.yaml" --grant "$WORK/grant.yaml" \
    --record "$WORK/cluster.yaml" >"$WORK/cutover.txt" 2>&1; then
    cat "$WORK/cutover.txt"; fail=1; return 0
  fi
  cat "$WORK/cutover.txt"
  [ -f "$snapshot" ] || { echo "cutover took no final snapshot at ${snapshot}"; fail=1; return 0; }
  tar -xzOf "$snapshot" plan.yaml >"$WORK/plan.yaml" 2>/dev/null ||
    { echo "the snapshot holds no plan.yaml"; fail=1; return 0; }
  grep -qF "homeHost: ${sync_home}" "$WORK/plan.yaml" ||
    { echo "the plan does not name the source's home on the tmpfs"; grep -n "home" "$WORK/plan.yaml" | head -5; fail=1; }
  grep -qF -- "- from: /var/syncthing/Switch Games" "$WORK/plan.yaml" ||
    { echo "the plan has no rule for the folder stored under the home"; fail=1; }
  [ "$fail" = 0 ] || return 0

  # ---- a fresh cluster, with box's roots bound in --------------------------
  log "deleting the source cluster (the host directories stay) and creating a fresh one"
  $KIND delete cluster --name "$CLUSTER" >/dev/null
  $KIND create cluster --name "$CLUSTER" --config "$KIND_CONFIG" --wait 120s
  $KIND load docker-image --name "$CLUSTER" "$IMAGE" "$PREP_IMAGE" >/dev/null
  $KIND get kubeconfig --name "$CLUSTER" >"$WORK/kubeconfig"
  # The login's state directory is on this node's filesystem, new a minute ago.
  docker exec -i "${CLUSTER}-control-plane" bash -c '
    mkdir -p /var/lib/s5n/authelia
    cat >/var/lib/s5n/authelia/users_database.yml
    chown -R 65532:65532 /var/lib/s5n/authelia
    chmod 700 /var/lib/s5n/authelia
    chmod 600 /var/lib/s5n/authelia/users_database.yml
  ' <"$WORK/users_database.yml"
  # What `box configure` creates: the config root, owned by the seedbox's user.
  node_root "$CLUSTER" "chown '$puid:$pgid' '$CONFIG_PATH'" || {
    echo "could not give the config root to ${puid}:${pgid}"; fail=1; return 0; }
  for d in "$DATA_PATH/downloads" "$DATA_PATH/media"; do
    if [ -e "$d" ]; then
      echo "${d} exists before the install: the source is not in the layout migrate expects"; fail=1
    fi
  done
  [ "$fail" = 0 ] || return 0

  MIGRATE_UNITS="$WORK/migrate-units"
  apply_home() { # apply_home <transcript>
    box_root "$CLUSTER" migrate apply "$snapshot" --yes --host-guard-plan-only \
      --chart-repo "$CHART_REPO" --chart-releases "$CHART_RELEASES" --chart-version "$CHART_VERSION" \
      --grant "$WORK/grant.yaml" --values "$WORK/values.yaml" \
      --kubeconfig "$WORK/kubeconfig" --record "$WORK/cluster.yaml" \
      --domain "$DOMAIN" --login "$LOGIN" --password-file "$WORK/authelia-password" \
      --config-path "$CONFIG_PATH" --box-namespace "$NS" --paths-in-node --unit-dir "$MIGRATE_UNITS" \
      >"$1" 2>&1
  }

  # ---- the refusal: a folder on another filesystem than the data root -----
  log "box migrate apply with the home on another filesystem: it stops before moving anything"
  if apply_home "$WORK/apply-refused.txt"; then
    cat "$WORK/apply-refused.txt"
    echo "the migration moved a folder across filesystems instead of refusing"
    fail=1; return 0
  fi
  cat "$WORK/apply-refused.txt"
  for want in 'different filesystems' \
              "mkdir -p '${DATA_PATH}/sync'" \
              "mv '${sync_home}/Switch Games' '${DATA_PATH}/sync/Switch Games'"; do
    grep -qF "$want" "$WORK/apply-refused.txt" ||
      { echo "the refusal does not print ${want}:"; grep -n 'mv \|mkdir' "$WORK/apply-refused.txt" | head -5; fail=1; }
  done
  for pair in "Ace|ace.txt" "Switch Games|switch.txt"; do
    IFS='|' read -r folder file <<<"$pair"
    [ -f "${sync_home}/${folder}/${file}" ] ||
      { echo "the refused run moved ${sync_home}/${folder}: its file is not there"; fail=1; }
  done
  if [ -e "${DATA_PATH}/sync" ]; then
    echo "${DATA_PATH}/sync exists after a refused run: it moved something"; fail=1
  fi
  [ "$(helm_revision "$NS")" = 0 ] ||
    { echo "the refused run installed a release: it stopped after the install, not before"; fail=1; }
  [ "$fail" = 0 ] || return 0

  # ---- the operator's move, then the run that finishes --------------------
  log "the operator runs the commands the refusal printed, then the migration again"
  grep -E '^ *\$ (mkdir -p|mv) ' "$WORK/apply-refused.txt" | sed 's/^ *\$ //' >"$WORK/apply-commands.sh"
  cat "$WORK/apply-commands.sh"
  while IFS= read -r command; do eval "$command"; done <"$WORK/apply-commands.sh"
  for folder in Ace "Switch Games"; do
    [ -d "${DATA_PATH}/sync/${folder}" ] ||
      { echo "the printed commands did not put ${folder} at ${DATA_PATH}/sync/${folder}"; fail=1; }
    [ ! -e "${sync_home}/${folder}" ] ||
      { echo "${sync_home}/${folder} is still there: the operator's mv left the source's directory"; fail=1; }
  done
  [ "$fail" = 0 ] || return 0

  if ! apply_home "$WORK/apply-home.txt"; then
    cat "$WORK/apply-home.txt"
    $K -n "$NS" get pods >&2 || true
    fail=1; return 0
  fi
  cat "$WORK/apply-home.txt"
  has_receipt "$WORK/apply-home.txt" ||
    { echo "the run after the operator's mv reported no healthy receipt"; fail=1; }
  migrate_assert_ready "$CTX" qbittorrent syncthing || { fail=1; return 0; }
  # The run's page names the folder it renamed out of the source's home in the
  # source's own spelling: `~` is the source image's home, not the box's.
  home_report="${snapshot%.tar.gz}-apply-report.txt"
  config_read "$CLUSTER" "$home_report" >"$WORK/home-report.txt" 2>/dev/null ||
    { echo "the run wrote no report beside ${snapshot}"; fail=1; return 0; }
  # shellcheck disable=SC2088 # the row prints the source's own ~ path, not this host's
  grep -qF "~/Ace → /data/sync/Ace" "$WORK/home-report.txt" ||
    { echo "the report does not name the folder it renamed out of the source's home in the source's own spelling:";
      grep -nE "folders|home|Ace" "$WORK/home-report.txt" | head -5; fail=1; }

  log "the box serves the folders the operator moved, and a second apply renames nothing"
  for pair in "Ace|ace.txt" "Switch Games|switch.txt"; do
    IFS='|' read -r folder file <<<"$pair"
    [ -f "${DATA_PATH}/sync/${folder}/${file}" ] ||
      { echo "${DATA_PATH}/sync/${folder}/${file} is not there: the box does not have the folder"; fail=1; }
    grep -qF "path=\"/data/sync/${folder}\"" "$CONFIG_PATH/syncthing/config.xml" ||
      { echo "${CONFIG_PATH}/syncthing/config.xml does not name /data/sync/${folder}"; fail=1; }
  done
  if grep -qF 'path="~' "$CONFIG_PATH/syncthing/config.xml"; then
    echo "${CONFIG_PATH}/syncthing/config.xml still stores a ~ path"; fail=1
  fi
  state=$(node_root "$CLUSTER" "cat $CONFIG_PATH/.box/migrate/*/state.json") || true
  for key in '"sync/Ace"' '"sync/Switch Games"'; do
    case "$state" in
      *"$key"*) ;;
      *) echo "the state record does not hold the rename ${key}:"; printf '%s\n' "$state" | head -20; fail=1 ;;
    esac
  done
  revision=$(helm_revision "$NS") || true
  before=$(node_root "$CLUSTER" "stat -c '%i %Y' '$DATA_PATH/sync' '$DATA_PATH/sync/Ace' '$DATA_PATH/sync/Switch Games'") || true
  if ! apply_home "$WORK/apply-again.txt"; then
    cat "$WORK/apply-again.txt"; fail=1; return 0
  fi
  grep -qF "s5n in ${NS}: the plan is already applied" "$WORK/apply-again.txt" ||
    { echo "a second run did not say the plan was already applied:"; grep -v '^$' "$WORK/apply-again.txt" | head -8; fail=1; }
  grep -qF "nothing to change" "$WORK/apply-again.txt" ||
    { echo "a second run wrote the release again"; fail=1; }
  [ "$(helm_revision "$NS")" = "$revision" ] ||
    { echo "a second run added Helm revision $(helm_revision "$NS")"; fail=1; }
  after=$(node_root "$CLUSTER" "stat -c '%i %Y' '$DATA_PATH/sync' '$DATA_PATH/sync/Ace' '$DATA_PATH/sync/Switch Games'") || true
  [ "$before" = "$after" ] ||
    { echo "a second run touched the folders the first one put in place"; fail=1; }
  echo "  syncthing: folders at ${DATA_PATH}/sync, and a second apply renamed nothing"
}

# cell_hook <app> <kind>: the function a cell calls for one app, when its file defines
# it (before_start, source, after_stop, check); a file that does not define it does
# nothing for that step.
cell_hook() { # cell_hook <app> <kind>
  local fn
  fn="e2e_app_$(printf '%s' "$1" | tr '-' '_')_$2"
  declare -F "$fn" >/dev/null || return 0
  "$fn"
}

# cell_values <app> <file>: the values block the app's own file says a cell switches it
# on with. Every file defines it, so a missing one is the layout's failure, not the
# driver's choice.
cell_values() { # cell_values <app> <file>
  local fn
  fn="e2e_app_$(printf '%s' "$1" | tr '-' '_')_values"
  declare -F "$fn" >/dev/null ||
    { echo "cell: ${fn} is not defined, and every app file defines it"; return 1; }
  "$fn" "$2"
}

