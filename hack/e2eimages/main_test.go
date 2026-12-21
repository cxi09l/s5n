package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseImageRefCanonicalizesDockerHub(t *testing.T) {
	cases := []struct {
		in   string
		want string
		host string
		repo string
	}{
		{
			in:   "busybox:1.37.0@sha256:a7dbc319b1438115a207e11930dc4bb3e643dcb3ec0bdd694bb36cd8fad289ec",
			want: "docker.io/library/busybox:1.37.0@sha256:a7dbc319b1438115a207e11930dc4bb3e643dcb3ec0bdd694bb36cd8fad289ec",
			host: "docker.io", repo: "library/busybox",
		},
		{
			in:   "ghostchu/peerbanhelper:v7.3.0@sha256:53b3daccaa9e1dfb929540a4ad5026963a054b8af51099fa84860a8a1989e58b",
			want: "docker.io/ghostchu/peerbanhelper:v7.3.0@sha256:53b3daccaa9e1dfb929540a4ad5026963a054b8af51099fa84860a8a1989e58b",
			host: "docker.io", repo: "ghostchu/peerbanhelper",
		},
		{
			in:   "ghcr.io/home-operations/sonarr:5.0.0.3190@sha256:fe7ae20ae8230a13bf1cc6998cc322fbbc7c58b1fb898bf73e8beda7c98f8843",
			want: "ghcr.io/home-operations/sonarr:5.0.0.3190@sha256:fe7ae20ae8230a13bf1cc6998cc322fbbc7c58b1fb898bf73e8beda7c98f8843",
			host: "ghcr.io", repo: "home-operations/sonarr",
		},
		{
			in:   "ghcr.io/nginx/nginx-gateway-fabric:2.8.1",
			want: "ghcr.io/nginx/nginx-gateway-fabric:2.8.1",
			host: "ghcr.io", repo: "nginx/nginx-gateway-fabric",
		},
	}
	for _, tc := range cases {
		got, err := parseImageRef(tc.in)
		if err != nil {
			t.Errorf("parseImageRef(%q): %v", tc.in, err)
			continue
		}
		if got.Ref != tc.want || got.Host != tc.host || got.Repo != tc.repo {
			t.Errorf("parseImageRef(%q) = %+v, want ref %q host %q repo %q", tc.in, got, tc.want, tc.host, tc.repo)
		}
	}
	for _, bad := range []string{"", "no-tag", "ghcr.io/x/y@sha256:abc", "ghcr.io/x/y:tag@md5:abc", "ghcr.io//x:tag"} {
		if _, err := parseImageRef(bad); err == nil {
			t.Errorf("parseImageRef(%q) succeeded, want an error", bad)
		}
	}
}

