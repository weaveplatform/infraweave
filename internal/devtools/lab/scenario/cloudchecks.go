package scenario

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/test/lab/evidence"
	"github.com/weaveplatform/infraweave/test/lab/suite"
)

// RunCloudChecks runs every selected test with each test principal's own
// credentials and reports only scrubbed logs and coverage.
func (l Lab) RunCloudChecks(ctx context.Context, o Options, cloud string, checks suite.CloudChecks, refs, fixture map[string]string) error {
	for _, output := range checks.Outputs {
		if fixture["INFRAWEAVE_TEST_"+output] == "" {
			return fmt.Errorf("%w: fixture did not supply %s", ErrOptions, output)
		}
	}
	if len(fixture) != len(checks.Outputs) {
		return fmt.Errorf("%w: fixture supplied unrecognised test inputs", ErrOptions)
	}
	var err error
	for _, identity := range checks.Identities {
		err = errors.Join(err, l.runCloudIdentity(ctx, o, cloud, identity, refs[identity], checks, fixture))
	}
	return err
}

func (l Lab) runCloudIdentity(ctx context.Context, o Options, cloud, identity, ref string, checks suite.CloudChecks, fixture map[string]string) error {
	if ref == "" {
		return fmt.Errorf("%w: no %s test credentials", ErrOptions, identity)
	}
	cover := filepath.Join(o.Directory, CoverLab, identity)
	if err := os.MkdirAll(cover, 0o700); err != nil {
		return fmt.Errorf("prepare fixture coverage: %w", err)
	}
	var names []string
	var packages []string
	for _, p := range slices.Sorted(maps.Keys(checks.Packages)) {
		packages = append(packages, "./internal/platform/"+p)
		for _, test := range checks.Packages[p] {
			if !slices.Contains(names, test) {
				names = append(names, regexp.QuoteMeta(test))
			}
		}
	}
	args := make([]string, 0, 8+len(packages))
	args = append(args, "test", "-json", "-count=1", "-timeout=10m", "-run", "^("+strings.Join(names, "|")+")$",
		"-covermode=atomic", "-coverprofile="+filepath.Join(cover, "coverage.out"))
	args = append(args, packages...)
	env := fixtureEnvironment(o.Environ, cloud, identity, ref, fixture)
	if o.FIPS {
		env = append(env, FIPSEnv...)
	}
	var stdout, stderr bytes.Buffer
	err := command.Run(ctx, l.Commands, command.Spec{
		Path: l.Go, Args: args, Dir: o.Root, Env: env, Bound: 15 * time.Minute,
		Label: "go test " + identity, Where: cloud, Progress: l.Progress, Stdout: &stdout, Stderr: &stderr,
	})
	proofErr := verifyCloudChecks(checks, stdout.Bytes())
	if o.Redactor == nil {
		o.Redactor = &evidence.Redactor{}
	}
	o.Redactor.Secret(ref, "[credential reference]")
	log := o.Redactor.Scrub(stdout.String() + stderr.String())
	return errors.Join(err, proofErr, evidence.Publish(o.Directory, identity+"-go-test.log", log, nil))
}

func fixtureEnvironment(base []string, cloud, identity, ref string, fixture map[string]string) []string {
	env := make([]string, 0, len(base)+len(fixture)+5)
	for _, entry := range base {
		key, _, _ := strings.Cut(entry, "=")
		switch key {
		case "AWS_CONFIG_FILE", "AWS_SHARED_CREDENTIALS_FILE":
			if cloud != "aws" {
				continue
			}
		case "GOWORK", "GOFLAGS", "GOFIPS140", "GODEBUG", "ACTIONS_ID_TOKEN_REQUEST_TOKEN", "ACTIONS_ID_TOKEN_REQUEST_URL", "GH_TOKEN", "GITHUB_TOKEN":
			continue
		default:
			if strings.HasPrefix(key, "INFRAWEAVE_TEST_") || strings.HasPrefix(key, "AWS_") ||
				strings.HasPrefix(key, "AZURE_") || strings.HasPrefix(key, "ARM_") ||
				strings.HasPrefix(key, "GOOGLE_") || strings.HasPrefix(key, "CLOUDSDK_") {
				continue
			}
		}
		env = append(env, entry)
	}
	env = append(env, "GOWORK=off", "INFRAWEAVE_TEST_CLOUD_IDENTITY="+identity)
	for _, name := range slices.Sorted(maps.Keys(fixture)) {
		env = append(env, name+"="+fixture[name])
	}
	switch cloud {
	case "aws":
		env = append(env, "AWS_PROFILE="+ref, "AWS_EC2_METADATA_DISABLED=true")
	case "azure":
		env = append(env, "AZURE_CONFIG_DIR="+ref, "AZURE_TOKEN_CREDENTIALS=AzureCLICredential")
	case "google":
		env = append(env, "GOOGLE_APPLICATION_CREDENTIALS="+ref)
	}
	return env
}

func verifyCloudChecks(c suite.CloudChecks, raw []byte) error {
	passed := make(map[string]bool)
	scan := bufio.NewScanner(bytes.NewReader(raw))
	scan.Buffer(make([]byte, 0, 4096), 1<<20)
	for scan.Scan() {
		var event struct {
			Action  string `json:"Action"`  //nolint:tagliatelle // go test event keys
			Package string `json:"Package"` //nolint:tagliatelle // go test event keys
			Test    string `json:"Test"`    //nolint:tagliatelle // go test event keys
		}
		if json.Unmarshal(scan.Bytes(), &event) != nil {
			return fmt.Errorf("%w: malformed Go test evidence", ErrFailed)
		}
		if event.Action == "pass" {
			passed[event.Package+"/"+event.Test] = true
		}
	}
	if err := scan.Err(); err != nil {
		return fmt.Errorf("read Go test evidence: %w", err)
	}
	for _, pkg := range slices.Sorted(maps.Keys(c.Packages)) {
		for _, test := range c.Packages[pkg] {
			if !passed[Module+"/internal/platform/"+pkg+"/"+test] {
				return fmt.Errorf("%w: %s in %s did not pass", ErrFailed, test, pkg)
			}
		}
	}
	return nil
}
