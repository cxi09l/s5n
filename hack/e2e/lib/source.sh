# shellcheck shell=bash
# Sourced by hack/e2e-box.sh at this point of the run; see its header.
# ---- the source install every app's cell and the cross-app group share ------
# The apps a cell seeds through their own APIs, and the migration's source
# Deployments: one app per file under hack/e2e/apps/, and one spec per app here, so a
# cell's source and the cross-app group's cannot disagree about an image, a port or
# the trees an app mounts. What each app promises is its own file's; this is only the
# shape of a source install.
#
# The source's versions are the ones each rewriter reads: the chart's pins for every
# app but Prowlarr, which is 2.7.0.5723 -- the release internal/migrate/arr names -- so
# the chart's 3.1.0.5799 runs the app's own database upgrade on a database a 2.7 wrote.

# Each app's seed and check lives in hack/e2e/apps/<app>.sh, one file per catalog
# app; hack/e2eapps keeps an app from shipping with neither.
for app_file in hack/e2e/apps/*.sh; do
  # shellcheck source=/dev/null # a glob, one file per app
  . "$app_file"
done

# The source Prowlarr: the release the rewriter's schema is taken from, older than
# the chart's. Digest-pinned with no renovate comment: a bump would stop exercising
# that upgrade.
MIGRATE_APPS_PROWLARR_IMAGE=ghcr.io/home-operations/prowlarr:2.7.0.5723@sha256:fcf7498692f97698ea8b8f7078a0f81120a16e7354e4c232b5e3810e3e783dff
# The source Jellyfin's one account, made by its own first-run wizard. Deliberately
# not box's account (s5n): a migrated server keeps the accounts it had, and that is
# what the assertions read.
# shellcheck disable=SC2034 # read by another file of the run (hack/e2e-box.sh sources them all)
MIGRATE_APPS_JF_USER=sourceuser
# shellcheck disable=SC2034 # read by another file of the run (hack/e2e-box.sh sources them all)
MIGRATE_APPS_JF_PASSWORD=jellyfin-source-password
# The source Emby's one account, made by its own first-run wizard: a migrated server
# keeps the accounts it had, so the box must not name its own account on it.
# shellcheck disable=SC2034 # read by hack/e2e/apps/emby.sh
MIGRATE_APPS_EMBY_USER=sourceuser
# shellcheck disable=SC2034 # read by hack/e2e/apps/emby.sh
MIGRATE_APPS_EMBY_PASSWORD=emby-source-password
# The source Navidrome's one account, made by its own first-run route: a migrated
# server keeps its users, and this one's password is how the check signs in.
# shellcheck disable=SC2034 # read by hack/e2e/apps/navidrome.sh
MIGRATE_APPS_NAV_USER=sourceuser
# shellcheck disable=SC2034 # read by hack/e2e/apps/navidrome.sh
MIGRATE_APPS_NAV_PASSWORD=navidrome-source-password
# The source Deluge's web login, written into web.conf before either process starts: the
# seed adds its one torrent over the JSON API, as a client does.
# shellcheck disable=SC2034 # read by hack/e2e/apps/deluge.sh
MIGRATE_APPS_DELUGE_PASSWORD=deluge-source-password
# The source rTorrent's first peer port, in the band box picks a node port from
# (internal/setup/port.go:50): the number its peers learned is one this cluster can hold,
# so the migration keeps it, and the daemon must answer on it.
# shellcheck disable=SC2034 # read by hack/e2e/apps/rtorrent.sh
MIGRATE_APPS_RTORRENT_PORT=30042
# shellcheck disable=SC2034 # read by hack/e2e/apps/rtorrent.sh
MIGRATE_APPS_RTORRENT_RANGE=30042-30051
# The source's library mount, as an operator's install names it, and Bazarr's own
# view of the same tree: a directory the Arr does not have, which is what makes its
# path mapping a mapping rather than a no-op.
MIGRATE_APPS_LIBRARY=/library
MIGRATE_APPS_BAZARR_MEDIA=/media

# migrate_apps_source_app <file> <name> <image> <port> <config mount> <trees> <cache> [env NAME=VALUE]...
# trees says which host tree the source mounts: library, downloads, both, media or
# none. cache adds the emptyDir the two apps that keep one need.
migrate_apps_source_app() { # migrate_apps_source_app <file> <name> <image> <port> <cfg> <trees> <cache> [env]...
  local file=$1 name=$2 image=$3 port=$4 cfg=$5 trees=$6 cache=$7
  shift 7
  local nl=$'\n' env_lines="" mount_lines="" volume_lines="" kv
  for kv in "$@"; do
    env_lines+="            - name: ${kv%%=*}${nl}              value: \"${kv#*=}\"${nl}"
  done
  mount_lines="            - name: config${nl}              mountPath: ${cfg}${nl}"
  volume_lines="        - name: config${nl}          hostPath:${nl}            path: ${MIGRATE_APPS_SRC}/var/data/${name}${nl}            type: Directory${nl}"
  case "$trees" in
    library)
      mount_lines+="            - name: library${nl}              mountPath: ${MIGRATE_APPS_LIBRARY}${nl}"
      volume_lines+="        - name: library${nl}          hostPath:${nl}            path: ${MIGRATE_APPS_SRC}/var/data/library${nl}            type: Directory${nl}"
      ;;
    downloads)
      mount_lines+="            - name: downloads${nl}              mountPath: /downloads${nl}"
      volume_lines+="        - name: downloads${nl}          hostPath:${nl}            path: ${MIGRATE_APPS_SRC}/var/data/Downloads${nl}            type: Directory${nl}"
      ;;
    both)
      # Bazarr's own view of the same library, beside the Arr's: a directory the Arr
      # does not have, which is what makes its path mapping a mapping.
      mount_lines+="            - name: library${nl}              mountPath: ${MIGRATE_APPS_LIBRARY}${nl}            - name: media${nl}              mountPath: ${MIGRATE_APPS_BAZARR_MEDIA}${nl}            - name: downloads${nl}              mountPath: /downloads${nl}"
      volume_lines+="        - name: library${nl}          hostPath:${nl}            path: ${MIGRATE_APPS_SRC}/var/data/library${nl}            type: Directory${nl}        - name: media${nl}          hostPath:${nl}            path: ${MIGRATE_APPS_SRC}/var/data/library${nl}            type: Directory${nl}        - name: downloads${nl}          hostPath:${nl}            path: ${MIGRATE_APPS_SRC}/var/data/Downloads${nl}            type: Directory${nl}"
      ;;
    trees)
      # The two trees a file manager is pointed at, each under its own name.
      mount_lines+="            - name: library${nl}              mountPath: ${MIGRATE_APPS_LIBRARY}${nl}            - name: downloads${nl}              mountPath: /downloads${nl}"
      volume_lines+="        - name: library${nl}          hostPath:${nl}            path: ${MIGRATE_APPS_SRC}/var/data/library${nl}            type: Directory${nl}        - name: downloads${nl}          hostPath:${nl}            path: ${MIGRATE_APPS_SRC}/var/data/Downloads${nl}            type: Directory${nl}"
      ;;
    plex)
      # The data root itself, which is how a real install mounts it: the plan's path
      # rules come from this mount, so the library database's /data/library paths are
      # the source's own.
      mount_lines+="            - name: data${nl}              mountPath: /data${nl}            - name: transcode${nl}              mountPath: /transcode${nl}"
      volume_lines+="        - name: data${nl}          hostPath:${nl}            path: ${MIGRATE_APPS_SRC}/var/data${nl}            type: Directory${nl}        - name: transcode${nl}          emptyDir: {}${nl}"
      ;;
  esac
  if [ "$cache" = cache ]; then
    mount_lines+="            - name: cache${nl}              mountPath: /cache${nl}"
    volume_lines+="        - name: cache${nl}          emptyDir: {}${nl}"
  fi
  if [ "$cache" = tmp ]; then
    mount_lines+="            - name: tmp${nl}              mountPath: /tmp${nl}"
    volume_lines+="        - name: tmp${nl}          emptyDir: {}${nl}"
  fi
  # Deluge's image is one entry point: the daemon is its default command and the web UI is
  # the other, over one /config. The seed drives the web API, so it gets the second
  # container and the only listening process carries the readiness probe.
  local primary_ports="" primary_probe="" extra_container="" primary_args=""
  # rTorrent has no HTTP side at all: the seed and the read-back ask its XML-RPC over
  # the SCGI socket (apps/rtorrent/README.md, "health"), so the pod gets a writable
  # directory for it and the source's own rc instead of the image's example.
  if [ "$name" = rtorrent ]; then
    primary_args="          args:${nl}            - -n${nl}            - -o${nl}            - import=/config/rtorrent.rc${nl}"
    mount_lines+="            - name: run${nl}              mountPath: /run/rtorrent${nl}"
    volume_lines+="        - name: run${nl}          emptyDir: {}${nl}"
  fi
  if [ "$name" = deluge ]; then
    extra_container="        - name: web${nl}          image: ${image}${nl}          command: [\"/usr/local/bin/deluge-web\"]${nl}          args: [\"-d\", \"-c\", \"/config\"]${nl}          ports:${nl}            - name: http${nl}              containerPort: ${port}${nl}          readinessProbe:${nl}            tcpSocket:${nl}              port: http${nl}            periodSeconds: 2${nl}            failureThreshold: 150${nl}          volumeMounts:${nl}${mount_lines}"
  else
    primary_ports="          ports:${nl}            - name: http${nl}              containerPort: ${port}${nl}"
    primary_probe="          # Ready means listening: the seed that follows asks the app through its own${nl}          # API, which a container still starting answers nothing to.${nl}          readinessProbe:${nl}            tcpSocket:${nl}              port: http${nl}            periodSeconds: 2${nl}            failureThreshold: 150${nl}"
  fi
  # Plex builds its database during its first start and refuses one it did not write:
  # /identity answers without a server token, so it is what says that start finished.
  if [ "$name" = plex ]; then
    primary_probe="          readinessProbe:${nl}            httpGet:${nl}              path: /identity${nl}              port: http${nl}            periodSeconds: 2${nl}            failureThreshold: 150${nl}"
  fi
  # PeerBanHelper's image runs a JVM on a 512Mi template: it takes 85% of whatever
  # memory limit it finds, and without one that is the whole node.
  local resources=""
  if [ "$name" = pbh ]; then
    resources="          resources:${nl}            limits:${nl}              memory: 512Mi${nl}"
  fi
  cat >>"$file" <<EOF
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: ${name}
  namespace: ${MIGRATE_LEGACY_NS}
spec:
  replicas: 1
  selector:
    matchLabels:
      app: ${name}
  template:
    metadata:
      labels:
        app: ${name}
    spec:
      terminationGracePeriodSeconds: 10
      securityContext:
        runAsUser: ${MIGRATE_APPS_UID}
        runAsGroup: ${MIGRATE_APPS_GID}
        fsGroup: ${MIGRATE_APPS_GID}
      containers:
        - name: ${name}
          image: ${image}
          env:
            - name: TZ
              value: UTC
${env_lines}${primary_args}${primary_ports}${primary_probe}${resources}          volumeMounts:
${mount_lines}${extra_container}      volumes:
${volume_lines}---
apiVersion: v1
kind: Service
metadata:
  name: ${name}
  namespace: ${MIGRATE_LEGACY_NS}
spec:
  selector:
    app: ${name}
  ports:
    - name: http
      port: ${port}
      targetPort: ${port}
EOF
}

# migrate_apps_source_spec <app>: one app's source Deployment parameters -- image,
# port, config mount, trees, cache and environment -- so the source install of a cell
# a cell's source and the cross-app group's cannot disagree. Sets SRC_IMAGE, SRC_PORT, SRC_CFG, SRC_TREES,
# SRC_CACHE and SRC_ENV.
migrate_apps_source_spec() { # migrate_apps_source_spec <app>
  local app=$1
  SRC_CFG=/config SRC_TREES=none SRC_CACHE=no SRC_ENV=()
  case "$app" in
    qbittorrent) SRC_IMAGE=$MIGRATE_QBITTORRENT_IMAGE; SRC_PORT=$MIGRATE_QBIT_PORT; SRC_TREES=downloads ;;

    sonarr) SRC_IMAGE=$MIGRATE_SONARR_IMAGE; SRC_PORT=8989; SRC_TREES=library ;;
    radarr) SRC_IMAGE=$MIGRATE_RADARR_IMAGE; SRC_PORT=7878; SRC_TREES=library ;;
    # Syncthing's official image declares /var/syncthing as its volume and keeps its
    # home one level down it, so the config volume is mounted where the image's own
    # Dockerfile puts it, not where the chart does.
    syncthing) SRC_IMAGE=$(chart_image syncthing); SRC_PORT=8384; SRC_CFG=/var/syncthing; SRC_TREES=library ;;
    # Netronome's image keeps its state under the root its Dockerfile declares, HOME
    # and both XDG roots being /data (distrib/docker/Dockerfile:88-92 at v0.17.0), so
    # the source mounts there rather than at the chart's /config.
    netronome) SRC_IMAGE=$(chart_image netronome); SRC_PORT=7575; SRC_CFG=/data ;;
    # The second torrent client, over the same downloads tree qBittorrent mounts: its
    # settings.json is the source's own, and one torrent is added through its RPC below.
    transmission) SRC_IMAGE=$(chart_image transmission); SRC_PORT=9091; SRC_TREES=downloads ;;
    # The third torrent client: the daemon is the image's default command and the web UI is
    # a second container over the same /config, which is what the seed dials.
    deluge) SRC_IMAGE=$(chart_image deluge); SRC_PORT=8112; SRC_TREES=downloads ;;
    # The fourth torrent client has no web server: the seed and the read-back ask its
    # XML-RPC over the socket the rc names, on a peer range of its own.
    rtorrent) SRC_IMAGE=$(chart_image rtorrent); SRC_PORT=$MIGRATE_APPS_RTORRENT_PORT; SRC_TREES=downloads ;;
    lidarr) SRC_IMAGE=$(chart_image lidarr); SRC_PORT=8686; SRC_TREES=library ;;
    prowlarr) SRC_IMAGE=$MIGRATE_APPS_PROWLARR_IMAGE; SRC_PORT=9696 ;;
    # Jackett's state is one directory under the config mount, as the chart has it.
    jackett) SRC_IMAGE=$(chart_image jackett); SRC_PORT=9117 ;;
    # NZBHydra2 keeps its whole configuration and the database beside it at the
    # data folder its image starts with.
    nzbhydra2) SRC_IMAGE=$(chart_image nzbhydra2); SRC_PORT=5076 ;;
    # Bazarr reads one Sonarr and one Radarr, and sees the library at a directory of
    # its own, so its path mapping maps.
    bazarr) SRC_IMAGE=$(chart_image bazarr); SRC_PORT=6767; SRC_TREES=both ;;
    sabnzbd) SRC_IMAGE=$(chart_image sabnzbd); SRC_PORT=8080; SRC_TREES=downloads ;;
    jellyfin)
      SRC_IMAGE=$(chart_image jellyfin); SRC_PORT=8096; SRC_TREES=library; SRC_CACHE=cache
      SRC_ENV=(JELLYFIN_DATA_DIR=/config JELLYFIN_CONFIG_DIR=/config/config JELLYFIN_CACHE_DIR=/cache)
      ;;
    # Emby's program data is /config, the same directory the chart mounts.
    emby) SRC_IMAGE=$(chart_image emby); SRC_PORT=8096; SRC_TREES=library ;;
    filebrowser) SRC_IMAGE=$(chart_image filebrowser); SRC_PORT=8080; SRC_TREES=trees; SRC_CACHE=cache
      SRC_ENV=(FILEBROWSER_CONFIG=/config/config.yaml) ;;
    # Seerr's images keep their state at /app/config, its own CONFIG_DIRECTORY.
    seerr) SRC_IMAGE=$(chart_image seerr); SRC_PORT=5055; SRC_CFG=/app/config; SRC_ENV=(PORT=5055) ;;
    maintainerr) SRC_IMAGE=$(chart_image maintainerr); SRC_PORT=6246
      SRC_ENV=(UI_HOSTNAME=0.0.0.0 UI_PORT=6246 DATA_DIR=/config TELEMETRY=off) ;;
    # The chart's own shape: app.db on the config mount and the library on the data
    # mount, which the plan renames from library to media.
    calibre-web) SRC_IMAGE=$(chart_image calibre-web); SRC_PORT=8083; SRC_TREES=library ;;
    # The other usenet client: its config is /config and its downloads are the same
    # host tree, which the plan renames onto /data/downloads.
    nzbget) SRC_IMAGE=$(chart_image nzbget); SRC_PORT=6789; SRC_TREES=downloads ;;
    # A Flood with its own login off, as the chart runs it, over the source's
    # downloads: the seed writes one RSS rule into the account it reads.
    flood) SRC_IMAGE=$(chart_image flood); SRC_PORT=3000; SRC_TREES=downloads
      SRC_ENV=(FLOOD_OPTION_HOST=0.0.0.0 FLOOD_OPTION_PORT=3000 FLOOD_OPTION_BASEURI=/flood FLOOD_OPTION_AUTH=none FLOOD_OPTION_RUNDIR=/config FLOOD_OPTION_QBURL="http://qbittorrent.${MIGRATE_LEGACY_NS}:${MIGRATE_QBIT_PORT}" FLOOD_OPTION_QBUSER=admin FLOOD_OPTION_QBPASS="${MIGRATE_QBIT_PASSWORD:-}") ;;
    # Navidrome's data folder is its config mount, as in the chart, and its music is
    # the library's Music directory: the root folder Lidarr seeded.
    navidrome) SRC_IMAGE=$(chart_image navidrome); SRC_PORT=4533; SRC_TREES=library
      SRC_ENV=(ND_DATAFOLDER=/config ND_MUSICFOLDER="${CELL_NAV_MUSIC:-/library/Music}") ;;
    # Plex starts once to build its own database, and the migration reads its home:
    # the data root is mounted as a real install mounts it, and /transcode is where
    # its entrypoint points Preferences.xml.
    plex) SRC_IMAGE=$MIGRATE_PLEX_IMAGE; SRC_PORT=32400; SRC_TREES=plex ;;
    autobrr) SRC_IMAGE=$MIGRATE_AUTOBRR_IMAGE; SRC_PORT=7474; SRC_CACHE=tmp ;;
    qui) SRC_IMAGE=$MIGRATE_QUI_IMAGE; SRC_PORT=7476; SRC_CACHE=tmp ;;
    # Its state root is a Java system property, and its image's entrypoint is a plain
    # java command that forwards nothing but JAVA_TOOL_OPTIONS.
    pbh) SRC_IMAGE=$MIGRATE_PBH_IMAGE; SRC_PORT=9898; SRC_CACHE=tmp
      SRC_ENV=(JAVA_TOOL_OPTIONS=-Dpbh.datadir=/config) ;;
    tautulli) SRC_IMAGE=$MIGRATE_TAUTULLI_IMAGE; SRC_PORT=$MIGRATE_TAUTULLI_PORT; SRC_CACHE=tmp ;;
    jfa-go) SRC_IMAGE=$(chart_image jfa-go); SRC_PORT=8056 ;;
    *) echo "migrate_apps_source_spec: ${app} has no source install" >&2; return 1 ;;
  esac
  [ -n "$SRC_IMAGE" ] || { echo "migrate_apps_source_spec: ${app} has no image pin" >&2; return 1; }
  [ -n "$SRC_PORT" ] || { echo "migrate_apps_source_spec: ${app} has no source port" >&2; return 1; }
  return 0
}

# migrate_source_namespace <file>: the namespace the source installs into, so a
# source's own workloads are never held to a seedbox's rules.
migrate_source_namespace() { # migrate_source_namespace <file>
  cat >"$1" <<EOF
# The source install: what box finds, not what box makes, thrown away with the cluster.
apiVersion: v1
kind: Namespace
metadata:
  name: ${MIGRATE_LEGACY_NS}
  labels:
    # An install box has never seen. Nothing here is held to a seedbox's rules.
    pod-security.kubernetes.io/enforce: privileged
EOF
}

# migrate_source_apps <file> <src> <uid> <gid> <app>...: one Deployment and Service per
# app, from the spec every source install shares, over the host directories the plan
# will name.
migrate_source_apps() { # migrate_source_apps <file> <src> <uid> <gid> <app>...
  local file=$1 app
  MIGRATE_APPS_SRC=$2
  MIGRATE_APPS_UID=$3
  MIGRATE_APPS_GID=$4
  shift 4
  migrate_source_namespace "$file"
  for app in "$@"; do
    migrate_apps_source_spec "$app" || return 1
    migrate_apps_source_app "$file" "$app" "$SRC_IMAGE" "$SRC_PORT" "$SRC_CFG" "$SRC_TREES" "$SRC_CACHE" \
      ${SRC_ENV[@]+"${SRC_ENV[@]}"}
  done
}

# migrate_apps_src_read_key <config.xml>: one Arr's API key, waiting for the app to
# write it.
# shellcheck disable=SC2317,SC2329 # called from hack/e2e/apps/*.sh
# shellcheck disable=SC2034 # read by another file of the run (hack/e2e-box.sh sources them all)
migrate_apps_src_read_key() { # migrate_apps_src_read_key <config.xml>
  local i
  for i in $(seq 1 180); do
    if grep -q "<ApiKey>" "$1" 2>/dev/null; then
      sed -n 's:.*<ApiKey>\([^<]*\)</ApiKey>.*:\1:p' "$1" | head -1
      return 0
    fi
    sleep 1
  done
  return 1
}

# migrate_apps_check_arr <app> <port> <category> <download category> <client id> <key file>:
# the Arr's root folder, and the qBittorrent client the migration adopted. A box that
# also runs SABnzbd has a second client, so the check is the one it migrated, never a
# count.
migrate_apps_check_arr() { # migrate_apps_check_arr <app> <port> <category> <download> <client id> <key file>
  local app=$1 port=$2 category=$3 download=$4 client=$5 keyfile=$6 rc
  migrate_forward "$NS" "svc/${app}" "$port" || return 1
  python3 - "http://127.0.0.1:${MIGRATE_PF_PORT}/${app}" "$(cat "$keyfile")" \
    "$category" "$download" "$client" "$app" <<'PYCHECK'
import json, sys, urllib.request

base, key, category, download, want_id, app = sys.argv[1:7]

def api(path):
    request = urllib.request.Request(base + path, headers={"X-Api-Key": key})
    with urllib.request.urlopen(request, timeout=30) as resp:
        raw = resp.read()
    return json.loads(raw) if raw.strip() else None

folders = [f.get("path") for f in api("/api/v3/rootfolder")]
want_root = "/data/media/" + category
if folders != [want_root]:
    sys.exit(f"{app}'s root folders are {folders}, want [{want_root}]")
if not want_id:
    # A cell's Arr has no source download client: its root folder is the seed.
    print(f"  {app}: root folder {want_root}")
    raise SystemExit(0)
clients = [c for c in api("/api/v3/downloadclient")
           if (c.get("implementation") or "").lower() == "qbittorrent"]
if len(clients) != 1:
    sys.exit(f"{app} has {len(clients)} qBittorrent clients ({[c.get('name') for c in clients]}), want exactly the one it was migrated with")
client = clients[0]
if str(client.get("id")) != str(want_id):
    sys.exit(f"{app}'s qBittorrent client is id {client.get('id')}, and the source's was {want_id}: wiring created a second one instead of adopting the one the migration rewrote")
fields = {f["name"]: f.get("value") for f in client.get("fields") or []}
if fields.get("host") != "qbittorrent":
    sys.exit(f"{app}'s download client points at {fields.get('host')!r}, want the release's qbittorrent Service")
if str(fields.get("port")) != "8080":
    sys.exit(f"{app}'s download client points at port {fields.get('port')!r}, want 8080")
category_field = fields.get("musicCategory") if "musicCategory" in fields else (fields.get("tvCategory") or fields.get("movieCategory"))
if category_field != download:
    sys.exit(f"{app}'s download client downloads into {category_field!r}, want the category its torrents are in ({download!r}), not the library's ({category!r})")
print(f"  {app}: root folder {want_root}, the source's client (id {client.get('id')}) at qbittorrent:8080, category {category_field}")
PYCHECK
  rc=$?
  migrate_forward_stop
  return "$rc"
}

