# shellcheck shell=bash
# Sourced by hack/e2e-box.sh at this point of the run; see its header.
# ---- scenario: migrate-keep ------------------------------------------------
# The same source install as `migrate`, but the source's cluster is kept: box
# installs onto it and adopts in place, the source's workloads stay at 0 replicas
# so scaling them back up is the rollback, and box never touches them.
#
# The cutover must: refuse unattended when nothing has read the source, keeping the
# read as a survey and naming `box migrate discover`; stop when an app the earlier
# read had is gone, and name it; list an app that came back as new and keep it; then
# install beside the source, rewrite configs in place, rename data rather than move
# it, keep the API keys and download-client ids, and write nothing on a second apply.
# shellcheck disable=SC2034 # read by another file of the run (hack/e2e-box.sh sources them all)
migrate_keep_box() {
  local src="$WORK/hostfs/legacy" puid pgid app instance folder port category key secret code
  local expected revision plex_repo plex_tag plex_digest pin snapshot kept started
  puid=$(id -u)
  pgid=$(id -g)
  DATA_PATH="$src/var/data"
  CONFIG_PATH="$WORK/hostfs/config"
  mkdir -p "$WORK/source"

  # The system's temporary directory this scenario gives box, empty at the end.
  BOX_TMP="$WORK/box-tmp"
  rm -rf "$BOX_TMP"
  mkdir -p "$BOX_TMP"
  chmod 700 "$BOX_TMP"

  pin=$(variant_pin plex) ||
    { echo "could not read the chart's plex pin from charts/s5n/variants.yaml"; fail=1; return 0; }
  read -r plex_repo plex_tag plex_digest <<<"$pin"
  MIGRATE_PLEX_IMAGE="${plex_repo}:${plex_tag}${plex_digest:+@${plex_digest}}"

  log "the source install's host tree under ${src}"
  # The preamble's box roots go, so the config root starts as empty as `box configure`
  # makes one, on a tree this user owns.
  docker exec "${CLUSTER}-control-plane" bash -c "
    rm -rf '$CONFIG_PATH' '$WORK/hostfs/data'
    mkdir -p '$CONFIG_PATH'
    chown -R '${puid}:${pgid}' '$WORK/hostfs'"
  mkdir -p "$src/var/data/qbittorrent" "$src/var/data/sonarr" "$src/var/data/${MIGRATE_RADARR_INSTANCE}" \
    "$src/var/data/${MIGRATE_SONARR_4K_INSTANCE}" "$src/var/data/${MIGRATE_RADARR_4K_INSTANCE}" \
    "$src/var/data/plex"
  for instance in $MIGRATE_ARRS; do
    arr_facts "$instance" || { fail=1; return 0; }
    folder=${ARR_FOLDER#/library/}
    mkdir -p "$src/var/data/Downloads/${ARR_DOWNLOAD}" "$src/var/data/library/${folder}"
    printf 's5n e2e: a downloaded file, and the import that is the same inode\n' \
      >"$src/var/data/Downloads/${ARR_DOWNLOAD}/${instance}.mkv"
    ln -f "$src/var/data/Downloads/${ARR_DOWNLOAD}/${instance}.mkv" \
      "$src/var/data/library/${folder}/${instance}.mkv"
  done
  for app in qbittorrent $MIGRATE_ARRS; do
    printf 's5n e2e: this config directory was the source install\n' >"$src/var/data/${app}/.s5n-e2e-source"
  done
  printf 's5n e2e: this config directory was the source install\n' >"$src/var/data/plex/.s5n-e2e-source"
  # An operator's script in a config directory is one that runs: its execute bit
  # is part of what the migration carries.
  migrate_seed_script "$src/var/data/qbittorrent"
  MIGRATE_QBIT_PASSWORD=$(openssl rand -hex 16)
  printf '%s' "$MIGRATE_QBIT_PASSWORD" >"$WORK/source/qbittorrent-password"
  chmod 600 "$WORK/source/qbittorrent-password"
  # A port this cluster can hold, so the install keeps it instead of picking one.
  migrate_legacy_conf "$src/var/data/qbittorrent/qBittorrent/qBittorrent.conf" "$MIGRATE_QBIT_PASSWORD" \
    "$MIGRATE_SOURCE_TORRENT_PORT" ||
    { echo "could not write the source qBittorrent's config"; fail=1; return 0; }

  grep -qF "containerPath: ${WORK}" "$KIND_CONFIG" ||
    { echo "the kind config has no mount for ${WORK}: the source's files would be inside the node only"; fail=1; return 0; }

  log "the source install: four apps over host directories, in namespace ${MIGRATE_LEGACY_NS}"
  migrate_source_manifests "$WORK/source-manifests.yaml" "$src" "$puid" "$pgid"
  if ! $K apply -f "$WORK/source-manifests.yaml" >"$WORK/source-apply.txt" 2>&1; then
    cat "$WORK/source-apply.txt"; fail=1; return 0
  fi
  for app in qbittorrent $MIGRATE_ARRS plex; do
    if ! $K -n "$MIGRATE_LEGACY_NS" rollout status "deployment/${app}" --timeout=300s; then
      echo "${app} never became ready in the source install"
      $K -n "$MIGRATE_LEGACY_NS" get pods
      fail=1; return 0
    fi
  done

  log "seeding the source through its own APIs: four Arrs, their root folders and one download client each"
  if ! migrate_source_qbittorrent "$WORK/source/qbittorrent-password"; then
    fail=1; return 0
  fi
  for instance in $MIGRATE_ARRS; do
    arr_facts "$instance" || { fail=1; return 0; }
    if ! migrate_source_arr "$instance" "$ARR_PORT" "$ARR_DOWNLOAD" "$ARR_FOLDER" \
      "$src/var/data/${instance}/config.xml" "$WORK/source/${instance}.key" \
      "$WORK/source/qbittorrent-password"; then
      echo "could not seed the source ${instance}"
      fail=1; return 0
    fi
    echo "  ${instance}: root folder ${ARR_FOLDER}, download category ${ARR_DOWNLOAD}, download client $(cat "$WORK/source/${instance}.client-id")"
  done
  [ "$fail" = 0 ] || return 0

  # The source stops with its workloads at 0: scaling them back up is the rollback.
  log "stopping the source, and keeping the cluster it runs on"
  $K -n "$MIGRATE_LEGACY_NS" scale deployment --all --replicas=0 >/dev/null
  for app in qbittorrent $MIGRATE_ARRS plex; do
    $K -n "$MIGRATE_LEGACY_NS" wait --for=delete pod -l "app=${app}" --timeout=180s >/dev/null 2>&1 || true
  done
  [ -f "$src/var/data/qbittorrent/qBittorrent/categories.json" ] ||
    { echo "the source qBittorrent wrote no categories.json: migrate would have no category paths to rewrite"; fail=1; }
  [ "$fail" = 0 ] || return 0
  migrate_source_plex_covers "$src/var/data/plex" || { fail=1; return 0; }

  # The timer's units land in a directory this run names: --unit-dir is
  # bootstrap's switch, and the keep path installs a box on this host.
  KEEP_UNITS="$WORK/keep-units"
  keep_cutover() { # keep_cutover <snapshot> <extra arg>...
    local out=$1
    shift
    box_migrate migrate cutover --yes --out "$out" \
      --kubeconfig "$WORK/kubeconfig" --namespace "$MIGRATE_LEGACY_NS" --root / \
      --chart-repo "$CHART_REPO" --chart-releases "$CHART_RELEASES" --chart-version "$CHART_VERSION" \
      --values "$WORK/values.yaml" --grant "$WORK/grant.yaml" \
      --record "$WORK/cluster.yaml" \
      --domain "$DOMAIN" --login "$LOGIN" --password-file "$WORK/authelia-password" \
      --config-path "$CONFIG_PATH" --box-namespace "$NS" --paths-in-node --unit-dir "$KEEP_UNITS" "$@"
  }

  # ---- the first read of a source nothing has read ------------------------
  # An app deleted before now is invisible to this read, so unattended box refuses,
  # lists what it found, keeps the read as a survey, and names discover.
  snapshot="$WORK/final-keep.tar.gz"
  log "cutover with no earlier read: refused, keeping its read and naming box migrate discover"
  if keep_cutover "$snapshot" >"$WORK/keep-first-read.txt" 2>&1; then
    echo "cutover took the final snapshot of a source nothing had read before"; fail=1; return 0
  fi
  cat "$WORK/keep-first-read.txt"
  for want in "this is the first read of this source" \
    "sonarr (from sonarr, in ${MIGRATE_LEGACY_NS})" \
    "invisible to this read" \
    "box migrate discover" \
    "--no-prior-discover"; do
    grep -qF -- "$want" "$WORK/keep-first-read.txt" ||
      { echo "the first-read refusal does not say '${want}'"; fail=1; }
  done
  [ -e "$snapshot" ] &&
    { echo "a refused cutover wrote the final snapshot ${snapshot}"; fail=1; }
  # The kept read is what the next cutover compares against.
  kept=$(find "$WORK" -maxdepth 1 -name 'migrate-*-survey.tar.gz' | head -1) || true
  if [ -z "${kept:-}" ] || [ ! -f "${kept:-}" ]; then
    echo "the first-read refusal kept no survey: nothing would be on record"; fail=1; return 0
  fi
  echo "  the read it kept: ${kept}"

  # ---- an app the read of record had, and this one cannot find -------------
  # A deleted Deployment is exactly what box cannot see, which is why a read of
  # record matters. The run stops naming it and keeps this read too.
  log "deleting the source's Radarr after a read of record: cutover stops naming it"
  $K -n "$MIGRATE_LEGACY_NS" get deployment "$MIGRATE_RADARR_INSTANCE" -o yaml >"$WORK/radarr-deployment.yaml" ||
    { echo "could not read the source's Radarr Deployment"; fail=1; return 0; }
  $K -n "$MIGRATE_LEGACY_NS" delete deployment "$MIGRATE_RADARR_INSTANCE" >/dev/null ||
    { echo "could not delete the source's Radarr Deployment"; fail=1; return 0; }
  before=$(find "$WORK" -maxdepth 1 -name 'migrate-*-survey.tar.gz' | wc -l) || true
  if keep_cutover "$snapshot" >"$WORK/keep-diff-stop.txt" 2>&1; then
    echo "cutover migrated a source that lost an app its earlier read had"; fail=1; return 0
  fi
  cat "$WORK/keep-diff-stop.txt"
  for want in "earlier read: " \
    "${MIGRATE_RADARR_INSTANCE} (it was ${MIGRATE_RADARR_INSTANCE} in ${MIGRATE_LEGACY_NS})" \
    "cutover stops rather than migrate a source that lost one"; do
    grep -qF -- "$want" "$WORK/keep-diff-stop.txt" ||
      { echo "the diff stop does not say '${want}'"; fail=1; }
  done
  [ -e "$snapshot" ] &&
    { echo "the diff stop wrote the final snapshot ${snapshot}"; fail=1; }
  after=$(find "$WORK" -maxdepth 1 -name 'migrate-*-survey.tar.gz' | wc -l) || true
  [ "${after:-0}" -gt "${before:-0}" ] ||
    { echo "the diff stop kept no read of its own (${before} then ${after} surveys)"; fail=1; }
  [ "$fail" = 0 ] || return 0

  # ---- the app comes back, and is new since the earlier read ---------------
  log "putting the Radarr back the way the source had it, stopped"
  $K apply -f "$WORK/radarr-deployment.yaml" >/dev/null ||
    { echo "could not put the source's Radarr Deployment back"; fail=1; return 0; }
  $K -n "$MIGRATE_LEGACY_NS" scale deployment "$MIGRATE_RADARR_INSTANCE" --replicas=0 >/dev/null
  $K -n "$MIGRATE_LEGACY_NS" wait --for=delete pod -l "app=${MIGRATE_RADARR_INSTANCE}" --timeout=180s >/dev/null 2>&1 || true
  [ "$fail" = 0 ] || return 0

  # ---- something on the cluster box will not install over -----------------
  # box needs the node's :80 and :443, and the pre-flight looks past the source's
  # namespace for whatever holds them. The run stops after the final snapshot,
  # names the Service and --replace-cluster, and changes nothing: box does not
  # repair a cluster it did not install.
  log "a Service in another namespace holding the node's port 80: the keep path stops, naming it and the other road"
  if ! { $K create namespace frontdoor --dry-run=client -o yaml |
    $K apply -f - >/dev/null &&
    $K -n frontdoor create service loadbalancer frontdoor --tcp=80:80 --dry-run=client -o yaml |
    $K apply -f - >/dev/null; }; then
    echo "could not put a Service on the node's port 80"; fail=1; return 0
  fi
  # A Flux mark on a source workload is a second blocker: Flux would scale the
  # stopped source back up beside box.
  $K -n "$MIGRATE_LEGACY_NS" label deployment "$MIGRATE_RADARR_INSTANCE" \
    kustomize.toolkit.fluxcd.io/name=legacy >/dev/null ||
    { echo "could not mark the source's Radarr as Flux's"; fail=1; return 0; }
  # A stop by design is a finished run: exit 0, snapshot written, next step named.
  if ! keep_cutover "$WORK/blocked.tar.gz" --no-prior-discover >"$WORK/keep-blocked.txt" 2>&1; then
    cat "$WORK/keep-blocked.txt"
    echo "a blocker on the cluster failed the run instead of stopping it after the snapshot"
    fail=1; return 0
  fi
  cat "$WORK/keep-blocked.txt"
  for want in \
    "  frontdoor/frontdoor: this LoadBalancer Service answers on 80" \
    "check: kubectl -n frontdoor get service frontdoor -o wide" \
    "  ${MIGRATE_LEGACY_NS}/${MIGRATE_RADARR_INSTANCE}: Flux manages this workload (kustomize.toolkit.fluxcd.io/name=legacy)" \
    "box does not change a cluster it did not install" \
    "--replace-cluster is the other road" \
    "box migrate apply $WORK/blocked.tar.gz"; do
    grep -qF -- "$want" "$WORK/keep-blocked.txt" ||
      { echo "the blocker stop does not say '${want}'"; fail=1; }
  done
  # The snapshot is what --replace-cluster and the apply that follows need.
  [ -f "$WORK/blocked.tar.gz" ] ||
    { echo "the blocker stop took no final snapshot"; fail=1; }
  if $K get namespace "$NS" >/dev/null 2>&1; then
    echo "box installed into ${NS} over a blocker it said would stop it"; fail=1
  fi
  # A cutover that stopped before the install scheduled nothing.
  if [ -e "$KEEP_UNITS/box-update.service" ]; then
    echo "a cutover that stopped after the snapshot wrote the update timer"; fail=1
  fi
  # The operator clears it, because box will not.
  $K -n "$MIGRATE_LEGACY_NS" label deployment "$MIGRATE_RADARR_INSTANCE" \
    kustomize.toolkit.fluxcd.io/name- >/dev/null ||
    { echo "could not remove the Flux mark"; fail=1; return 0; }
  $K delete namespace frontdoor --wait=true >/dev/null ||
    { echo "could not remove the blocking Service"; fail=1; return 0; }
  [ "$fail" = 0 ] || return 0

  # ---- the keep path: one command, onto this cluster ----------------------
  # No --replace-cluster: box installs onto the cluster the source runs on.
  # --no-prior-discover silences the first-read question; the diff still runs.
  started=$(date +%s)
  log "box migrate cutover: the final snapshot, then box onto this cluster and the adoption"
  if ! keep_cutover "$snapshot" --no-prior-discover >"$WORK/keep-cutover.txt" 2>&1; then
    cat "$WORK/keep-cutover.txt"; fail=1; return 0
  fi
  cat "$WORK/keep-cutover.txt"
  echo "  the keep path (snapshot, platform, install, adoption): $(( $(date +%s) - started ))s"
  # The read on record was diffed, and the app that came back is named as new.
  grep -q "^new since the earlier read (kept):$" "$WORK/keep-cutover.txt" ||
    { echo "the run did not diff against the read on record:"; grep -n "earlier read" "$WORK/keep-cutover.txt" || true; fail=1; }
  grep -qF "  ${MIGRATE_RADARR_INSTANCE} (from ${MIGRATE_RADARR_INSTANCE}, in ${MIGRATE_LEGACY_NS})" "$WORK/keep-cutover.txt" ||
    { echo "the run does not name the app that is new since the earlier read"; fail=1; }
  # The source's workloads are still here at 0: scaling them up is the rollback.
  for app in qbittorrent $MIGRATE_ARRS plex; do
    replicas=$($K -n "$MIGRATE_LEGACY_NS" get deployment "$app" -o jsonpath='{.spec.replicas}' 2>/dev/null || true)
    [ "$replicas" = 0 ] ||
      { echo "the source's ${app} is at ${replicas:-gone} replicas after the cutover: box changed a workload that is not its own"; fail=1; }
  done
  has_receipt "$WORK/keep-cutover.txt" ||
    { echo "box did not report a healthy receipt for the seedbox it installed beside the source"; fail=1; }
  rows_of "$WORK/keep-cutover.txt" >"$WORK/keep-cutover-rows.txt"
  rows_of "${snapshot%.tar.gz}-report.txt" >"$WORK/keep-report-rows.txt" 2>/dev/null || true
  rows_of "${snapshot%.tar.gz}-apply-report.txt" >"$WORK/keep-apply-rows.txt" 2>/dev/null || true
  # Plex's bulk stays on this host here too, when the host can name itself, and the
  # report says where, once; a host with no machine-id carries the bytes instead.
  if [ -n "$(cat /etc/machine-id 2>/dev/null || true)" ]; then
    [ "$(grep -cF -- "stays at ${src}/var/data/plex on this host, and the run that applies this snapshot here copies it from there" "$WORK/keep-report-rows.txt")" = 1 ] ||
      { echo "the keep path does not say once where Plex's data stays"; grep -F "stays at" "$WORK/keep-report-rows.txt" || true; fail=1; }
  else
    [ "$(grep -cF -- "carried its whole data -- metadata, artwork, thumbnails and its databases" "$WORK/keep-report-rows.txt")" = 1 ] ||
      { echo "the keep path does not say once what Plex's snapshot carries"; fail=1; }
  fi
  # What the migration did, named before it did it.
  grep -qE "^  ✓ data +Downloads → downloads · library → media$" "$WORK/keep-cutover-rows.txt" ||
    { echo "the plan does not say it renames the source's two data directories:";
      grep -E "^  ✓ data" "$WORK/keep-cutover-rows.txt" || true; fail=1; }
  grep -qE "^  ✓ library +4K/Movies → movies-4k · 4K/TV → tv-4k · Movies → movies · TV → tv$" "$WORK/keep-cutover-rows.txt" ||
    { echo "the plan does not say it renames the library's own directories onto box's categories:";
      grep -E "^  ✓ library" "$WORK/keep-cutover-rows.txt" || true; fail=1; }
  for instance in $MIGRATE_ARRS; do
    grep -qE "^  ${instance} +.*keeps its API key$" "$WORK/keep-apply-rows.txt" ||
      { echo "the plan did not say it keeps ${instance}'s API key"; fail=1; }
    grep -qE "^  ${instance} +.*keeps download client \"" "$WORK/keep-apply-rows.txt" ||
      { echo "the plan did not say it adopts ${instance}'s download client by id"; fail=1; }
  done
  [ "$fail" = 0 ] || return 0

  # ---- the timer, which the install scheduled last ------------------------
  # The keep path installs a box, so it writes the update timer for this
  # cutover's record, grant and values -- bootstrap's own bytes, in --unit-dir.
  for unit in box-update.service box-update.timer; do
    [ -f "$KEEP_UNITS/$unit" ] ||
      { echo "the keep install wrote no ${unit}: the box it installed would never update itself"; fail=1; continue; }
    unit_mode=$(stat -c '%a' "$KEEP_UNITS/$unit" 2>/dev/null || true)
    [ "$unit_mode" = 644 ] ||
      { echo "the keep install's ${unit} is mode ${unit_mode}, want 644: systemd reads it, not root alone"; fail=1; }
  done
  exec_start=$(sed -n 's/^ExecStart=//p' "$KEEP_UNITS/box-update.service" 2>/dev/null | sed 's/[[:space:]]*$//' || true)
  echo "  ExecStart: ${exec_start}"
  [ "$exec_start" = "${WORK}/box update --timer --record ${WORK}/cluster.yaml --grant ${WORK}/grant.yaml --values ${WORK}/values.yaml" ] ||
    { echo "the keep install's box-update.service runs '${exec_start}', want box update --timer for this run's record, grant and values"; fail=1; }
  grep -qE "^✓ updates +on · checked every 1h$" "$WORK/keep-cutover.txt" ||
    { echo "the keep install did not say what it scheduled"; fail=1; }
  for line in TimeoutStartSec=0 OnBootSec=10min OnUnitActiveSec=15min RandomizedDelaySec=10min WantedBy=timers.target; do
    grep -qxF "$line" "$KEEP_UNITS"/box-update.* 2>/dev/null ||
      { echo "the keep install's units have no ${line}:"; cat "$KEEP_UNITS"/box-update.* 2>/dev/null | head -12; fail=1; }
  done
  # --unit-dir writes the files and starts nothing, as it does for bootstrap.
  if grep -q "systemctl" "$WORK/keep-cutover.txt"; then
    echo "--unit-dir ran systemctl: $(grep -m1 "systemctl" "$WORK/keep-cutover.txt")"; fail=1
  fi
  # The second apply adopts into this box, so both unit files stay as they are.
  keep_unit_state() {
    for unit in box-update.service box-update.timer; do
      printf '%s %s\n' "$unit" "$(stat -c '%y' "$KEEP_UNITS/$unit")"
    done
  }
  keep_units_before=$(keep_unit_state)

  # ---- assertion 1: healthy, on the chart's own images ---------------------
  log "the migrated apps are ready on the chart's images, beside the source they came from"
  for instance in qbittorrent $MIGRATE_ARRS; do
    app=${instance%%-*}
    expected=$(chart_image "$app") || { echo "could not read the chart's ${app} pin"; fail=1; return 0; }
    wait_image_ready "${instance}-0" "$expected" ||
      { echo "${instance}-0 is not ready on the chart's ${expected} (it runs $(pod_image "${instance}-0" || true))"; fail=1; }
  done
  [ "$fail" = 0 ] || return 0
  # The torrent port is the source's own, kept: it is in this cluster's NodePort
  # range, no Service held it, so peers and any forward keep working.
  log "the torrent port: the install kept the ${MIGRATE_SOURCE_TORRENT_PORT} the source announced"
  grep -qE "^· qbittorrent torrent port +kept +${MIGRATE_SOURCE_TORRENT_PORT} from the source$" "$WORK/keep-cutover.txt" ||
    { echo "the keep install did not keep the source's torrent port ${MIGRATE_SOURCE_TORRENT_PORT}:";
      grep -i 'torrent port' "$WORK/keep-cutover.txt" || true; fail=1; }
  assert_torrent_port "the keep install" "$MIGRATE_SOURCE_TORRENT_PORT"

  # ---- assertion 2: paths --------------------------------------------------
  log "paths: the Arrs' root folders, qBittorrent's categories, the renames on disk"
  for instance in $MIGRATE_ARRS; do
    arr_facts "$instance" || { fail=1; return 0; }
    migrate_check_arr "$instance" "$(release_port "$instance")" "$ARR_CATEGORY" "$ARR_DOWNLOAD" \
      "$(cat "$WORK/source/${instance}.client-id")" "$WORK/source/${instance}.key" || fail=1
  done
  if migrate_forward "$NS" svc/qbittorrent "$MIGRATE_QBIT_PORT"; then
    secret=$($K -n "$NS" get secret s5n-keys -o jsonpath='{.data.qbittorrent-password}' 2>/dev/null | base64 -d || true)
    if [ -z "$secret" ]; then
      echo "the release Secret holds no qBittorrent password"; fail=1
    else
      migrate_check_qbittorrent "$secret" || fail=1
    fi
    migrate_forward_stop
  else
    fail=1
  fi
  for pair in "Downloads downloads" "library media"; do
    read -r from to <<<"$pair"
    if [ ! -d "$DATA_PATH/${to}" ]; then
      echo "the data root has no ${to} directory: the rename of ${from} did not happen"; fail=1
    fi
    if [ -e "$DATA_PATH/${from}" ]; then
      echo "${DATA_PATH}/${from} is still there: the rename left the source's directory behind"; fail=1
    fi
  done
  for instance in $MIGRATE_ARRS; do
    arr_facts "$instance" || { fail=1; return 0; }
    links=$(stat -c '%h' "$DATA_PATH/downloads/${ARR_DOWNLOAD}/${instance}.mkv" 2>/dev/null | head -1) || true
    [ "${links:-0}" -eq 2 ] ||
      { echo "${DATA_PATH}/downloads/${ARR_DOWNLOAD}/${instance}.mkv: link count is ${links:-none}, want 2 -- the download and the import it was hardlinked to are not one file any more"; fail=1; }
    # The library directory was renamed onto the instance's category; the
    # download category kept its name and its torrents.
    if [ ! -f "$DATA_PATH/media/${ARR_CATEGORY}/${instance}.mkv" ]; then
      echo "${DATA_PATH}/media/${ARR_CATEGORY}/${instance}.mkv is not there: the library directory ${ARR_FOLDER#/library/} was not renamed onto the instance's category"
      fail=1
    fi
    if [ ! -f "$DATA_PATH/downloads/${ARR_DOWNLOAD}/${instance}.mkv" ]; then
      echo "${DATA_PATH}/downloads/${ARR_DOWNLOAD}/${instance}.mkv is not there: the download tree was touched"
      fail=1
    fi
  done
  for instance in $MIGRATE_ARRS; do
    arr_facts "$instance" || { fail=1; return 0; }
    source=${ARR_FOLDER#/library/}
    if [ "$source" != "$ARR_CATEGORY" ] && [ -e "$DATA_PATH/media/${source}" ]; then
      echo "${DATA_PATH}/media/${source} is still there, and the migration was supposed to rename it onto ${ARR_CATEGORY}"
      fail=1
    fi
  done
  # The 4K parent the nested directories left: emptied, so removed.
  if [ -e "$DATA_PATH/media/4K" ]; then
    echo "${DATA_PATH}/media/4K is still there: the renames left an empty parent behind"
    fail=1
  fi
  for instance in qbittorrent $MIGRATE_ARRS; do
    [ -f "$CONFIG_PATH/${instance}/.s5n-e2e-source" ] ||
      { echo "${CONFIG_PATH}/${instance}/ holds no marker: migrate did not copy the whole config directory"; fail=1; }
  done
  migrate_check_script "$CONFIG_PATH/qbittorrent" || fail=1
  # Plex's config is its whole data -- preferences, databases, artwork and
  # thumbnails, copied from the directory the snapshot recorded -- but neither the
  # Cache it rebuilds nor the file beside its home. Plex serving on those files is
  # asserted below.
  plex_home="$CONFIG_PATH/plex/Library/Application Support/Plex Media Server"
  for carried in "$plex_home/Preferences.xml" \
                 "$plex_home/Plug-in Support/Databases/com.plexapp.plugins.library.db" \
                 "$plex_home/${PLEX_CARRIED_POSTER}" \
                 "$plex_home/${PLEX_CARRIED_BIF}"; do
    [ -f "$carried" ] ||
      { echo "${CONFIG_PATH}/plex/ holds none of what a Plex snapshot carries (${carried} is not there)"; fail=1; }
  done
  for left in ".s5n-e2e-source" "${PLEX_LEFT_CACHE}"; do
    if [ -e "$CONFIG_PATH/plex/${left}" ]; then
      echo "${CONFIG_PATH}/plex/${left} is on the box, and a Plex snapshot carries neither its caches nor its whole config mount"; fail=1
    fi
  done

  # ---- assertion 3: the keys the source had --------------------------------
  log "keys: each Arr answers with the API key it had before the migration"
  for instance in $MIGRATE_ARRS; do
    key=$(cat "$WORK/source/${instance}.key")
    secret=$($K -n "$NS" get secret s5n-keys -o jsonpath="{.data.${instance}-apikey}" 2>/dev/null | base64 -d || true)
    [ "$secret" = "$key" ] ||
      { echo "the release Secret's ${instance}-apikey is not the key the source had"; fail=1; }
    if migrate_forward "$NS" "svc/${instance}" "$(release_port "$instance")"; then
      code=$(curl -sS -o /dev/null -w '%{http_code}' --max-time 15 -H "X-Api-Key: ${key}" \
        "http://127.0.0.1:${MIGRATE_PF_PORT}/${instance}/api/v3/system/status" 2>/dev/null || true)
      migrate_forward_stop
      [ "$code" = 200 ] ||
        { echo "${instance} answered ${code:-nothing} to the API key it had before the migration"; fail=1; continue; }
      echo "  ${instance}: the key from the source is the one in the release Secret, and the app answers it"
    else
      fail=1
    fi
  done
  [ "$fail" = 0 ] || return 0

  # ---- assertion 4: the login's rules follow the app set -------------------
  log "the login: each migrated Arr's API is bypassed through the Gateway, and its UI is not"
  for instance in $MIGRATE_ARRS; do
    migrate_check_login_bypass "$instance" "$WORK/source/${instance}.key" || fail=1
  done

  # ---- assertion 5: the adopted client, and the receipt --------------------
  log "ownership: the wiring record names the source's download client, and the receipt is ok"
  $K -n "$NS" get configmap s5n-wiring -o jsonpath='{.data.owned\.json}' >"$WORK/keep-owned.json" 2>/dev/null || true
  for instance in $MIGRATE_ARRS; do
    python3 - "$WORK/keep-owned.json" "$instance" "$(cat "$WORK/source/${instance}.client-id")" <<'PY' || fail=1
import json, sys
path, app, want = sys.argv[1:4]
try:
    rec = json.load(open(path))
except (FileNotFoundError, json.JSONDecodeError):
    sys.exit(f"{path} is not a wiring record: owned.json was not written")
got = ((rec.get("arr") or {}).get(app) or {}).get("downloadClient")
if str(got) != str(want):
    sys.exit(f"owned.json records {app}'s download client as {got}, and the source's was {want}")
print(f"  owned.json: {app} {got} -- the source's id")
PY
  done
  [ "$(status_field 'd["status"]')" = ok ] ||
    { echo "the wiring receipt is not ok: $(status_field 'd.get("error")')"; fail=1; }

  # ---- assertion 6: a second apply of the finished plan does nothing -------
  log "a second box migrate apply of the finished plan: one apply, nothing else"
  revision=$(helm_revision "$NS") || true
  if ! box_migrate migrate apply "$snapshot" --yes --chart-repo "$CHART_REPO" --chart-releases "$CHART_RELEASES" --chart-version "$CHART_VERSION" \
    --grant "$WORK/grant.yaml" --values "$WORK/values.yaml" \
    --kubeconfig "$WORK/kubeconfig" --record "$WORK/cluster.yaml" \
    --domain "$DOMAIN" --login "$LOGIN" --password-file "$WORK/authelia-password" \
    --config-path "$CONFIG_PATH" --box-namespace "$NS" --paths-in-node \
    >"$WORK/keep-apply-again.txt" 2>&1; then
    cat "$WORK/keep-apply-again.txt"; fail=1; return 0
  fi
  cat "$WORK/keep-apply-again.txt"
  grep -qF "s5n in ${NS}: the plan is already applied" "$WORK/keep-apply-again.txt" ||
    { echo "a second run did not say the plan was already applied:"; grep -v '^$' "$WORK/keep-apply-again.txt" | head -8; fail=1; }
  grep -qF "nothing to change" "$WORK/keep-apply-again.txt" ||
    { echo "a second run wrote the release again: the apps it moved already render what it applied"; fail=1; }
  after=$(helm_revision "$NS") || true
  [ "$after" = "$revision" ] ||
    { echo "a second run of the same plan added Helm revision ${after} (was ${revision})"; fail=1; }
  echo "  the release stayed at revision ${after}"
  # A second apply adopts into a box that already exists, so it writes no units.
  [ "$(keep_unit_state)" = "$keep_units_before" ] ||
    { echo "a second apply of a finished plan rewrote the update timer"; fail=1; }
  # Every run above pointed $TMPDIR here, and none left anything of it behind.
  left=$(find "$BOX_TMP" -mindepth 1 -print 2>/dev/null | head -5) || true
  if [ -n "$left" ]; then
    echo "box left these in \$TMPDIR, and a migrate run keeps nothing there:"
    printf '%s\n' "$left" | sed 's/^/    /'
    fail=1
  else
    echo "  \$TMPDIR (${BOX_TMP}) held nothing of the snapshot"
  fi
}

