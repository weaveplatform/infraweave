package runnerimage

import (
	"bytes"
	"encoding/json"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// published is a time after upstream.json's boundary.
const published = "2026-12-01T00:00:00Z"

// refreshRoot is a copy of the repository's deploy/images and generated
// pins without images.lock.json, so no publication is pending, with
// Terraform's default at 1.17.1, the only Terraform release seen, and
// revision 1.
func refreshRoot(t *testing.T) string {
	t.Helper()
	root := copyRepository(t, t.TempDir())
	removeFile(t, root, Directory+"/"+lockFile)
	editJSON(t, root, Directory+"/"+versionsFile, func(m map[string]any) {
		object(m, "tools", "terraform")["version"] = "1.17.1"
		m["revision"] = 1
	})
	editJSON(t, root, Directory+"/"+upstreamFile, func(m map[string]any) {
		object(m, "seen")["terraform"] = []any{"1.17.1"}
	})
	return root
}

func removeFile(t *testing.T, root, rel string) {
	t.Helper()
	if err := os.Remove(filepath.Join(root, filepath.FromSlash(rel))); err != nil {
		t.Fatal(err)
	}
}

// unchanged fails t naming each file that differs between before and
// after.
func unchanged(t *testing.T, what string, before, after map[string]string) {
	t.Helper()
	for _, rel := range slices.Sorted(maps.Keys(after)) {
		if before[rel] != after[rel] {
			t.Errorf("%s changed %s", what, rel)
		}
	}
	for rel := range before {
		if _, ok := after[rel]; !ok {
			t.Errorf("%s removed %s", what, rel)
		}
	}
}

// document reads the JSON document rel below root.
func document(t *testing.T, root, rel string) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(readFile(t, root, rel)), &m); err != nil {
		t.Fatal(err)
	}
	return m
}

// versionsOf are the versions of a document's list of tool entries.
func versionsOf(v any) []string {
	list, _ := v.([]any)
	out := make([]string, 0, len(list))
	for _, e := range list {
		entry, _ := e.(map[string]any)
		out = append(out, versionOf(entry))
	}
	return out
}

func TestUnitRefreshReleasesBackportsWithoutDowngradingTheDefaultAndARepeatChangesNothing(t *testing.T) {
	root := refreshRoot(t)
	f := newFakeUpstream(t)
	f.pages["hashicorp/terraform"] = [][]release{{
		{TagName: "v1.17.2", PublishedAt: published}, {TagName: "v1.16.6", PublishedAt: published},
	}}
	f.sums("terraform", "1.17.2", strings.Repeat("a", 64))
	f.sums("terraform", "1.16.6", strings.Repeat("a", 64))
	d := &dockerFake{}
	var stdout bytes.Buffer
	if err := Refresh(t.Context(), d.tools(root, &stdout), f.upstream("token"), root, false); err != nil {
		t.Fatal(err)
	}
	data := document(t, root, Directory+"/"+versionsFile)
	if v := versionOf(object(data, "tools", "terraform")); v != "1.17.2" {
		t.Errorf("terraform's default is %s; want 1.17.2", v)
	}
	if got := versionsOf(object(data, "cohorts")["terraform"]); !slices.Equal(got, []string{"1.16.6"}) {
		t.Errorf("terraform's other versions are %v; want [1.16.6]", got)
	}
	if data["revision"] != 2.0 {
		t.Errorf("revision %v; want 2", data["revision"])
	}
	if want := `{"new_releases":{"terraform":["1.16.6","1.17.2"]},"revision":2,"rebuild":false}` + "\n"; stdout.String() != want {
		t.Errorf("printed %q; want %q", stdout.String(), want)
	}
	if !strings.Contains(readFile(t, root, Directory+"/runner-terraform/Dockerfile"), "terraform/1.17.2/") {
		t.Error("the Terraform Dockerfile does not install the new default")
	}
	first := snapshot(t, root)
	stdout.Reset()
	if err := Refresh(t.Context(), d.tools(root, &stdout), f.upstream("token"), root, false); err != nil {
		t.Fatal(err)
	}
	unchanged(t, "a repeated refresh", first, snapshot(t, root))
	if want := "No new stable upstream releases; no PR or image rebuild.\n"; stdout.String() != want {
		t.Errorf("a repeated refresh printed %q; want %q", stdout.String(), want)
	}
	if len(d.lines()) != 0 {
		t.Errorf("ran %v", d.lines())
	}
}

