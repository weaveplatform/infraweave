package runnerimage

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
)

const candidate = "infraweave.test/infraweave-runner-x:check"

// mountOf is the bind mount of root's deploy/images the scripts run from.
func mountOf(root string) string {
	return "type=bind,src=" + filepath.Join(root, "deploy", "images") + ",dst=/opt/image-tests,readonly"
}

// scriptLine is the docker run of script for kind on platform with the
// tool version; before are the flags ahead of the platform, env the
// flags after the tool version.
func scriptLine(root, kind, platform, version, script, before string, env ...string) string {
	words := make([]string, 0, 8+len(env)+2)
	words = append(words, "docker run", before, "--platform", platform, "--mount", mountOf(root),
		"--env RUNNER_KIND="+kind, "--env RUNNER_TOOL_VERSION="+version)
	words = append(words, env...)
	words = append(words, candidate, "sh /opt/image-tests/tests/"+script)
	return strings.Join(words, " ")
}

func TestUnitContractRunsTheBakedToolsWithoutANetworkThenTheContract(t *testing.T) {
	root := copyRepository(t, t.TempDir())
	in, err := ReadInputs(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"terraform", "opentofu"} {
		for _, version := range []string{"", in.Tools[kind].Previous.Version} {
			d := &dockerFake{}
			var stdout bytes.Buffer
			s := ContractSettings{Kind: kind, Reference: candidate, Platform: "linux/arm64", Version: version}
			if err := Contract(t.Context(), d.tools(root, &stdout), s); err != nil {
				t.Fatalf("%s %q: %v", kind, version, err)
			}
			baked := version
			if baked == "" {
				baked = in.Tools[kind].Version
			}
			want := []string{
				scriptLine(root, kind, "linux/arm64", baked, "baked-tools.sh", "--rm --network none"),
				scriptLine(root, kind, "linux/arm64", version, "contract.sh", "--rm"),
			}
			if !slices.Equal(d.lines(), want) {
				t.Errorf("%s %q ran\n%s\nwant\n%s", kind, version, strings.Join(d.lines(), "\n"), strings.Join(want, "\n"))
			}
			if want := candidate + " (linux/arm64): " + kind + " contract passed\n"; stdout.String() != want {
				t.Errorf("%s printed %q; want %q", kind, stdout.String(), want)
			}
		}
	}
}

func TestUnitContractRunsOnlyTheContractForPulumi(t *testing.T) {
	root := t.TempDir()
	d := &dockerFake{answer: func(_ []string, stdout, stderr io.Writer) error {
		_, _ = io.WriteString(stdout, "Pulumi programs passed\n")
		_, err := io.WriteString(stderr, "npm notice\n")
		return err
	}}
	var stdout bytes.Buffer
	if err := Contract(t.Context(), d.tools(root, &stdout), ContractSettings{Kind: "pulumi", Reference: candidate, Platform: "linux/amd64"}); err != nil {
		t.Fatal(err)
	}
	if want := []string{scriptLine(root, "pulumi", "linux/amd64", "", "contract.sh", "--rm")}; !slices.Equal(d.lines(), want) {
		t.Errorf("ran %v; want %v", d.lines(), want)
	}
	if want := "Pulumi programs passed\n" + candidate + " (linux/amd64): pulumi contract passed\n"; stdout.String() != want {
		t.Errorf("printed %q; want the script's output, then %q", stdout.String(), want)
	}
}

// ansibleDocker is a docker fake for the Ansible contract: its docker cp
// writes records, by phase, into the directory it is given, and its
// docker run of contract.sh fails with script when set.
type ansibleDocker struct {
	*dockerFake
	records map[string][]byte
	script  error
	// copiedTo is the directory docker cp wrote to.
	copiedTo string
}

func newAnsibleDocker(t *testing.T) *ansibleDocker {
	t.Helper()
	a := &ansibleDocker{dockerFake: &dockerFake{}, records: map[string][]byte{}}
	for _, phase := range Phases {
		a.records[phase] = ansibleRecord(t, phase)
	}
	a.answer = func(args []string, _, _ io.Writer) error {
		switch args[0] {
		case "run":
			return a.script
		case "cp":
			a.copiedTo = args[2]
			for phase, raw := range a.records {
				if err := os.WriteFile(filepath.Join(args[2], phase+".jsonl"), raw, 0o600); err != nil {
					return err
				}
			}
		}
		return nil
	}
	return a
}

var containerName = regexp.MustCompile(`--name (infraweave-contract-[0-9a-f]{12}) `)

