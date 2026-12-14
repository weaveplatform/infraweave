package image

import (
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"
)

func TestUnitCheckVersionAcceptsTheBuildInFIPSMode(t *testing.T) {
	out := "infraweave 0.1.0 (commit abc, built 2026-11-23T00:00:00Z)\nFIPS 140-3 mode on, Go Cryptographic Module v1.0.0\n"
	if got, err := CheckVersion(out, "0.1.0", "abc"); err != nil || got != "v1.0.0" {
		t.Errorf("CheckVersion = %q, %v; want v1.0.0", got, err)
	}
	only := strings.Replace(out, "mode on", "mode only", 1)
	if got, err := CheckVersion(strings.ReplaceAll(only, "\n", "\r\n"), "0.1.0", "abc"); err != nil || got != "v1.0.0" {
		t.Errorf("CheckVersion of mode only with CRLF = %q, %v; want v1.0.0", got, err)
	}
}

func TestUnitCheckVersionRefusesAnotherBuildOrMode(t *testing.T) {
	for _, tc := range []struct{ out, want string }{
		{"infraweave 0.2.0 (commit abc, built x)\nFIPS 140-3 mode on, Go Cryptographic Module v1.0.0\n", "the image holds another build"},
		{"infraweave 0.1.0 (commit def, built x)\nFIPS 140-3 mode on, Go Cryptographic Module v1.0.0\n", "the image holds another build"},
		{"infraweave 0.1.0 (commit abc, built x)\nFIPS 140-3 mode off, Go Cryptographic Module v1.0.0\n", "not in FIPS 140-3 mode on a certified module"},
		{"infraweave 0.1.0 (commit abc, built x)\nFIPS 140-3 mode on, Go Cryptographic Module latest\n", "not in FIPS 140-3 mode on a certified module"},
		{"infraweave 0.1.0 (commit abc, built x)\n", "unexpected version output"},
	} {
		if _, err := CheckVersion(tc.out, "0.1.0", "abc"); !errors.Is(err, ErrImage) || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("CheckVersion(%q) = %v; want %q", tc.out, err, tc.want)
		}
	}
}

func TestUnitCheckContractIsTheTargets(t *testing.T) {
	both := map[string]struct{}{"8080/tcp": {}, "9090/tcp": {}}
	for target, config := range map[string]ImageConfig{
		TargetServer:      {User: "65532:65532", Entrypoint: []string{Binary, "all"}, ExposedPorts: both},
		TargetServerCover: {User: "65532:65532", Entrypoint: []string{Binary, "all"}, ExposedPorts: both},
		TargetWorker:      {User: "1983:1983", Entrypoint: []string{Binary}},
		TargetWorkerCover: {User: "1983:1983", Entrypoint: []string{Binary}, WorkingDir: "/"},
	} {
		if err := CheckContract(config, target); err != nil {
			t.Errorf("%s: %v", target, err)
		}
	}
	for _, config := range []ImageConfig{
		{User: "1983:1983", Entrypoint: []string{Binary}, ExposedPorts: both},
		{User: "65532:65532", Entrypoint: []string{Binary}, ExposedPorts: both},
		{User: "65532:65532", Entrypoint: []string{Binary, "all"}, ExposedPorts: map[string]struct{}{"8080/tcp": {}}},
		{User: "0", Entrypoint: []string{Binary, "all"}, ExposedPorts: both},
	} {
		err := CheckContract(config, TargetServer)
		if !errors.Is(err, ErrImage) || !strings.Contains(err.Error(), "server image user/entrypoint/ports contract: "+config.User) {
			t.Errorf("CheckContract(%+v) = %v; want a refusal", config, err)
		}
	}
	if err := CheckContract(ImageConfig{}, "runner-terraform"); !errors.Is(err, ErrImage) {
		t.Errorf("a runner target: %v", err)
	}
	server, err := ContractOf(TargetServerCover)
	if err != nil || server.User != "65532:65532" || !slices.Equal(server.Entrypoint, []string{Binary, "all"}) ||
		!maps.Equal(server.Ports, map[string]int{"api": 8080, "admin": 9090}) {
		t.Errorf("ContractOf(server-cover) = %+v, %v", server, err)
	}
	if worker, err := ContractOf(TargetWorker); err != nil || worker.Ports != nil {
		t.Errorf("ContractOf(worker) = %+v, %v; want no ports", worker, err)
	}
}
