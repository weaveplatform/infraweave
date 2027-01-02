package runnerimage

import (
	"bytes"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/image"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

// publication is a copy of the repository and a fake registry holding a
// pushed candidate of each image of its matrix, whose images.json files
// are in metadata.
type publication struct {
	root, metadata, recipe string
	in                     Inputs
	f                      *fakeRegistry
	stdout                 bytes.Buffer
}

// newPublication pushes every candidate of the repository's matrix, with
// edit applied to its versions.json first when set.
func newPublication(t *testing.T, edit func(map[string]any)) *publication {
	t.Helper()
	p := &publication{root: copyRepository(t, t.TempDir()), metadata: t.TempDir(), f: newFakeRegistry(t)}
	if edit != nil {
		editJSON(t, p.root, Directory+"/versions.json", edit)
	}
	var err error
	if p.in, err = ReadInputs(p.root); err != nil {
		t.Fatal(err)
	}
	if p.recipe, err = Recipe(p.root); err != nil {
		t.Fatal(err)
	}
	for _, c := range p.in.Matrix() {
		ref := p.f.push(c.Kind, c.ID, p.recipe)
		p.images(t, c.ID, image.RunnerPrefix+c.Kind, ref)
	}
	return p
}

// withoutCohorts empties the approved other versions, whatever the
// committed inputs hold.
func withoutCohorts(m map[string]any) { m["cohorts"] = map[string]any{} }

// withCohort adds terraform's previous version as an approved other
// version.
func withCohort(m map[string]any) {
	previous := object(m, "tools", "terraform", "previous")
	m["cohorts"] = map[string]any{"terraform": []any{previous}}
}

// images writes the images.json of candidate id naming target as ref.
func (p *publication) images(t *testing.T, id, target, ref string) {
	t.Helper()
	im := image.Images{Schema: image.ImagesSchema, Images: map[string]string{target: ref}}
	if err := im.Write(filepath.Join(p.metadata, id+".json")); err != nil {
		t.Fatal(err)
	}
}

func (p *publication) tools() image.Tools { return p.f.tools(p.root, &p.stdout) }

// record writes the candidates' lock and returns its path.
func (p *publication) record(t *testing.T) string {
	t.Helper()
	lock := filepath.Join(t.TempDir(), "candidate-lock.json")
	if err := Record(t.Context(), p.tools(), p.root, p.metadata, lock); err != nil {
		t.Fatal(err)
	}
	return lock
}

// rewrite applies edit to the lock at path.
func rewrite(t *testing.T, path string, edit func(*Lock)) {
	t.Helper()
	l, err := ReadLock(path)
	if err != nil {
		t.Fatal(err)
	}
	edit(&l)
	if err := image.WriteJSON(path, l); err != nil {
		t.Fatal(err)
	}
}

// creates are the imagetools create commands the fake ran.
func creates(lines []string) []string {
	var out []string
	for _, l := range lines {
		if strings.HasPrefix(l, "docker buildx imagetools create") {
			out = append(out, l)
		}
	}
	return out
}

func TestUnitRecordFilesDefaultsUnderImagesAndCohortsUnderReleases(t *testing.T) {
	p := newPublication(t, withCohort)
	l, err := ReadLock(p.record(t))
	if err != nil {
		t.Fatal(err)
	}
	if got := slices.Sorted(maps.Keys(l.Images)); !slices.Equal(got, slices.Sorted(slices.Values(Kinds))) || l.Schema != 1 {
		t.Errorf("schema %d, images %v; want every kind", l.Schema, got)
	}
	previous := p.in.Tools["terraform"].Previous.Version
	if len(l.Releases) != 1 || l.Releases[0].Kind != "terraform" || l.Releases[0].Version != previous ||
		l.Releases[0].Tag != p.in.Tag("terraform", previous) {
		t.Errorf("releases %+v; want terraform %s", l.Releases, previous)
	}
	entries := make([]Entry, 0, len(Kinds)+len(l.Releases))
	for _, kind := range Kinds {
		entries = append(entries, l.Images[kind])
	}
	for _, e := range append(entries, l.Releases...) {
		if e.Recipe != p.recipe || e.Source != p.f.source || len(e.Platforms) != 2 || !pinnedPackage(e.Kind).MatchString(e.Reference) {
			t.Errorf("entry %+v; want recipe %s, source %s and both platforms", e, p.recipe, p.f.source)
		}
	}
	if l.Images["test-support"].Tag != p.in.Tag("test-support", "") || l.Images["terraform"].Version != p.in.Tools["terraform"].Version {
		t.Errorf("test-support %+v, terraform %+v", l.Images["test-support"], l.Images["terraform"])
	}

	raw, err := repofiles.Read(t, newPublication(t, withoutCohorts).record(t))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"releases": []`) || !strings.HasSuffix(string(raw), "}\n") {
		t.Errorf("a matrix without other versions wrote\n%s", raw)
	}
}

func TestUnitRecordRefusesAnotherPackageOrAMissingPlatform(t *testing.T) {
	output := filepath.Join(t.TempDir(), "lock.json")
	p := newPublication(t, nil)
	p.images(t, "pulumi", "runner-pulumi", Registry+"terraform@"+hexOf("pulumi"))
	wantError(t, "another kind's package", Record(t.Context(), p.tools(), p.root, p.metadata, output), "pulumi: unexpected candidate package")
	p.images(t, "pulumi", "runner-terraform", p.f.push("pulumi", "pulumi", p.recipe))
	wantError(t, "another target", Record(t.Context(), p.tools(), p.root, p.metadata, output), "pulumi: unexpected candidate package")

	p = newPublication(t, nil)
	digest := hexOf("ansible")
	delete(p.f.indexes[digest].platforms, "linux/arm64")
	wantError(t, "one platform", Record(t.Context(), p.tools(), p.root, p.metadata, output), "ansible: ")

	p = newPublication(t, nil)
	if err := os.Remove(filepath.Join(p.metadata, "opentofu.json")); err != nil {
		t.Fatal(err)
	}
	wantError(t, "a missing images.json", Record(t.Context(), p.tools(), p.root, p.metadata, output), "opentofu: ")
	if _, err := os.Stat(output); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a refused record wrote %s: %v", output, err)
	}

	p = newPublication(t, nil)
	p.f.fail["git rev-parse"] = "fatal: not a git repository\n"
	wantError(t, "no source revision", Record(t.Context(), p.tools(), p.root, p.metadata, output), "not a git repository")
	if err := Record(t.Context(), p.tools(), t.TempDir(), p.metadata, output); err == nil {
		t.Error("a root without versions.json recorded a lock")
	}
}

func TestUnitLockReusableOnlyWhenEveryImageHasTheCurrentRecipe(t *testing.T) {
	p := newPublication(t, nil)
	consumer := filepath.Join(p.root, filepath.FromSlash(Directory), lockFile)
	if err := os.Rename(p.record(t), consumer); err != nil {
		t.Fatal(err)
	}
	if reusable, err := LockReusable(p.root); err != nil || !reusable {
		t.Errorf("a lock of the current recipe: %v, %v", reusable, err)
	}
	rewrite(t, consumer, func(l *Lock) {
		e := l.Images["pulumi"]
		e.Recipe = strings.Repeat("0", 64)
		l.Images["pulumi"] = e
	})
	if reusable, err := LockReusable(p.root); err != nil || reusable {
		t.Errorf("a lock with another recipe: %v, %v", reusable, err)
	}
	if err := os.WriteFile(consumer, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LockReusable(p.root); err == nil {
		t.Error("a malformed lock was read")
	}
}

func TestUnitLockReusableIsFalseWithoutALock(t *testing.T) {
	root := copyRepository(t, t.TempDir())
	if err := os.Remove(filepath.Join(root, filepath.FromSlash(Directory), lockFile)); err != nil {
		t.Fatal(err)
	}
	if reusable, err := LockReusable(root); err != nil || reusable {
		t.Errorf("no lock: %v, %v", reusable, err)
	}
	writeFile(t, root, Directory+"/"+lockFile, `{"schema": 1, "images": {}, "releases": []}`+"\n")
	if err := os.Remove(filepath.Join(root, filepath.FromSlash(image.BakeFile))); err != nil {
		t.Fatal(err)
	}
	writeFile(t, root, image.BakeFile, "target {")
	if _, err := LockReusable(root); err == nil {
		t.Error("a recipe that cannot be computed was compared")
	}
}

func TestUnitVerifyCandidateChecksEveryImageAndRelease(t *testing.T) {
	p := newPublication(t, withCohort)
	lock := p.record(t)
	before := len(p.f.lines())
	if err := VerifyCandidate(t.Context(), p.tools(), lock); err != nil {
		t.Fatal(err)
	}
	l, err := ReadLock(lock)
	if err != nil {
		t.Fatal(err)
	}
	want := make([]string, 0, 4*len(l.entries()))
	for _, ke := range l.entries() {
		ref := ke.entry.Reference
		want = append(want,
			"docker buildx imagetools inspect "+ref+" --format {{json .SBOM}}",
			"docker buildx imagetools inspect "+ref+" --format {{json .Provenance}}",
			"docker --config CONFIG pull --platform linux/amd64 "+ref,
			"docker --config CONFIG pull --platform linux/arm64 "+ref)
	}
	if got := p.f.lines()[before:]; !slices.Equal(got, want) {
		t.Errorf("ran\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if ke := l.entries(); ke[0].kind != "ansible" || ke[len(ke)-1].entry.Version != p.in.Tools["terraform"].Previous.Version {
		t.Errorf("order %v; want sorted kinds, then the releases", ke)
	}

	rewrite(t, lock, func(l *Lock) { l.Releases[0].Source = strings.Repeat("d", 40) })
	wantError(t, "a release of another source", VerifyCandidate(t.Context(), p.tools(), lock), "provenance does not match approved recipe/source")
	rewrite(t, lock, func(l *Lock) { l.Releases = nil })
	p.f.fail["pull --platform linux/arm64 "+Registry+"test-support"] = "Error response from daemon: unauthorized\n"
	wantError(t, "a private image", VerifyCandidate(t.Context(), p.tools(), lock), "unauthorized")
	if err := VerifyCandidate(t.Context(), p.tools(), filepath.Join(t.TempDir(), "none.json")); err == nil {
		t.Error("a missing lock was verified")
	}
}

func TestUnitRegistryTagReadsAbsenceOnlyFromNotFound(t *testing.T) {
	p := newPublication(t, nil)
	ref := p.f.push("terraform", "tagged", p.recipe)
	p.f.tags[Registry+"terraform:held"] = digestOf(ref)
	for _, row := range []struct {
		name, reference, stderr string
		found                   bool
		err                     string
	}{
		{name: "found", reference: Registry + "terraform:held", found: true},
		{name: "not found", reference: Registry + "terraform:absent"},
		{name: "MANIFEST_UNKNOWN", reference: Registry + "terraform:unknown", stderr: "ERROR: MANIFEST_UNKNOWN: manifest unknown\n"},
		{name: "unauthorized", reference: Registry + "terraform:denied", stderr: "ERROR: unauthorized: authentication required\n", err: "unauthorized"},
	} {
		if row.stderr != "" {
			p.f.fail[row.reference] = row.stderr
		}
		digest, found, err := RegistryTag(t.Context(), p.tools(), row.reference)
		switch {
		case row.err != "":
			wantError(t, row.name, err, row.err)
		case err != nil || found != row.found || (found && digest != digestOf(ref)):
			t.Errorf("%s: %s, %v, %v", row.name, digest, found, err)
		}
	}
	p.f.fail[Registry+"terraform:missing-docker"] = "not found"
	broken := p.tools()
	broken.Runner = failingStart{}
	if _, _, err := RegistryTag(t.Context(), broken, Registry+"terraform:held"); err == nil {
		t.Error("a docker that does not start read as absence")
	}
}

func TestUnitPromoteChecksEverythingBeforeItTagsAnything(t *testing.T) {
	p := newPublication(t, withCohort)
	lock := p.record(t)
	before := len(p.f.lines())
	if err := Promote(t.Context(), p.tools(), p.root, lock, PromoteOptions{}); err != nil {
		t.Fatal(err)
	}
	lines := p.f.lines()[before:]
	first := slices.IndexFunc(lines, func(l string) bool { return strings.HasPrefix(l, "docker buildx imagetools create") })
	last := -1
	for i, l := range lines {
		if !strings.HasPrefix(l, "docker buildx imagetools create") {
			last = i
		}
	}
	if first < 0 || last > first {
		t.Errorf("a tag was written before the last check:\n%s", strings.Join(lines, "\n"))
	}
	l, err := ReadLock(lock)
	if err != nil {
		t.Fatal(err)
	}
	want := make([]string, 0, len(Kinds)+1)
	for _, ke := range l.entries() {
		target := Registry + ke.kind + ":" + ke.entry.Tag
		want = append(want, "docker buildx imagetools create --prefer-index=false --tag "+target+" "+ke.entry.Reference)
		if p.f.tags[target] != digestOf(ke.entry.Reference) {
			t.Errorf("%s is at %q; want %s", target, p.f.tags[target], digestOf(ke.entry.Reference))
		}
	}
	if got := creates(lines); !slices.Equal(got, want) {
		t.Errorf("tagged\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}

	p.f.fail["imagetools create"] = "ERROR: denied\n"
	wantError(t, "a failed copy", Promote(t.Context(), p.tools(), p.root, lock, PromoteOptions{}), "denied")
	p.f.fail = map[string]string{Registry + "terraform:" + l.Images["terraform"].Tag: "ERROR: unauthorized\n"}
	wantError(t, "a tag that cannot be read", Promote(t.Context(), p.tools(), p.root, lock, PromoteOptions{}), "unauthorized")
	if err := Promote(t.Context(), p.tools(), t.TempDir(), lock, PromoteOptions{}); err == nil {
		t.Error("a root without versions.json promoted")
	}
	if err := Promote(t.Context(), p.tools(), p.root, filepath.Join(t.TempDir(), "none.json"), PromoteOptions{}); err == nil {
		t.Error("a missing lock promoted")
	}
}

func TestUnitPromoteRefusesAnUnapprovedRecipeOrTag(t *testing.T) {
	for name, edit := range map[string]func(*Lock){
		"recipe": func(l *Lock) {
			e := l.Images["terraform"]
			e.Recipe = strings.Repeat("0", 64)
			l.Images["terraform"] = e
		},
		"tag": func(l *Lock) {
			e := l.Images["terraform"]
			e.Tag = "9.9.9-r1"
			l.Images["terraform"] = e
		},
		"kind": func(l *Lock) {
			l.Releases = append(l.Releases, Entry{Kind: "terraform", Tag: l.Images["pulumi"].Tag, Recipe: l.Images["pulumi"].Recipe})
		},
	} {
		p := newPublication(t, nil)
		lock := p.record(t)
		rewrite(t, lock, edit)
		before := len(p.f.lines())
		wantError(t, name, Promote(t.Context(), p.tools(), p.root, lock, PromoteOptions{}), "terraform: unapproved recipe/tag")
		if got := creates(p.f.lines()[before:]); len(got) != 0 {
			t.Errorf("%s: tagged %v", name, got)
		}
	}
	p := newPublication(t, nil)
	lock := p.record(t)
	wantError(t, "an unprefixed tag", Promote(t.Context(), p.tools(), p.root, lock, PromoteOptions{TagPrefix: "preview-"}), "unapproved recipe/tag")
}

func TestUnitPromoteRefusesATagAtAnotherDigest(t *testing.T) {
	p := newPublication(t, nil)
	lock := p.record(t)
	l, err := ReadLock(lock)
	if err != nil {
		t.Fatal(err)
	}
	target := Registry + "test-support:" + l.Images["test-support"].Tag
	p.f.tags[target] = hexOf("another build")
	before := len(p.f.lines())
	wantError(t, "a taken tag", Promote(t.Context(), p.tools(), p.root, lock, PromoteOptions{}),
		"immutable tag already exists at another digest: "+target)
	if got := creates(p.f.lines()[before:]); len(got) != 0 {
		t.Errorf("tagged %v", got)
	}
	if p.f.tags[target] != hexOf("another build") {
		t.Errorf("the taken tag moved to %s", p.f.tags[target])
	}
}

func TestUnitPromoteOfTheSameDigestsIsIdempotent(t *testing.T) {
	p := newPublication(t, withCohort)
	lock := p.record(t)
	for range 2 {
		if err := Promote(t.Context(), p.tools(), p.root, lock, PromoteOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	l, err := ReadLock(lock)
	if err != nil {
		t.Fatal(err)
	}
	for _, ke := range l.entries() {
		if target := Registry + ke.kind + ":" + ke.entry.Tag; p.f.tags[target] != digestOf(ke.entry.Reference) {
			t.Errorf("%s is at %q after two promotions", target, p.f.tags[target])
		}
	}
	if got := len(creates(p.f.lines())); got != 2*len(l.entries()) {
		t.Errorf("%d copies; want each image copied twice", got)
	}
}

// mainPublisher is the environment of main's publication, run 42 attempt 3.
func mainPublisher(name string) string {
	return map[string]string{
		"GITHUB_REPOSITORY": "weaveplatform/infraweave", "GITHUB_REF": "refs/heads/main",
		"GITHUB_RUN_ID": "42", "GITHUB_RUN_ATTEMPT": "3",
	}[name]
}

// overriding is mainPublisher with name set to value.
func overriding(name, value string) func(string) string {
	return func(n string) string {
		if n == name {
			return value
		}
		return mainPublisher(n)
	}
}

func TestUnitAcceptPromotionRunsOnlyOnTheTrustedMainPublisher(t *testing.T) {
	p := newPublication(t, nil)
	lock := p.record(t)
	other := filepath.Join(t.TempDir(), "candidate-lock.json")
	if err := os.WriteFile(other, []byte(readFile(t, filepath.Dir(lock), filepath.Base(lock))), 0o600); err != nil {
		t.Fatal(err)
	}
	before := len(p.f.lines())
	for _, row := range []struct {
		getenv func(string) string
		want   string
	}{
		{overriding("GITHUB_REPOSITORY", "someone/infraweave"), "promotion acceptance is restricted to the trusted main publisher"},
		{overriding("GITHUB_REF", "refs/heads/feature"), "promotion acceptance is restricted to the trusted main publisher"},
		{overriding("GITHUB_RUN_ID", "42;rm"), "invalid workflow run identity"},
		{overriding("GITHUB_RUN_ATTEMPT", ""), "invalid workflow run identity"},
	} {
		wantError(t, row.want, AcceptPromotion(t.Context(), p.tools(), p.root, lock, row.getenv), row.want)
	}
	rewrite(t, lock, func(l *Lock) { delete(l.Images, "ansible") })
	wantError(t, "a missing kind", AcceptPromotion(t.Context(), p.tools(), p.root, lock, mainPublisher), "incomplete candidate catalogue")
	rewrite(t, other, func(l *Lock) {
		e := l.Images["pulumi"]
		e.Reference = Registry + "terraform@" + digestOf(e.Reference)
		l.Images["pulumi"] = e
	})
	wantError(t, "another package", AcceptPromotion(t.Context(), p.tools(), p.root, other, mainPublisher), "unexpected candidate package")
	if err := AcceptPromotion(t.Context(), p.tools(), p.root, filepath.Join(t.TempDir(), "none.json"), mainPublisher); err == nil {
		t.Error("a missing lock was accepted")
	}
	if got := p.f.lines()[before:]; len(got) != 0 {
		t.Errorf("a refused acceptance ran %v", got)
	}
}

func TestUnitAcceptPromotionPromotesTwiceThenRequiresBothRefusals(t *testing.T) {
	p := newPublication(t, withCohort)
	lock := p.record(t)
	lockBefore := readFile(t, filepath.Dir(lock), filepath.Base(lock))
	consumerBefore := readFile(t, p.root, Directory+"/"+lockFile)
	if err := AcceptPromotion(t.Context(), p.tools(), p.root, lock, mainPublisher); err != nil {
		t.Fatalf("%v\n%s", err, p.stdout.String())
	}
	out := strings.Split(strings.TrimSuffix(p.stdout.String(), "\n"), "\n")
	if len(out) != 4 || out[0] != "Real GHCR promotion and duplicate promotion preserved exact digests" ||
		!strings.HasPrefix(out[1], "Expected promotion refusal: ") || !strings.Contains(out[1], "both platforms") ||
		!strings.HasPrefix(out[2], "Expected promotion refusal: ") || !strings.Contains(out[2], "immutable tag already exists at another digest") ||
		out[3] != "Real GHCR incomplete-evidence and immutable-tag refusals left tags and pins unchanged" {
		t.Errorf("printed\n%s", p.stdout.String())
	}
	l, err := ReadLock(lock)
	if err != nil {
		t.Fatal(err)
	}
	for _, ke := range l.entries() {
		preview := Registry + ke.kind + ":preview-promotion-42-3-" + ke.entry.Tag
		if p.f.tags[preview] != digestOf(ke.entry.Reference) {
			t.Errorf("%s is at %q; want %s", preview, p.f.tags[preview], digestOf(ke.entry.Reference))
		}
		if release := Registry + ke.kind + ":" + ke.entry.Tag; p.f.tags[release] != "" {
			t.Errorf("the canary wrote the release tag %s", release)
		}
	}
	if got := len(creates(p.f.lines())); got != 2*len(l.entries())+1 {
		t.Errorf("%d copies; want two promotions and the conflict index", got)
	}
	if readFile(t, filepath.Dir(lock), filepath.Base(lock)) != lockBefore || readFile(t, p.root, Directory+"/"+lockFile) != consumerBefore {
		t.Error("the acceptance changed the lock or the consumer pins")
	}
}

func TestUnitAcceptPromotionFailsWhenAnInvalidProposalIsPromoted(t *testing.T) {
	// The single-platform manifest carries both platforms' evidence and
	// the registry loses the tested tag, so the incomplete proposal is
	// promoted.
	p := newPublication(t, nil)
	lock := p.record(t)
	amd64 := p.f.indexes[hexOf("terraform")].platforms["linux/amd64"]
	p.f.indexes[amd64] = p.f.indexes[hexOf("terraform")]
	p.f.hooks["inspect "+Registry+"terraform@"+amd64+" --format {{json .SBOM}}"] = func(f *fakeRegistry) {
		delete(f.tags, Registry+"terraform:preview-promotion-42-3-"+p.in.Tag("terraform", ""))
	}
	wantError(t, "a promoted incomplete proposal", AcceptPromotion(t.Context(), p.tools(), p.root, lock, mainPublisher),
		"invalid publication was promoted")

	// The registry refuses the incomplete proposal for a reason other than
	// its evidence.
	p = newPublication(t, nil)
	lock = p.record(t)
	amd64 = p.f.indexes[hexOf("terraform")].platforms["linux/amd64"]
	p.f.fail["inspect "+Registry+"terraform@"+amd64] = "ERROR: unauthorized\n"
	wantError(t, "another refusal", AcceptPromotion(t.Context(), p.tools(), p.root, lock, mainPublisher), "unauthorized")

	// The conflict copy keeps the tested digest.
	p = newPublication(t, nil)
	lock = p.record(t)
	p.f.fail["--annotation"] = ""
	delete(p.f.fail, "--annotation")
	p.f.tags[Registry+"terraform:preview-conflict-42-3"] = hexOf("terraform")
	p.f.fail["io.infraweave.promotion-acceptance=conflict"] = ""
	wantError(t, "a failed conflict copy", AcceptPromotion(t.Context(), p.tools(), p.root, lock, mainPublisher), "imagetools create")
	delete(p.f.fail, "io.infraweave.promotion-acceptance=conflict")
	p.f.ignoreAnnotation = true
	wantError(t, "a conflict index at the tested digest", AcceptPromotion(t.Context(), p.tools(), p.root, lock, mainPublisher),
		"conflict index must have a distinct digest")

	// A refusal moves a preview tag.
	p = newPublication(t, nil)
	lock = p.record(t)
	amd64 = p.f.indexes[hexOf("terraform")].platforms["linux/amd64"]
	p.f.hooks["inspect "+Registry+"terraform@"+amd64] = func(f *fakeRegistry) {
		f.tags[Registry+"pulumi:preview-promotion-42-3-"+p.in.Tag("pulumi", "")] = hexOf("moved")
	}
	wantError(t, "a moved preview tag", AcceptPromotion(t.Context(), p.tools(), p.root, lock, mainPublisher),
		"failed publication changed preview tags or consumer pins")

	// The first promotion does not copy the tested digests.
	p = newPublication(t, nil)
	lock = p.record(t)
	p.f.dropCreates = true
	wantError(t, "a copy that did not land", AcceptPromotion(t.Context(), p.tools(), p.root, lock, mainPublisher),
		"promotion did not copy the exact tested indexes")

	// The consumer pins are missing.
	p = newPublication(t, nil)
	lock = p.record(t)
	if err := os.Remove(filepath.Join(p.root, filepath.FromSlash(Directory), lockFile)); err != nil {
		t.Fatal(err)
	}
	if err := AcceptPromotion(t.Context(), p.tools(), p.root, lock, mainPublisher); err == nil {
		t.Error("an acceptance without consumer pins passed")
	}
}

func TestUnitAcceptPromotionSignsTheConflictIndexWithTheWorkflowsIdentity(t *testing.T) {
	p := newPublication(t, nil)
	lock := p.record(t)
	if err := AcceptPromotion(t.Context(), p.tools(), p.root, lock, mainPublisher); err != nil {
		t.Fatal(err)
	}
	conflict := p.f.tags[Registry+"terraform:preview-conflict-42-3"]
	if conflict == "" || conflict == hexOf("terraform") {
		t.Fatalf("the conflict tag is at %q", conflict)
	}
	ref := Registry + "terraform@" + conflict
	want := []string{
		"docker buildx imagetools create --prefer-index=false --annotation index:io.infraweave.promotion-acceptance=conflict --tag " +
			Registry + "terraform:preview-conflict-42-3 " + Registry + "terraform@" + hexOf("terraform"),
		"docker buildx imagetools inspect " + Registry + "terraform:preview-conflict-42-3 --format {{json .Manifest}}",
		"cosign sign --yes " + ref,
		"cosign verify --certificate-identity https://github.com/weaveplatform/infraweave/.github/workflows/runner-images.yml@refs/heads/main " +
			"--certificate-oidc-issuer https://token.actions.githubusercontent.com " + ref,
	}
	lines := p.f.lines()
	i := slices.Index(lines, want[0])
	if i < 0 || !slices.Equal(lines[i:i+len(want)], want) {
		t.Errorf("ran\n%s\nwant in order\n%s", strings.Join(lines, "\n"), strings.Join(want, "\n"))
	}

	for _, step := range []string{"cosign sign", "cosign verify"} {
		p := newPublication(t, nil)
		lock := p.record(t)
		p.f.fail[step] = "Error: signing failed\n"
		wantError(t, step, AcceptPromotion(t.Context(), p.tools(), p.root, lock, mainPublisher), "signing failed")
	}
}

// failingStart is a Runner that starts nothing.
type failingStart struct{}

func (failingStart) Start(command.Spec) (command.Process, error) {
	return nil, errors.New("exec: docker: executable file not found in $PATH")
}