// ran checks that a ran the contract in a named container, then each
// command of then, the container's name in place of NAME, and returns the
// name.
func (a *ansibleDocker) ran(t *testing.T, root string, then ...string) string {
	t.Helper()
	lines := a.lines()
	if len(lines) == 0 {
		t.Fatal("ran nothing")
	}
	m := containerName.FindStringSubmatch(lines[0])
	if m == nil {
		t.Fatalf("the contract ran without a container name: %s", lines[0])
	}
	want := make([]string, 0, 1+len(then))
	want = append(want, scriptLine(root, "ansible", "linux/arm64", "2.21.7", "contract.sh", "--name "+m[1],
		"--env INFRAWEAVE_ANSIBLE_RECORD_DIR=/tmp/infraweave-ansible-records"))
	for _, l := range then {
		want = append(want, strings.ReplaceAll(l, "NAME", m[1]))
	}
	if !slices.Equal(lines, want) {
		t.Errorf("ran\n%s\nwant\n%s", strings.Join(lines, "\n"), strings.Join(want, "\n"))
	}
	return m[1]
}

func TestUnitContractChecksTheAnsibleRecordsItCopiedOutAndRemovesTheContainer(t *testing.T) {
	root := t.TempDir()
	s := ContractSettings{Kind: "ansible", Reference: candidate, Platform: "linux/arm64", Version: "2.21.7"}

	a := newAnsibleDocker(t)
	var stdout bytes.Buffer
	if err := Contract(t.Context(), a.tools(root, &stdout), s); err != nil {
		t.Fatal(err)
	}
	a.ran(t, root, "docker cp NAME:/tmp/infraweave-ansible-records/. "+a.copiedTo, "docker rm --force NAME")
	for _, phase := range Phases {
		if want := "ansible (linux/arm64): the " + phase + " phase's record passed\n"; !strings.Contains(stdout.String(), want) {
			t.Errorf("printed %q; want %q", stdout.String(), want)
		}
	}
	if !strings.HasSuffix(stdout.String(), candidate+" (linux/arm64): ansible contract passed\n") {
		t.Errorf("printed %q", stdout.String())
	}
	if _, err := os.Stat(a.copiedTo); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the records' directory %s remains: %v", a.copiedTo, err)
	}

	a = newAnsibleDocker(t)
	a.script = &command.ExitError{Code: 1}
	err := Contract(t.Context(), a.tools(root, io.Discard), s)
	wantError(t, "a failed script", err, "ansible (linux/arm64): tests/contract.sh: exit status 1")
	a.ran(t, root, "docker rm --force NAME")

	a = newAnsibleDocker(t)
	r := records(t, a.records[phaseFail])
	stats(r)["failures"] = map[string]any{}
	a.records[phaseFail] = encode(t, r)
	err = Contract(t.Context(), a.tools(root, io.Discard), s)
	wantError(t, "a bad record", err, "ansible (linux/arm64): runner image: ansible record (fail): stats failures.localhost is 0; want 1")
	a.ran(t, root, "docker cp NAME:/tmp/infraweave-ansible-records/. "+a.copiedTo, "docker rm --force NAME")

	a = newAnsibleDocker(t)
	delete(a.records, phaseApply)
	err = Contract(t.Context(), a.tools(root, io.Discard), s)
	wantError(t, "a missing record", err, "apply.jsonl")
	a.ran(t, root, "docker cp NAME:/tmp/infraweave-ansible-records/. "+a.copiedTo, "docker rm --force NAME")

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	a = newAnsibleDocker(t)
	a.script = errors.New("interrupted")
	inner := a.answer
	a.answer = func(args []string, stdout, stderr io.Writer) error {
		if args[0] == "run" {
			cancel()
		}
		return inner(args, stdout, stderr)
	}
	if err := Contract(ctx, a.tools(root, io.Discard), s); err == nil {
		t.Error("an interrupted contract passed")
	}
	a.ran(t, root, "docker rm --force NAME")
}

// testSupportDocker is a docker fake for the test-support image: docker
// image inspect prints config's user and working directory, and docker
// run of /bin/sh exits with shell after printing shellErr.
func testSupportDocker(user, workdir string, shell error, shellErr string) *dockerFake {
	return &dockerFake{answer: func(args []string, stdout, stderr io.Writer) error {
		if args[0] == "image" {
			_, err := fmt.Fprintf(stdout, `[{"Id":"sha256:1","Config":{"User":%q,"WorkingDir":%q,"Env":["PATH=/"]}}]`, user, workdir)
			return err
		}
		_, _ = io.WriteString(stderr, shellErr)
		return shell
	}}
}

