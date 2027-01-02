package deployedserver

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"golang.org/x/crypto/bcrypt"

	"github.com/weaveplatform/infraweave/internal/devtools/image"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/localdockerservices"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/onboard"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/pki"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

func TestUnitPrepareBuildsTheCoveredImageWithTheMainPackageAndWritesThePrivateInputs(t *testing.T) {
	f := newFixture(t)
	var v localdockerservices.Variables
	if err := f.s.Prepare(t.Context(), f.r, &v); err != nil {
		t.Fatal(err)
	}
	build := f.h.call("go build")
	for _, want := range []string{"-cover", "-covermode=atomic", "-coverpkg=" + image.Module + "/...", "-trimpath", "./cmd/infraweave"} {
		if !slices.Contains(build, want) {
			t.Errorf("go build %v lacks %s", build, want)
		}
	}
	for _, want := range []string{"GOWORK=off", "CGO_ENABLED=0", "GOOS=linux", "GOARCH=arm64", "GOFIPS140=certified", "PATH=/bin"} {
		if !slices.Contains(f.h.env[0], want) {
			t.Errorf("go build's environment %v lacks %s", f.h.env[0], want)
		}
	}
	buildContext := filepath.Join(f.r.Directory, Directory, "image")
	bake := f.h.call("docker buildx bake --file " + image.BakeFile + " --metadata-file")
	for _, want := range []string{"--load", "--set=*.platform=linux/arm64", "--set=server-cover.labels.io.infraweave.lab.owner=" + f.r.Owner, "--allow=fs.read=" + buildContext, image.TargetServerCover} {
		if !slices.Contains(bake, want) {
			t.Errorf("docker buildx bake %v lacks %s", bake, want)
		}
	}
	env := envMap(f.h.bakeEnv)
	for name, want := range map[string]string{"BAKE_REGISTRY": ImageRegistry, "BAKE_TAG": f.r.Owner, "BAKE_COVER_BINARIES": buildContext} {
		if env[name] != want {
			t.Errorf("bake's %s = %q; want %q", name, env[name], want)
		}
	}
	if !f.h.binary {
		t.Error("the bake found no binary in its context")
	}
	if _, err := os.Stat(filepath.Join(f.r.Directory, Directory, "image")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the build context outlived the build: %v", err)
	}
	front := f.s.run(f.r.Owner).front.URL
	if v.Server == nil || v.Server.Image != "sha256:"+strings.Repeat("a", 64) || v.Dex == nil ||
		v.Dex.Issuer != DexIssuer || v.Dex.RedirectURI != front+"/auth/oidc/callback" || v.Dex.Image == "" {
		t.Fatalf("variables %+v %+v", v.Dex, v.Server)
	}
	var config map[string]any
	readJSON(t, v.Server.ConfigFile, &config)
	sec := f.s.run(f.r.Owner).secrets
	sum := sha256.Sum256([]byte(sec.OperatorSecret))
	server, _ := config["server"].(map[string]any)
	keys := config["auth"].(map[string]any)["operator"].(map[string]any)["keys"].([]any)
	if server["public_url"] != front || keys[0].(map[string]any)["secret_sha256"] != hex.EncodeToString(sum[:]) {
		t.Errorf("configuration %v", config)
	}
	raw, err := json.Marshal(config)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{sec.OperatorSecret, sec.BreakGlassPassword, sec.ClientSecret, sec.UserPassword, sec.kek} {
		if strings.Contains(string(raw), secret) {
			t.Error("the configuration holds a secret")
		}
	}
	var dex localdockerservices.DexSecrets
	readJSON(t, v.Dex.SecretsFile, &dex)
	if dex.ClientSecret != sec.ClientSecret || bcrypt.CompareHashAndPassword([]byte(dex.UserPasswordBcrypt), []byte(sec.UserPassword)) != nil {
		t.Errorf("Dex's secrets do not match onboarding's")
	}
	if !strings.HasPrefix(sec.BreakGlassHash, "$pbkdf2") && !strings.Contains(sec.BreakGlassHash, "pbkdf2") {
		t.Errorf("break-glass hash %q is not PBKDF2", sec.BreakGlassHash)
	}
	if runtime.GOOS != "windows" {
		for _, file := range []string{v.Server.ConfigFile, v.Server.KEKFile, v.Dex.SecretsFile} {
			if info, err := os.Stat(file); err != nil || info.Mode().Perm() != 0o600 {
				t.Errorf("%s: %v %v", file, info, err)
			}
		}
	}
	var got map[string]string
	readJSON(t, filepath.Join(f.r.Directory, evidence.Directory, ImageEvidence), &got)
	want := map[string]string{
		"image": v.Server.Image, "repository": ImageRegistry + "/infraweave:" + f.r.Owner + "-cover",
		"bake_file": image.BakeFile, "target": image.TargetServerCover, "coverpkg": image.Module + "/...",
	}
	if !maps.Equal(got, want) {
		t.Errorf("image evidence %v; want %v", got, want)
	}
}