func TestUnitRefreshChangesNothingWhenALaterLookupFails(t *testing.T) {
	root := refreshRoot(t)
	before := snapshot(t, root)
	f := newFakeUpstream(t)
	f.pages["hashicorp/terraform"] = [][]release{{{TagName: "v1.17.2", PublishedAt: published}}}
	f.sums("terraform", "1.17.2", strings.Repeat("a", 64))
	f.statuses["/graphql?opentofu/opentofu"] = []int{500, 500, 500}
	err := Refresh(t.Context(), (&dockerFake{}).tools(root, io.Discard), f.upstream(""), root, false)
	wantError(t, "a failed OpenTofu lookup", err, "unexpected status 500")
	unchanged(t, "a failed refresh", before, snapshot(t, root))
	if !slices.Contains(f.requests(), "GET /terraform/1.17.2/terraform_1.17.2_SHA256SUMS") {
		t.Errorf("Terraform was not looked up first: %v", f.requests())
	}
}

func TestUnitRefreshWaitsForThePreviousRecipesPublication(t *testing.T) {
	root := copyRepository(t, t.TempDir())
	recipe, err := Recipe(root)
	if err != nil {
		t.Fatal(err)
	}
	editJSON(t, root, Directory+"/"+lockFile, func(m map[string]any) {
		for _, kind := range Kinds {
			object(m, "images", kind)["recipe"] = recipe
		}
		object(m, "images", "pulumi")["recipe"] = strings.Repeat("0", 64)
	})
	before := snapshot(t, root)
	f := newFakeUpstream(t)
	var stdout bytes.Buffer
	if err := Refresh(t.Context(), (&dockerFake{}).tools(root, &stdout), f.upstream(""), root, true); err != nil {
		t.Fatal(err)
	}
	if want := "Previous recipe is awaiting successful publication and its pin PR; no overlapping update.\n"; stdout.String() != want {
		t.Errorf("printed %q; want %q", stdout.String(), want)
	}
	if len(f.requests()) != 0 {
		t.Errorf("looked up %v", f.requests())
	}
	unchanged(t, "a waiting refresh", before, snapshot(t, root))

	editJSON(t, root, Directory+"/"+lockFile, func(m map[string]any) { object(m, "images", "pulumi")["recipe"] = recipe })
	stdout.Reset()
	if err := Refresh(t.Context(), (&dockerFake{}).tools(root, &stdout), f.upstream(""), root, false); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(stdout.String(), "No new stable upstream releases") {
		t.Errorf("with the tree's recipe published, printed %q", stdout.String())
	}
}

func TestUnitRefreshRebuildMovesTheBaseToTheNewestAlpineAndItsDigest(t *testing.T) {
	root := copyRepository(t, t.TempDir())
	removeFile(t, root, Directory+"/"+lockFile)
	in, err := ReadInputs(root)
	if err != nil {
		t.Fatal(err)
	}
	ansible := in.Tools["ansible"].Version
	f := newFakeUpstream(t)
	f.alpine = []string{"3.25.1", "latest", "3.9.9", "3.25.10", "edge", "3.26.0_rc1", "3.25"}
	serveWheels(f, ansible)
	digest := "sha256:" + strings.Repeat("e", 64)
	d := resolver(t)
	inner := d.answer
	d.answer = func(args []string, stdout, stderr io.Writer) error {
		if args[0] == "buildx" {
			_, err := io.WriteString(stdout, `{"mediaType":"application/vnd.oci.image.index.v1+json","digest":"`+digest+`","size":1}`)
			return err
		}
		return inner(args, stdout, stderr)
	}
	var stdout bytes.Buffer
	if err := Refresh(t.Context(), d.tools(root, &stdout), f.upstream(""), root, true); err != nil {
		t.Fatal(err)
	}
	newBase := "alpine:3.25.10@" + digest
	want := []string{
		"docker buildx imagetools inspect alpine:3.25.10 --format {{json .Manifest}}",
		"docker run --rm -i --env VERSION=" + ansible + " " + newBase + " sh -e",
	}
	if !slices.Equal(d.lines(), want) {
		t.Errorf("ran %v; want %v", d.lines(), want)
	}
	data := document(t, root, Directory+"/"+versionsFile)
	if data["base"] != newBase || data["revision"] != float64(in.Revision+1) || len(object(data, "cohorts")) != 0 {
		t.Errorf("base %v, revision %v, cohorts %v; want %s, %d and none", data["base"], data["revision"], data["cohorts"], newBase, in.Revision+1)
	}
	if got := readFile(t, root, Directory+"/"+ansibleLock); got != lockOf(ansible) {
		t.Errorf("requirements.lock\n%s\nwant\n%s", got, lockOf(ansible))
	}
	for _, kind := range []string{"terraform", "ansible", "pulumi"} {
		if !strings.Contains(readFile(t, root, Directory+"/runner-"+kind+"/Dockerfile"), "FROM "+newBase+"\n") {
			t.Errorf("runner-%s's Dockerfile is not built from the new base", kind)
		}
	}
	line := `{"new_releases":{},"revision":` + strconv.Itoa(in.Revision+1) + `,"rebuild":true}` + "\n"
	if stdout.String() != line {
		t.Errorf("printed %q; want %q", stdout.String(), line)
	}
}