func TestInventoryCoversPinsAndScopes(t *testing.T) {
	root, err := repoRoot()
	if err != nil {
		t.Fatal(err)
	}
	all, err := inventory(root, "all")
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, img := range all {
		if seen[img.Ref] {
			t.Errorf("duplicate image %s", img.Ref)
		}
		seen[img.Ref] = true
	}
	want := []string{
		// Docker Hub app images: the registry that rate-limits the e2e.
		"docker.io/jellyfin/jellyfin:12.4@sha256:fea863d0cd9ec445985d9c75fc6ed64e38a1d2766cf0c250a33d553f4fc1b771",
		"docker.io/ghostchu/peerbanhelper:v9.7.0@sha256:cdccad8d2b6daf6bf8a2463613b475dbe11416af23e5f87a0cd19e87bf8c6cca",
		"docker.io/nginxinc/nginx-unprivileged:alpine-slim@sha256:a8cb0f33d51fa107c96fd2bd3a71aaf564ec131e9d2bdf8700944f0ed8b170d7",
		"docker.io/syncthing/syncthing:2.2.0@sha256:49a99e4b6c1304ecd7b726a0fc04c6481a51aa47b5b1cecfb7b595f2ef4f9078",
		// Platform pins and k0s control-plane images.
		"docker.io/authelia/authelia:4.39.28@sha256:bd97cff4fcbf715b5ff1f9ae286afbe6033afce385302520b0368122d43a6f54",
		"docker.io/envoyproxy/gateway:v1.10.1",
		"docker.io/envoyproxy/envoy:distroless-v1.40.2@sha256:09ca6f2140a61ad8df11779a4a30d52b48433d444466328494f9188c9c35eded",
		"quay.io/jetstack/cert-manager-controller:v1.22.0",
		"quay.io/metallb/speaker:v0.16.2",
		"quay.io/k0sproject/kube-proxy:v1.37.4-k0s.0",
		"quay.io/k0sproject/kube-proxy:v1.37.3",
		"quay.io/k0sproject/pause:3.10.2-0",
		// Fixtures, scanned and parsed.
		"docker.io/curlimages/curl:8.24.0@sha256:7e4453d5b75226300a567e6b7b865d8c0da503d1550bbf5cd57849d69c8d9d4c",
		"docker.io/library/busybox:1.37.0@sha256:a7dbc319b1438115a207e11930dc4bb3e643dcb3ec0bdd694bb36cd8fad289ec",
		"docker.io/library/busybox:1.38@sha256:850f8d5ddea5167d5818f023fbbf809d9dcffc9d3c844e597e26b27b401ab7d5",
		"ghcr.io/letsencrypt/pebble:2.10.3@sha256:0c81f05db371f436c97fb894bd6d2ab8fc9c8e2ce40f8bef8a8e15941bcd75ef",
		"ghcr.io/nginx/nginx-gateway-fabric:2.8.1",
		"docker.io/ghostchu/peerbanhelper:v7.3.0@sha256:53b3daccaa9e1dfb929540a4ad5026963a054b8af51099fa84860a8a1989e58b",
		"ghcr.io/home-operations/prowlarr:2.7.0.5723@sha256:fcf7498692f97698ea8b8f7078a0f81120a16e7354e4c232b5e3810e3e783dff",
	}
	for _, ref := range want {
		if !seen[ref] {
			t.Errorf("inventory all is missing %s", ref)
		}
	}
	for _, gone := range []string{
		"ghcr.io/swizzin/s5n:0.6.0@sha256:cb8eeca0234e3e0e131d1bfd7fa71ecd9d44c451331b591de0be47196ae947e9",
		"ghcr.io/swizzin/s5n:0.8.32@sha256:c492b6f84a797558df3e12d23c0c1100431db22a8448ed1247bd8907b6ce6c33",
		"ghcr.io/swizzin/s5n-prep:c-8821bd032eac1ad8",
		"docker.io/envoyproxy/gateway:v1.9.3",
		"quay.io/jetstack/cert-manager-controller:v1.21.3",
		"quay.io/metallb/controller:v0.16.1",
	} {
		if seen[gone] {
			t.Errorf("inventory all still carries published release image %s", gone)
		}
	}
	for _, gone := range []string{
		"ghcr.io/home-operations/emby:4.10.3.0@sha256:495b218cd125a5503af8754069b55d56df6474ba7749dc5980f2beeb512ffde5",
		"ghcr.io/swizzin/qbittorrent:5.3.1-lt2.1@sha256:480811fa6d457406b99160ac6a13b9cf5125810a816fbf27520ef1e2f80991b5",
	} {
		if seen[gone] {
			t.Errorf("inventory all still caches ghcr app image %s", gone)
		}
	}
	for ref := range seen {
		if strings.Contains(ref, "kindest/node") || strings.Contains(ref, "registry:3") {
			t.Errorf("host Docker image %s belongs to the host daemon, not the cluster registry cache", ref)
		}
	}

	k0s, err := inventory(root, "k0s")
	if err != nil {
		t.Fatal(err)
	}
	k0sSeen := map[string]bool{}
	for _, img := range k0s {
		k0sSeen[img.Ref] = true
	}
	for _, must := range []string{
		"docker.io/authelia/authelia:4.39.28@sha256:bd97cff4fcbf715b5ff1f9ae286afbe6033afce385302520b0368122d43a6f54",
		"quay.io/k0sproject/kube-proxy:v1.37.4-k0s.0",
		"quay.io/k0sproject/kube-proxy:v1.37.3",
		"quay.io/k0sproject/coredns:1.14.7-k0s.2",
	} {
		if !k0sSeen[must] {
			t.Errorf("inventory k0s is missing %s", must)
		}
	}
	for _, no := range []string{
		"ghcr.io/autobrr/autobrr:v1.93.0@sha256:c6ef24a1a9d04161e2f27889a7fb2628e4188340bc5d59c0ce122c7081930285",
		"ghcr.io/letsencrypt/pebble:2.10.3@sha256:0c81f05db371f436c97fb894bd6d2ab8fc9c8e2ce40f8bef8a8e15941bcd75ef",
		"ghcr.io/swizzin/qbittorrent:5.3.1-lt2.1@sha256:480811fa6d457406b99160ac6a13b9cf5125810a816fbf27520ef1e2f80991b5",
	} {
		if k0sSeen[no] {
			t.Errorf("inventory k0s carries %s, which the k0s job does not warm", no)
		}
	}
	ngf, err := inventory(root, "ngf")
	if err != nil {
		t.Fatal(err)
	}
	if len(ngf) != 1 || ngf[0].Ref != "ghcr.io/nginx/nginx-gateway-fabric:2.8.1" {
		t.Errorf("inventory ngf = %+v, want only the NGINX Gateway Fabric image", ngf)
	}
	if _, err := inventory(root, "bogus"); err == nil {
		t.Error("inventory accepted an unknown scope")
	}
}