func TestUnitStartOnboardsThroughTheFrontAndDexByTheIssuersName(t *testing.T) {
	f := newFixture(t)
	_, section := f.started(t)
	front := f.s.run(f.r.Owner).front.URL
	if f.bucket != "http://127.0.0.1:9000" || !f.h.ran("docker start "+strings.Repeat("f", 64)) {
		t.Errorf("bucket %q; calls %v", f.bucket, f.h.calls)
	}
	if f.ready.Platform.PublicURL != front || f.ready.Platform.Issuer != DexIssuer || f.ready.Dial == nil {
		t.Errorf("readiness config %+v", f.ready.Platform)
	}
	if f.onboard.Secrets.OperatorSecret == "" || f.onboard.Secrets.UserEmail != DexUser || f.onboard.Secrets.ClientID != DexClientID {
		t.Error("onboarding has not the run's secrets")
	}
	ca := filepath.Join(f.r.Directory, localdockerservices.PKIDirectory, pki.CA)
	keys := filepath.Join(f.r.Directory, KeysDirectory)
	if section.Provider != "local-docker-services" || section.PublicURL != front || section.CAFile != ca ||
		section.KeyFiles["accountAdmin"] != filepath.Join(keys, "accountAdmin.json") || section.RunSpace != f.r.Owner+"-01JSPACE" {
		t.Errorf("platform section %+v", section)
	}
	resp, err := get(t, f, front)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if string(body) != "upstream" || f.seen.Host != strings.TrimPrefix(front, "https://") || f.seen.Header.Get("X-Forwarded-Proto") != "https" {
		t.Errorf("the front answered %q; the server saw host %q, %v", body, f.seen.Host, f.seen.Header)
	}
	var e onboard.Evidence
	readJSON(t, filepath.Join(f.r.Directory, evidence.Directory, onboard.EvidenceFile), &e)
	if e.OrganizationID != "01J0RG" || e.RunSpaceID != section.RunSpace {
		t.Errorf("onboarding evidence %+v", e)
	}
	var journaled onboard.Record
	readJSON(t, filepath.Join(f.r.Directory, Directory, journalFile), &journaled)
	if journaled.Status != onboard.StatusOnboarded {
		t.Errorf("journal %+v", journaled)
	}
}