func TestUnitContractRefusesATestSupportImageWithAShellOrAnotherUser(t *testing.T) {
	root := t.TempDir()
	s := ContractSettings{Kind: "test-support", Reference: candidate, Platform: "linux/arm64"}
	noShell := `docker: Error response from daemon: failed to create task: exec: "/bin/sh": stat /bin/sh: No Such File or directory` + "\n"

	d := testSupportDocker("1983:1983", "/mnt/workspace", &command.ExitError{Code: 127}, noShell)
	var stdout bytes.Buffer
	if err := Contract(t.Context(), d.tools(root, &stdout), s); err != nil {
		t.Fatal(err)
	}
	want := []string{"docker image inspect " + candidate, "docker run --rm --platform linux/arm64 " + candidate + " /bin/sh"}
	if !slices.Equal(d.lines(), want) {
		t.Errorf("ran %v; want %v", d.lines(), want)
	}
	if !strings.HasSuffix(stdout.String(), candidate+" (linux/arm64): test-support contract passed\n") {
		t.Errorf("printed %q", stdout.String())
	}

	for name, row := range map[string]struct {
		d    *dockerFake
		want string
	}{
		"a shell":            {testSupportDocker("1983:1983", "/mnt/workspace", nil, ""), "test-support must have no shell"},
		"another failure":    {testSupportDocker("1983:1983", "/mnt/workspace", &command.ExitError{Code: 125}, "docker: no space left\n"), "test-support must have no shell: docker: no space left"},
		"another user":       {testSupportDocker("0:0", "/mnt/workspace", nil, ""), "test-support user/workspace contract"},
		"another workspace":  {testSupportDocker("1983:1983", "/", nil, ""), "test-support user/workspace contract"},
		"a failed shell run": {testSupportDocker("1983:1983", "/mnt/workspace", errors.New("daemon gone"), ""), "daemon gone"},
	} {
		err := Contract(t.Context(), row.d.tools(root, io.Discard), s)
		wantError(t, name, err, row.want)
		if strings.HasPrefix(name, "another u") || strings.HasPrefix(name, "another w") {
			if len(row.d.lines()) != 1 {
				t.Errorf("%s: ran %v; want only the inspection", name, row.d.lines())
			}
		}
	}
	notOne := &dockerFake{answer: func(_ []string, stdout, _ io.Writer) error {
		_, err := io.WriteString(stdout, "[]")
		return err
	}}
	wantError(t, "no image", Contract(t.Context(), notOne.tools(root, io.Discard), s), "printed 0 images; want one")
}

func TestUnitContractRefusesAnUnknownKindOrPlatform(t *testing.T) {
	for _, s := range []ContractSettings{
		{Kind: "helm", Reference: candidate, Platform: "linux/amd64"},
		{Kind: "terraform", Reference: candidate, Platform: "linux/s390x"},
		{Kind: "terraform", Reference: candidate},
	} {
		d := &dockerFake{}
		err := Contract(t.Context(), d.tools(t.TempDir(), io.Discard), s)
		wantError(t, s.Kind+" "+s.Platform, err, "is none of the")
		if len(d.lines()) != 0 {
			t.Errorf("%+v: ran %v", s, d.lines())
		}
	}
}

func TestUnitContractFailsNamingTheKindThePlatformAndTheScript(t *testing.T) {
	d := &dockerFake{answer: func(_ []string, _, stderr io.Writer) error {
		_, _ = io.WriteString(stderr, "Error: Failed to install provider\n")
		return &command.ExitError{Code: 1}
	}}
	err := Contract(t.Context(), d.tools(t.TempDir(), io.Discard),
		ContractSettings{Kind: "opentofu", Reference: candidate, Platform: "linux/arm64", Version: "1.6.3"})
	wantError(t, "a failed baked-tools.sh", err, "opentofu (linux/arm64): tests/baked-tools.sh: exit status 1\nError: Failed to install provider")
	if len(d.lines()) != 1 {
		t.Errorf("ran %v after the failure", d.lines())
	}
	d = &dockerFake{answer: func([]string, io.Writer, io.Writer) error { return &command.ExitError{Code: 2} }}
	err = Contract(t.Context(), d.tools(t.TempDir(), io.Discard), ContractSettings{Kind: "pulumi", Reference: candidate, Platform: "linux/amd64"})
	wantError(t, "a failed contract.sh", err, "pulumi (linux/amd64): tests/contract.sh: exit status 2")
	err = Contract(t.Context(), d.tools(t.TempDir(), io.Discard), ContractSettings{Kind: "terraform", Reference: candidate, Platform: "linux/amd64"})
	wantError(t, "no versions.json", err, "versions.json")
}

func TestUnitCheckTestSupportRefusesAnotherUserOrWorkspace(t *testing.T) {
	if err := CheckTestSupport(ImageConfig{User: "1983:1983", WorkingDir: "/mnt/workspace"}); err != nil {
		t.Errorf("the contract's image: %v", err)
	}
	for _, c := range []ImageConfig{
		{User: "1983", WorkingDir: "/mnt/workspace"},
		{User: "1983:1983", WorkingDir: "/mnt/workspace/"},
		{},
	} {
		if err := CheckTestSupport(c); !errors.Is(err, ErrRunnerImage) || !strings.Contains(err.Error(), "test-support user/workspace contract") {
			t.Errorf("%+v: %v", c, err)
		}
	}
}