func TestVerifyCacheClearsCorruptBlob(t *testing.T) {
	root := t.TempDir()
	writeBlob := func(digest string, data []byte) {
		hexPart := strings.TrimPrefix(digest, "sha256:")
		path := filepath.Join(root, "registry", "ghcr-io", "docker", "registry", "v2", "blobs", "sha256", hexPart[:2], hexPart, "data")
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	good := sha256.Sum256([]byte("good blob"))
	goodDigest := "sha256:" + hex.EncodeToString(good[:])
	writeBlob(goodDigest, []byte("good blob"))
	if err := os.WriteFile(filepath.Join(root, "tags.json"), []byte(`{"ghcr.io/a/b:1":"`+goodDigest+`"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := verifyCache(root); err != nil {
		t.Fatalf("verify good cache: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "registry")); err != nil {
		t.Fatalf("good cache was removed: %v", err)
	}

	writeBlob("sha256:"+strings.Repeat("0", 64), []byte("not the digest"))
	if err := verifyCache(root); err != nil {
		t.Fatalf("verify corrupt cache: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "registry")); !os.IsNotExist(err) {
		t.Errorf("corrupt registry was not cleared: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "tags.json")); !os.IsNotExist(err) {
		t.Errorf("tag locks survived clearing the cache: %v", err)
	}
}

func TestKindAndK0sMirrorFiles(t *testing.T) {
	state := cacheState{
		Root:        t.TempDir(),
		KindGateway: "172.18.0.1",
		Hosts: map[string]proxyServer{
			"docker.io": {Container: "c1", Port: 5001},
			"ghcr.io":   {Container: "c2", Port: 5002},
			"quay.io":   {Container: "c3", Port: 5003},
		},
	}
	statePath := filepath.Join(t.TempDir(), "state.json")
	raw, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(statePath, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("S5N_E2E_IMAGE_MIRROR_STATE", statePath)

	base := filepath.Join(t.TempDir(), "kind.yaml")
	if err := os.WriteFile(base, []byte("kind: Cluster\nname: s5n\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "kind-mirror.yaml")
	if err := cmdKindConfig([]string{base, out}); err != nil {
		t.Fatalf("kind-config: %v", err)
	}
	got, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"containerdConfigPatches:",
		`[plugins."io.containerd.grpc.v1.cri".registry.mirrors."docker.io"]`,
		`endpoint = ["http://172.18.0.1:5001"]`,
		`[plugins."io.containerd.grpc.v1.cri".registry.mirrors."ghcr.io"]`,
		`endpoint = ["http://172.18.0.1:5002"]`,
		`endpoint = ["http://172.18.0.1:5003"]`,
	} {
		if !strings.Contains(string(got), want) {
			t.Errorf("kind config lacks %q:\n%s", want, got)
		}
	}

	dir := t.TempDir()
	if err := cmdK0sConfig([]string{dir}); err != nil {
		t.Fatalf("k0s-config: %v", err)
	}
	dropin, err := os.ReadFile(filepath.Join(dir, "90-s5n-image-mirrors.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(dropin), "version = 3") ||
		!strings.Contains(string(dropin), `config_path = "`+filepath.Join(dir, "certs.d")+`"`) {
		t.Errorf("unexpected drop-in:\n%s", dropin)
	}
	hosts, err := os.ReadFile(filepath.Join(dir, "certs.d", "ghcr.io", "hosts.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(hosts)) != "server = \"http://127.0.0.1:5002\"\ncapabilities = [\"pull\", \"resolve\"]" {
		t.Errorf("unexpected hosts.toml:\n%s", hosts)
	}
}

func TestChooseManifestPrefersArm64V8(t *testing.T) {
	manifests := []descriptor{
		{Digest: "sha256:amd64", Platform: &plat{OS: "linux", Architecture: "amd64"}},
		{Digest: "sha256:v9", Platform: &plat{OS: "linux", Architecture: "arm64", Variant: "v9"}},
		{Digest: "sha256:v8", Platform: &plat{OS: "linux", Architecture: "arm64", Variant: "v8"}},
	}
	got, err := chooseManifest(manifests, "arm64")
	if err != nil {
		t.Fatal(err)
	}
	if got.Digest != "sha256:v8" {
		t.Errorf("chooseManifest arm64 = %s, want v8", got.Digest)
	}
	got, err = chooseManifest(manifests, "amd64")
	if err != nil {
		t.Fatal(err)
	}
	if got.Digest != "sha256:amd64" {
		t.Errorf("chooseManifest amd64 = %s", got.Digest)
	}
	if _, err := chooseManifest(manifests, "riscv64"); err == nil {
		t.Error("chooseManifest accepted a missing platform")
	}
}