func TestUnitRefreshKeepsThePreviousCohortOfAReplacedDefault(t *testing.T) {
	root := copyRepository(t, t.TempDir())
	removeFile(t, root, Directory+"/"+lockFile)
	pinOpentofuDefault(t, root, "1.13.11")
	before, err := ReadInputs(root)
	if err != nil {
		t.Fatal(err)
	}
	f := newFakeUpstream(t)
	f.pages["opentofu/opentofu"] = [][]release{{{TagName: "v1.13.12", PublishedAt: published}}}
	f.pages["hashicorp/terraform"] = [][]release{{{TagName: "v1.16.7", PublishedAt: published}}}
	f.sums("opentofu", "1.13.12", strings.Repeat("a", 64))
	f.sums("terraform", "1.16.7", strings.Repeat("b", 64))
	if err := Refresh(t.Context(), (&dockerFake{}).tools(root, io.Discard), f.upstream(""), root, false); err != nil {
		t.Fatal(err)
	}
	after, err := ReadInputs(root)
	if err != nil {
		t.Fatal(err)
	}
	tofu := after.Tools["opentofu"]
	if tofu.Version != "1.13.12" || tofu.Previous == nil || tofu.Previous.Version != before.Tools["opentofu"].Previous.Version ||
		tofu.SHA256["tofu_1.13.12_linux_arm64.zip"] != strings.Repeat("a", 64) {
		t.Errorf("opentofu is %+v; want 1.13.12 keeping its previous version", tofu)
	}
	if terraform := after.Tools["terraform"]; terraform.Version != before.Tools["terraform"].Version ||
		terraform.Previous == nil || terraform.Previous.Version != before.Tools["terraform"].Previous.Version {
		t.Errorf("an older Terraform release replaced the default: %+v", terraform)
	}
	if got := after.Cohorts["terraform"]; len(got) != 1 || got[0].Version != "1.16.7" || got[0].SHA256["terraform_1.16.7_linux_amd64.zip"] != strings.Repeat("b", 64) {
		t.Errorf("terraform's other versions are %+v; want 1.16.7", got)
	}
	if got, ok := after.Cohorts["opentofu"]; !ok || len(got) != 0 {
		t.Errorf("opentofu's other versions are %+v; want an empty list", got)
	}
	if _, ok := after.Cohorts["pulumi"]; ok {
		t.Error("a tool without a release keeps its other versions; a refresh replaces them all")
	}
	seen := document(t, root, Directory+"/"+upstreamFile)
	if got := stringList(object(seen, "seen")["terraform"]); !slices.Equal(got, []string{"1.16.7", "1.17.2", "1.17.3"}) {
		t.Errorf("seen terraform %v", got)
	}
}