func TestUnitDialReachesTheIssuersHostAtDexsLoopbackEndpoint(t *testing.T) {
	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	for issuer, address := range map[string]string{"https://dex:5556": "dex:5556", "https://dex/": "dex:443", "https://dex:5556/dex": "dex:5556"} {
		dial, err := dialer(issuer, "https://"+ln.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		c, err := dial(t.Context(), "tcp", address)
		if err != nil {
			t.Fatalf("%s: %v", issuer, err)
		}
		_ = c.Close()
	}
	dial, err := dialer("https://dex:5556", "https://"+ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	if c, err := dial(t.Context(), "tcp", ln.Addr().String()); err != nil {
		t.Errorf("another address was not dialled as it is: %v", err)
	} else {
		_ = c.Close()
	}
	for _, bad := range [][2]string{{"://", "https://127.0.0.1:1"}, {"https://dex", "::"}} {
		if _, err := dialer(bad[0], bad[1]); !errors.Is(err, ErrServer) {
			t.Errorf("dialer(%q, %q) = %v", bad[0], bad[1], err)
		}
	}
}

func TestUnitFinishOffboardsAndCopiesTheServersCoverageOnce(t *testing.T) {
	f := newFixture(t)
	f.started(t)
	front := f.s.run(f.r.Owner).front.URL
	if err := f.s.Finish(t.Context(), f.r); err != nil {
		t.Fatal(err)
	}
	if f.offboard.Organizations[0].ID != "01J0RG" || !f.h.ran("docker stop --time 30 "+strings.Repeat("f", 64)) {
		t.Errorf("offboarded %+v; calls %v", f.offboard, f.h.calls)
	}
	cover := filepath.Join(f.r.Directory, "coverage", CoverDirectory)
	entries, err := os.ReadDir(cover)
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if !slices.Equal(names, []string{"covcounters.1.2.3", "covmeta.1"}) {
		t.Errorf("coverage %v", names)
	}
	var off onboard.Offboarded
	readJSON(t, filepath.Join(f.r.Directory, evidence.Directory, OffboardingEvidence), &off)
	if len(off.Absent) != 1 {
		t.Errorf("offboarding evidence %+v", off)
	}
	if listening(t, strings.TrimPrefix(front, "https://")) {
		t.Error("the front still listens")
	}
	f.offboard = onboard.Record{}
	if err := f.s.Finish(t.Context(), f.r); err != nil || len(f.offboard.Organizations) != 0 {
		t.Errorf("a second Finish = %v, offboarded %+v", err, f.offboard)
	}
	other := f.r
	other.Owner = "iw-lab-00000000000000000000000000000000"
	if err := f.s.Finish(t.Context(), other); err != nil {
		t.Errorf("Finish of a run never prepared = %v", err)
	}
}

func TestUnitFinishFailsWithoutCountersOrOffboardingYetCopiesWhatThereIs(t *testing.T) {
	f := newFixture(t)
	f.failOffboard = true
	f.h.coverage = []string{"covmeta.1"}
	f.started(t)
	err := f.s.Finish(t.Context(), f.r)
	if !errors.Is(err, errFake) || !errors.Is(err, ErrServer) || !strings.Contains(err.Error(), "0 counter files") {
		t.Errorf("Finish = %v", err)
	}
	if _, err := os.Stat(filepath.Join(f.r.Directory, "coverage", CoverDirectory, "covmeta.1")); err != nil {
		t.Errorf("the metadata was not copied: %v", err)
	}
	for _, verb := range []string{"docker stop", "docker cp"} {
		f := newFixture(t)
		f.h.fail = verb
		f.started(t)
		if err := f.s.Finish(t.Context(), f.r); !errors.Is(err, ErrServer) || !strings.Contains(err.Error(), verb) {
			t.Errorf("Finish with a failed %s = %v", verb, err)
		}
	}
}

func TestUnitAFailedOnboardingIsStillOffboardedWithWhatItJournaled(t *testing.T) {
	f := newFixture(t)
	f.failOnboard = true
	var v localdockerservices.Variables
	if err := f.s.Prepare(t.Context(), f.r, &v); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.Start(t.Context(), f.r, f.services()); !errors.Is(err, errFake) {
		t.Fatalf("Start = %v", err)
	}
	if err := f.s.Finish(t.Context(), f.r); err != nil {
		t.Fatal(err)
	}
	if f.offboard.Status != onboard.StatusCreating || f.offboard.Organizations[0].ID != "01J0RG" {
		t.Errorf("offboarded %+v", f.offboard)
	}
}

func TestUnitStartFailsNamingWhatTheServerLacks(t *testing.T) {
	for name, change := range map[string]func(*fixture){
		"bucket":       func(f *fixture) { f.s.bucket = func(context.Context, string) error { return errFake } },
		"docker start": func(f *fixture) { f.h.fail = "docker start" },
		"docker port":  func(f *fixture) { f.h.fail = "docker port" },
		"no loopback":  func(f *fixture) { f.h.upstream = "0.0.0.0:2" },
		"readiness":    func(f *fixture) { f.failReady = true },
		"exited":       func(f *fixture) { f.failReady, f.h.exited = true, true },
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			change(f)
			var v localdockerservices.Variables
			if err := f.s.Prepare(t.Context(), f.r, &v); err != nil {
				t.Fatal(err)
			}
			_, err := f.s.Start(t.Context(), f.r, f.services())
			if !errors.Is(err, ErrServer) {
				t.Fatalf("Start = %v", err)
			}
			if name == "exited" && !strings.Contains(err.Error(), "the server container exited 2") {
				t.Errorf("Start = %v", err)
			}
			if f.onboard.Secrets.OperatorID != "" {
				t.Error("an unready server was onboarded")
			}
		})
	}
	for name, change := range map[string]func(*fixture, *localdockerservices.Services){
		"no CA":     func(f *fixture, _ *localdockerservices.Services) { _ = os.Remove(caFile(f)) },
		"empty CA":  func(f *fixture, _ *localdockerservices.Services) { _ = os.WriteFile(caFile(f), nil, 0o600) },
		"no issuer": func(_ *fixture, sv *localdockerservices.Services) { sv.Dex.Issuer = "" },
		"no server": func(_ *fixture, sv *localdockerservices.Services) { sv.Server = nil },
		"used keys dir": func(f *fixture, _ *localdockerservices.Services) {
			_ = os.Mkdir(filepath.Join(f.r.Directory, KeysDirectory), 0o700)
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			var v localdockerservices.Variables
			if err := f.s.Prepare(t.Context(), f.r, &v); err != nil {
				t.Fatal(err)
			}
			sv := f.services()
			change(f, &sv)
			if _, err := f.s.Start(t.Context(), f.r, sv); !errors.Is(err, ErrServer) {
				t.Fatalf("Start = %v", err)
			}
		})
	}
	f := newFixture(t)
	if _, err := f.s.Start(t.Context(), f.r, f.services()); !errors.Is(err, ErrServer) {
		t.Errorf("Start of a run never prepared = %v", err)
	}
}

