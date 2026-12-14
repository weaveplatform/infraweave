package image

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Binary is where both images hold the infraweave binary.
const Binary = "/usr/local/bin/infraweave"

// Contract is what a deployment relies on of an image: who it runs as,
// what it starts and the ports it exposes.
type Contract struct {
	User       string
	Entrypoint []string
	// Ports are the exposed TCP ports by name; nil for none.
	Ports map[string]int
}

// The server's ports are server.listen's and server.admin_listen's
// defaults, which server.Dockerfile exposes and the smoke test leaves
// unset; a deployment's probes target the admin port.
const (
	apiPort   = 8080
	adminPort = 9090
)

// ContractOf is target's contract; a -cover target has its release
// target's.
func ContractOf(target string) (Contract, error) {
	switch strings.TrimSuffix(target, "-cover") {
	case TargetWorker:
		return Contract{User: "1983:1983", Entrypoint: []string{Binary}}, nil
	case TargetServer:
		return Contract{
			User: "65532:65532", Entrypoint: []string{Binary, "all"},
			Ports: map[string]int{"api": apiPort, "admin": adminPort},
		}, nil
	}
	return Contract{}, fmt.Errorf("%w: %s is none of %s, %s, %s and %s", ErrImage, target,
		TargetServer, TargetServerCover, TargetWorker, TargetWorkerCover)
}

// ImageConfig is the Config object docker image inspect prints.
//
//nolint:tagliatelle // Docker's spelling
type ImageConfig struct {
	User         string              `json:"User"`
	Entrypoint   []string            `json:"Entrypoint"`
	ExposedPorts map[string]struct{} `json:"ExposedPorts"`
	WorkingDir   string              `json:"WorkingDir"`
	Env          []string            `json:"Env"`
}

// CheckContract refuses an image whose user, entrypoint or exposed ports
// are not target's: a deployment of the server image passes only
// --config, so another entrypoint starts something else.
func CheckContract(config ImageConfig, target string) error {
	c, err := ContractOf(target)
	if err != nil {
		return err
	}
	exposed := slices.Sorted(maps.Keys(config.ExposedPorts))
	expected := make([]string, 0, len(c.Ports))
	for _, port := range c.Ports {
		expected = append(expected, strconv.Itoa(port)+"/tcp")
	}
	slices.Sort(expected)
	if config.User != c.User || !slices.Equal(config.Entrypoint, c.Entrypoint) || !slices.Equal(exposed, expected) {
		return fmt.Errorf("%w: %s image user/entrypoint/ports contract: %s %q %q",
			ErrImage, target, config.User, config.Entrypoint, exposed)
	}
	return nil
}

// fipsLine is the second line infraweave version prints; "latest" names
// an uncertified snapshot of the module.
var fipsLine = regexp.MustCompile(`^FIPS 140-3 mode (on|only), Go Cryptographic Module (\S+)$`)

// CheckVersion returns the Go Cryptographic Module that output, what
// infraweave version prints, names, and refuses a report of another
// build or of a binary without the certified module in FIPS 140-3 mode.
func CheckVersion(output, version, commit string) (module string, err error) {
	lines := strings.Split(strings.ReplaceAll(strings.TrimSpace(output), "\r\n", "\n"), "\n")
	if len(lines) != 2 {
		return "", fmt.Errorf("%w: unexpected version output: %s", ErrImage, output)
	}
	if !strings.HasPrefix(lines[0], "infraweave "+version+" (commit "+commit+", built ") {
		return "", fmt.Errorf("%w: the image holds another build: %s", ErrImage, lines[0])
	}
	m := fipsLine.FindStringSubmatch(lines[1])
	if m == nil || m[2] == "latest" {
		return "", fmt.Errorf("%w: the image's binary is not in FIPS 140-3 mode on a certified module: %s", ErrImage, lines[1])
	}
	return m[2], nil
}