func TestUnitRefreshOfAnsibleWritesTheCohortAndTheSelectedLock(t *testing.T) {
	root := copyRepository(t, t.TempDir())
	removeFile(t, root, Directory+"/"+lockFile)
	in, err := ReadInputs(root)
	if err != nil {
		t.Fatal(err)
	}
	f := newFakeUpstream(t)
	for _, v := range []string{"2.22.2", "2.21.8", "2.22.1"} {
		f.ansible[v] = []map[string]any{{"yanked": false, "upload_time_iso_8601": published}}
	}
	serveWheels(f, "2.22.2", "2.21.8")
	d := resolver(t)
	if err := Refresh(t.Context(), d.tools(root, io.Discard), f.upstream(""), root, false); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"docker run --rm -i --env VERSION=2.21.8 " + in.Base + " sh -e",
		"docker run --rm -i --env VERSION=2.22.2 " + in.Base + " sh -e",
	}
	if !slices.Equal(d.lines(), want) {
		t.Errorf("ran %v; want %v, the selected version's lock reused", d.lines(), want)
	}
	after, err := ReadInputs(root)
	if err != nil {
		t.Fatal(err)
	}
	if after.Tools["ansible"].Version != "2.22.2" || len(after.Cohorts["ansible"]) != 1 || after.Cohorts["ansible"][0].Version != "2.21.8" ||
		after.Cohorts["ansible"][0].SHA256 != nil {
		t.Errorf("ansible %+v, other versions %+v", after.Tools["ansible"], after.Cohorts["ansible"])
	}
	for rel, version := range map[string]string{
		"runner-ansible/cohorts/2.21.8.lock": "2.21.8",
		"runner-ansible/cohorts/2.22.2.lock": "2.22.2",
		ansibleLock:                          "2.22.2",
	} {
		if got := readFile(t, root, Directory+"/"+rel); got != lockOf(version) {
			t.Errorf("%s\n%s\nwant\n%s", rel, got, lockOf(version))
		}
	}
}

func TestUnitVerifyUpstreamsRefusesChecksumsThatDiffer(t *testing.T) {
	root := copyRepository(t, t.TempDir())
	in, err := ReadInputs(root)
	if err != nil {
		t.Fatal(err)
	}
	f := newFakeUpstream(t)
	f.pages["pulumi/pulumi"] = [][]release{{{TagName: "v3.281.0", PublishedAt: published}}}
	for _, tool := range []string{"terraform", "opentofu", "terragrunt", "pulumi"} {
		path, _ := checksumFile(tool, in.Tools[tool].Version)
		lines := make([]string, 0, len(in.Tools[tool].SHA256))
		for name, sum := range in.Tools[tool].SHA256 {
			lines = append(lines, sum+"  "+name)
		}
		f.files[path] = strings.Join(lines, "\n") + "\n"
	}
	before := snapshot(t, root)
	var stdout bytes.Buffer
	if err := VerifyUpstreams(t.Context(), (&dockerFake{}).tools(root, &stdout), f.upstream(""), root); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSuffix(stdout.String(), "\n"), "\n")
	if len(lines) != 5 {
		t.Fatalf("printed %q; want five lines", stdout.String())
	}
	for i, tool := range UpstreamTools {
		var got struct {
			Tool       string   `json:"tool"`
			Discovered []string `json:"discovered_stable_releases"` //nolint:tagliatelle // the printed spelling
			Selected   string   `json:"selected_version"`           //nolint:tagliatelle // the printed spelling
			Verified   bool     `json:"verified"`
		}
		if err := json.Unmarshal([]byte(lines[i]), &got); err != nil || got.Tool != tool ||
			got.Selected != in.Tools[tool].Version || !got.Verified || got.Discovered == nil {
			t.Errorf("line %d: %s: %v", i, lines[i], err)
		}
		if tool == "pulumi" && !slices.Equal(got.Discovered, []string{"3.281.0"}) {
			t.Errorf("pulumi discovered %v", got.Discovered)
		}
	}
	unchanged(t, "a verification", before, snapshot(t, root))

	path, names := checksumFile("opentofu", in.Tools["opentofu"].Version)
	f.files[path] = strings.Repeat("0", 64) + "  " + names[0] + "\n" + in.Tools["opentofu"].SHA256[names[1]] + "  " + names[1] + "\n"
	err = VerifyUpstreams(t.Context(), (&dockerFake{}).tools(root, io.Discard), f.upstream(""), root)
	wantError(t, "a changed OpenTofu checksum", err, "opentofu: official checksums differ from the selected build inputs")
}