func caFile(f *fixture) string {
	return filepath.Join(f.r.Directory, localdockerservices.PKIDirectory, pki.CA)
}

func TestUnitPrepareFailsNamingTheBuildThatFailed(t *testing.T) {
	for name, change := range map[string]func(*fixture){
		"architecture": func(f *fixture) { f.h.arch = "riscv64" },
		"docker info":  func(f *fixture) { f.h.fail = "docker info" },
		"go build":     func(f *fixture) { f.h.fail = "go build" },
		"bake":         func(f *fixture) { f.h.fail = "docker buildx bake" },
		"no front certificate": func(f *fixture) {
			_ = os.Remove(filepath.Join(f.r.Directory, localdockerservices.PKIDirectory, pki.KeyOf(pki.Server)))
		},
		"used directory": func(f *fixture) { _ = os.Mkdir(filepath.Join(f.r.Directory, Directory), 0o700) },
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			change(f)
			var v localdockerservices.Variables
			err := f.s.Prepare(t.Context(), f.r, &v)
			if !errors.Is(err, ErrServer) && !errors.Is(err, ErrImage) {
				t.Fatalf("Prepare = %v", err)
			}
			if v.Server != nil || f.s.run(f.r.Owner) != nil {
				t.Error("a failed Prepare set the server")
			}
		})
	}
}

func TestUnitDiagnosticsKeepsTheLogsWithTheSecretsRedacted(t *testing.T) {
	f := newFixture(t)
	f.started(t)
	sec := f.s.run(f.r.Owner).secrets
	f.h.logs = "signed in with " + sec.UserPassword + "\n"
	if err := f.s.Diagnostics(t.Context(), f.r); err != nil {
		t.Fatal(err)
	}
	for _, service := range []string{"server", "dex"} {
		raw, err := repofiles.Read(t, filepath.Join(f.r.Directory, evidence.Directory, service+".log"))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(raw), sec.UserPassword) || !strings.Contains(string(raw), "signed in with [redacted]") {
			t.Errorf("%s.log = %q", service, raw)
		}
	}
	g := newFixture(t)
	g.h.fail = "docker logs"
	if err := g.s.Diagnostics(t.Context(), g.r); err != nil {
		t.Errorf("Diagnostics of a run without containers = %v", err)
	}
}

