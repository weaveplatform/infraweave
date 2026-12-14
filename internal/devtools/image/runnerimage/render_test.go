package runnerimage

import (
	"strconv"
	"strings"
	"testing"
)

func TestUnitRenderACohortReplacesTheBakedVersionAndBothChecksums(t *testing.T) {
	root := copyRepository(t, t.TempDir())
	in, err := ReadInputs(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ kind, binary string }{{"terraform", "terraform"}, {"opentofu", "tofu"}} {
		t.Run(c.kind, func(t *testing.T) {
			current := readFile(t, root, Directory+"/runner-"+c.kind+"/Dockerfile")
			previous := in.Tools[c.kind].Previous
			if previous == nil {
				t.Fatalf("versions.json has no previous %s", c.kind)
			}
			rendered, err := Render(c.kind, current, in, previous)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(rendered, `image.version="`+previous.Version+`"`) {
				t.Errorf("the version label is not %s:\n%s", previous.Version, rendered)
			}
			for _, arch := range []string{"amd64", "arm64"} {
				sum := previous.SHA256[c.binary+"_"+previous.Version+"_linux_"+arch+".zip"]
				if sum == "" || !strings.Contains(rendered, arch+") sum="+sum) {
					t.Errorf("%s's checksum %q is not rendered:\n%s", arch, sum, rendered)
				}
			}
			if strings.Contains(rendered, in.Tools[c.kind].Version) {
				t.Errorf("the default version %s is left:\n%s", in.Tools[c.kind].Version, rendered)
			}
			again, err := Render(c.kind, rendered, in, previous)
			if err != nil || again != rendered {
				t.Errorf("rendering again changed the Dockerfile (%v)", err)
			}
			if got, want := in.Tag(c.kind, previous.Version), previous.Version+"-r"+strconv.Itoa(in.Revision); got != want {
				t.Errorf("Tag = %s; want %s", got, want)
			}
		})
	}
}

func TestUnitRenderPulumiReplacesBothArchitecturesChecksums(t *testing.T) {
	in := Inputs{Base: "alpine:3.99.0@sha256:" + strings.Repeat("0", 64)}
	tool := &Tool{Version: "3.2.1", SHA256: map[string]string{
		"pulumi-v3.2.1-linux-x64.tar.gz":   strings.Repeat("a", 64),
		"pulumi-v3.2.1-linux-arm64.tar.gz": strings.Repeat("b", 64),
	}}
	before := "FROM alpine:3.1.0@sha256:" + strings.Repeat("f", 64) + "\n" +
		"      amd64) arch=x64; sum=" + strings.Repeat("1", 64) + " ;; \\\n" +
		"      arm64) arch=arm64; sum=" + strings.Repeat("2", 64) + " ;; \\\n" +
		` && curl "https://github.com/pulumi/pulumi/releases/download/v3.0.0/pulumi-v3.0.0-linux-${arch}.tar.gz"` + "\n"
	want := "FROM " + in.Base + "\n" +
		"      amd64) arch=x64; sum=" + strings.Repeat("a", 64) + " ;; \\\n" +
		"      arm64) arch=arm64; sum=" + strings.Repeat("b", 64) + " ;; \\\n" +
		` && curl "https://github.com/pulumi/pulumi/releases/download/v3.2.1/pulumi-v3.2.1-linux-${arch}.tar.gz"` + "\n"
	got, err := Render("pulumi", before, in, tool)
	if err != nil || got != want {
		t.Errorf("Render = %v\n%s\nwant\n%s", err, got, want)
	}

	delete(tool.SHA256, "pulumi-v3.2.1-linux-arm64.tar.gz")
	_, err = Render("pulumi", before, in, tool)
	wantError(t, "a missing checksum", err, "lists no SHA-256 of pulumi-v3.2.1-linux-arm64.tar.gz")
	_, err = Render("pulumi", before, in, nil)
	wantError(t, "no tool", err, "versions.json has no pulumi")
}

func TestUnitRenderLeavesTestSupportsScratchBaseAndPinsAnsiblesBase(t *testing.T) {
	in := Inputs{Base: "alpine:3.99.0@sha256:" + strings.Repeat("0", 64)}
	scratch := "FROM scratch\nFROM alpine:3.1.0@sha256:" + strings.Repeat("f", 64) + "\n"
	if got, err := Render("test-support", scratch, in, nil); err != nil || got != scratch {
		t.Errorf("test-support: %v\n%s", err, got)
	}
	got, err := Render("ansible", scratch, in, &Tool{Version: "2.22.1"})
	if want := "FROM scratch\nFROM " + in.Base + "\n"; err != nil || got != want {
		t.Errorf("ansible: %v\n%s\nwant\n%s", err, got, want)
	}
}