func TestUnitRemoveDeletesTheOwnersImagesAndThePrivateInputs(t *testing.T) {
	f := newFixture(t)
	f.started(t)
	f.h.images = []string{"sha256:" + strings.Repeat("a", 64)}
	if err := f.s.Remove(t.Context(), f.r); err != nil {
		t.Fatal(err)
	}
	if !f.h.ran("docker image rm --force sha256:" + strings.Repeat("a", 64)) {
		t.Errorf("calls %v", f.h.calls)
	}
	for _, d := range []string{Directory, KeysDirectory} {
		if _, err := os.Stat(filepath.Join(f.r.Directory, d)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s remains: %v", d, err)
		}
	}
	f.h.images, f.h.stuck = []string{"sha256:" + strings.Repeat("b", 64)}, true
	if err := f.s.Remove(t.Context(), f.r); !errors.Is(err, ErrServer) || !strings.Contains(err.Error(), "remain") {
		t.Errorf("Remove of an image that stays = %v", err)
	}
	f.h.fail = "docker image ls"
	if err := f.s.Remove(t.Context(), f.r); !errors.Is(err, ErrServer) {
		t.Errorf("Remove that cannot list = %v", err)
	}
	f.h.fail, f.h.stuck = "docker image rm", false
	if err := f.s.Remove(t.Context(), f.r); !errors.Is(err, ErrServer) {
		t.Errorf("Remove that cannot remove = %v", err)
	}
	other := f.r
	other.Owner = "someone"
	if err := f.s.Remove(t.Context(), other); !errors.Is(err, ErrServer) {
		t.Errorf("Remove of a foreign owner = %v", err)
	}
}

func TestUnitTheFrontAnswers503UntilTheServerHasStarted(t *testing.T) {
	f := newFixture(t)
	var v localdockerservices.Variables
	if err := f.s.Prepare(t.Context(), f.r, &v); err != nil {
		t.Fatal(err)
	}
	run := f.s.run(f.r.Owner)
	f.onboard.RootCAs = nil
	resp, err := get(t, &fixture{onboard: onboard.Config{RootCAs: roots(t, f)}}, run.front.URL)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("the front answered %d before the server started", resp.StatusCode)
	}
	run.front.close()
}

func TestUnitNewRunsGoAndDockerInTheProcesssEnvironment(t *testing.T) {
	s := New(localdockerservices.Settings{}, "/repo")
	if s.Go != "go" || s.Docker != "docker" || s.Runner == nil || len(s.Environ()) != len(os.Environ()) || s.ReadyBound != ReadyBound ||
		s.onboard == nil || s.offboard == nil || s.ready == nil || s.bucket == nil {
		t.Errorf("New = %+v", s)
	}
	if New(localdockerservices.Settings{Docker: "/bin/docker"}, "/repo").Docker != "/bin/docker" {
		t.Error("the setting's Docker CLI is not used")
	}
	if err := s.bucket(t.Context(), "http://127.0.0.1:1"); err == nil {
		t.Error("a bucket was created on a closed port")
	}
	if tail(strings.Repeat("x", 5<<10)) == strings.Repeat("x", 5<<10) {
		t.Error("a long build output is kept whole")
	}
}

func TestUnitPrepareRefusesABakeThatLoadedNoImage(t *testing.T) {
	f := newFixture(t)
	f.h.id = ImageRegistry + "/infraweave@sha256:" + strings.Repeat("a", 64)
	var v localdockerservices.Variables
	err := f.s.Prepare(t.Context(), f.r, &v)
	if !errors.Is(err, ErrImage) || !strings.Contains(err.Error(), "the bake wrote no image ID") {
		t.Fatalf("Prepare = %v", err)
	}
	if v.Server != nil {
		t.Error("a refused image set the server")
	}
}

func TestUnitPrepareCarriesTheOutputOfTheImageCommandThatFailed(t *testing.T) {
	for verb, bakeFailed := range map[string]bool{"go build": false, "docker buildx bake": true} {
		t.Run(verb, func(t *testing.T) {
			f := newFixture(t)
			f.h.fail = verb
			var v localdockerservices.Variables
			err := f.s.Prepare(t.Context(), f.r, &v)
			if !errors.Is(err, ErrImage) || !strings.Contains(err.Error(), verb+" failed") {
				t.Fatalf("Prepare = %v", err)
			}
			if f.h.ran("docker buildx bake") != bakeFailed {
				t.Errorf("calls %v", f.h.calls)
			}
		})
	}
}
