package hostedvcsproviders_test

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/hostedvcsproviders"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/hostedvcsproviders/hostedvcsproviderstest"
	"github.com/weaveplatform/infraweave/internal/vcs/adapters/labrepo"
)

// bareRepository is an empty bare repository in a temporary directory,
// and git run against it.
func bareRepository(t *testing.T) (string, func(args ...string) string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Fatalf("the seed's test pushes with git: %v", err)
	}
	bare := filepath.Join(t.TempDir(), "seed.git")
	git := func(args ...string) string {
		t.Helper()
		out, err := exec.CommandContext(t.Context(), "git", args...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-q", "--bare", "-b", labrepo.Branch, bare)
	return bare, func(args ...string) string { return git(append([]string{"-C", bare}, args...)...) }
}

// checkHistory fails unless the repository git reads holds the commits
// and the annotated tag internal/vcs/adapters/labrepo names.
func checkHistory(t *testing.T, git func(args ...string) string) {
	t.Helper()
	for ref, want := range map[string]string{
		"refs/heads/" + labrepo.Branch:           labrepo.Head,
		"refs/heads/" + labrepo.DevBranch:        labrepo.Dev,
		"refs/tags/" + labrepo.Tag + "^{commit}": labrepo.Tagged,
		"refs/tags/" + labrepo.Tag:               labrepo.TagObject,
		"refs/heads/" + labrepo.Branch + "~2":    labrepo.Base,
		"refs/heads/" + labrepo.DevBranch + "~1": labrepo.Head,
	} {
		if got := git("rev-parse", ref); got != want {
			t.Errorf("%s = %s, want %s", ref, got, want)
		}
	}
	if kind := git("cat-file", "-t", "refs/tags/"+labrepo.Tag); kind != "tag" {
		t.Errorf("%s is a %s, want an annotated tag", labrepo.Tag, kind)
	}
	if got := git("show", labrepo.Branch+":"+labrepo.File); got+"\n" != labrepo.Content {
		t.Errorf("%s at %s = %q, want %q", labrepo.File, labrepo.Branch, got, labrepo.Content)
	}
	changed := strings.Fields(git("diff", "--name-only", labrepo.Base, labrepo.Head))
	if !slices.Equal(changed, labrepo.Changed()) {
		t.Errorf("Base..Head changes %q, want %q", changed, labrepo.Changed())
	}
}

// The seed writes the commits labrepo names, so a change that moves a
// hash fails here rather than in the vcs-provider-integration job.
func TestUnitSeedPushesTheHistoryLabrepoNames(t *testing.T) {
	bare, git := bareRepository(t)
	var stderr strings.Builder
	err := hostedvcsproviders.Seed(t.Context(), command.Exec{}, "git", os.Environ(), &stderr, hostedvcsproviders.SeedSettings{URL: bare})
	if err != nil {
		t.Fatalf("Seed = %v\n%s", err, stderr.String())
	}
	checkHistory(t, git)
}

// A user's or the system's git configuration, and an environment that
// points git at one, change nothing of what the seed writes.
func TestUnitSeedReadsNoUserOrSystemConfiguration(t *testing.T) {
	bare, git := bareRepository(t)
	global := filepath.Join(t.TempDir(), "gitconfig")
	config := "[user]\n\tname = someone\n\temail = someone@example.invalid\n" +
		"[commit]\n\tgpgsign = true\n[tag]\n\tgpgsign = true\n[core]\n\tautocrlf = true\n" +
		"[init]\n\tdefaultObjectFormat = sha256\n\tdefaultBranch = trunk\n"
	if err := os.WriteFile(global, []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	environ := append(os.Environ(), "GIT_CONFIG_GLOBAL="+global, "GIT_CONFIG_NOSYSTEM=0",
		"GIT_AUTHOR_NAME=someone", "GIT_COMMITTER_EMAIL=someone@example.invalid", "GIT_AUTHOR_DATE=2030-01-01T00:00:00Z")
	var stderr strings.Builder
	if err := hostedvcsproviders.Seed(t.Context(), command.Exec{}, "git", environ, &stderr, hostedvcsproviders.SeedSettings{URL: bare}); err != nil {
		t.Fatalf("Seed = %v\n%s", err, stderr.String())
	}
	checkHistory(t, git)

	cmds := hostedvcsproviderstest.NewCommands(t, nil, &hostedvcsproviderstest.Events{}, false)
	settings := hostedvcsproviders.SeedSettings{URL: "https://git.example/seed.git"}
	if err := hostedvcsproviders.Seed(t.Context(), cmds, "git", []string{"GIT_CONFIG_GLOBAL=" + global}, nil, settings); err != nil {
		t.Fatal(err)
	}
	ran := cmds.Ran("git")
	if len(ran) == 0 {
		t.Fatal("the seed ran no git")
	}
	for _, s := range ran {
		if global := lastValue(s.Env, "GIT_CONFIG_GLOBAL"); global != os.DevNull || lastValue(s.Env, "GIT_CONFIG_NOSYSTEM") != "1" {
			t.Errorf("git %v reads the global configuration %q", s.Args, global)
		}
		if s.Dir == "" || s.Dir != ran[0].Dir {
			t.Errorf("git %v runs in %q, want the seed's own directory %q", s.Args, s.Dir, ran[0].Dir)
		}
	}
	if _, err := os.Stat(ran[0].Dir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the seed left its directory %s: %v", ran[0].Dir, err)
	}
}

// lastValue is the value of name in env as a process sees it: the last
// one set.
func lastValue(env []string, name string) string {
	var value string
	for _, kv := range env {
		if k, v, ok := strings.Cut(kv, "="); ok && k == name {
			value = v
		}
	}
	return value
}

// The token reaches git only through the environment the credential
// helper reads, and only a seed with a token sets the helper.
func TestUnitSeedSetsTheCredentialHelperOnlyWithAToken(t *testing.T) {
	helper := `!f() { echo "username=${SEED_USER:-git}"; echo "password=${SEED_TOKEN}"; }; f`
	for name, tc := range map[string]struct {
		settings hostedvcsproviders.SeedSettings
		user     string
	}{
		"no token":   {settings: hostedvcsproviders.SeedSettings{URL: "https://git.example/seed.git", User: "seeder"}},
		"token":      {settings: hostedvcsproviders.SeedSettings{URL: "https://git.example/seed.git", Token: "the-token"}, user: "git"},
		"user token": {settings: hostedvcsproviders.SeedSettings{URL: "https://git.example/seed.git", User: "seeder", Token: "the-token"}, user: "seeder"},
	} {
		t.Run(name, func(t *testing.T) {
			cmds := hostedvcsproviderstest.NewCommands(t, nil, &hostedvcsproviderstest.Events{}, false)
			if err := hostedvcsproviders.Seed(t.Context(), cmds, "git", nil, nil, tc.settings); err != nil {
				t.Fatal(err)
			}
			var helpers []string
			for _, s := range cmds.Ran("git") {
				if slices.ContainsFunc(s.Args, func(a string) bool { return strings.Contains(a, "the-token") }) {
					t.Errorf("git %v carries the token in its arguments", s.Args)
				}
				if len(s.Args) == 3 && s.Args[0] == "config" && s.Args[1] == "credential.helper" {
					helpers = append(helpers, s.Args[2])
				}
				if got := lastValue(s.Env, "SEED_TOKEN"); got != tc.settings.Token {
					t.Errorf("git %v has SEED_TOKEN %q, want %q", s.Args, got, tc.settings.Token)
				}
				if got := lastValue(s.Env, "SEED_USER"); got != tc.user {
					t.Errorf("git %v has SEED_USER %q, want %q", s.Args, got, tc.user)
				}
			}
			want := []string{helper}
			if tc.settings.Token == "" {
				want = nil
			}
			if !slices.Equal(helpers, want) {
				t.Errorf("the credential helpers set = %q, want %q", helpers, want)
			}
		})
	}
}

// main is pushed first and alone, so a host that takes an empty
// repository's first branch as its default takes main.
func TestUnitSeedPushesMainBeforeDevAndTheTag(t *testing.T) {
	cmds := hostedvcsproviderstest.NewCommands(t, nil, &hostedvcsproviderstest.Events{}, false)
	url := "https://git.example/seed.git"
	if err := hostedvcsproviders.Seed(t.Context(), cmds, "git", nil, nil, hostedvcsproviders.SeedSettings{URL: url}); err != nil {
		t.Fatal(err)
	}
	var pushes [][]string
	for _, s := range cmds.Ran("git") {
		if s.Args[0] == "push" {
			pushes = append(pushes, s.Args)
		}
	}
	want := [][]string{
		{"push", "-q", url, "refs/heads/main:refs/heads/main"},
		{"push", "-q", url, "refs/heads/dev:refs/heads/dev", "refs/tags/v1:refs/tags/v1"},
	}
	if !slices.EqualFunc(pushes, want, slices.Equal) {
		t.Errorf("the pushes = %q, want %q", pushes, want)
	}
	ran := cmds.Ran("git")
	if last := ran[len(ran)-1].Args; last[0] != "push" || ran[len(ran)-2].Args[0] != "push" {
		t.Errorf("the seed runs git after its pushes: %v", last)
	}
}

func TestUnitSeedRefusesAnEmptyURL(t *testing.T) {
	cmds := hostedvcsproviderstest.NewCommands(t, nil, &hostedvcsproviderstest.Events{}, false)
	err := hostedvcsproviders.Seed(t.Context(), cmds, "git", nil, nil, hostedvcsproviders.SeedSettings{Token: "t"})
	if !errors.Is(err, hostedvcsproviders.ErrSeedURL) || err.Error() != "SEED_URL names the repository to seed" {
		t.Errorf("Seed with no URL = %v", err)
	}
	if ran := cmds.Ran("git"); len(ran) != 0 {
		t.Errorf("Seed with no URL ran %d git commands", len(ran))
	}
}

// A failed git command is named in the error, which leaves out the URL,
// and git's standard error is passed on unchanged.
func TestUnitSeedFailsNamingTheGitCommand(t *testing.T) {
	for verb, want := range map[string]string{
		"git init":     "seed: git init -q:",
		"git commit":   "seed: git commit base:",
		"git checkout": "seed: git checkout -b dev:",
		"git tag":      "seed: git tag v1:",
		"git push":     "seed: git push main:",
	} {
		cmds := hostedvcsproviderstest.NewCommands(t, nil, &hostedvcsproviderstest.Events{}, false)
		cmds.Fail[verb] = 128
		url := "https://user@git.example/seed.git"
		err := hostedvcsproviders.Seed(t.Context(), cmds, "git", nil, nil, hostedvcsproviders.SeedSettings{URL: url})
		if !errors.Is(err, command.ErrExit) || !strings.HasPrefix(err.Error(), want) || strings.Contains(err.Error(), url) {
			t.Errorf("a failing %s = %v, want %q…", verb, err, want)
		}
		ran := cmds.Ran("git")
		if _, statErr := os.Stat(ran[0].Dir); !errors.Is(statErr, os.ErrNotExist) {
			t.Errorf("a failing %s left the seed's directory: %v", verb, statErr)
		}
	}
	var stderr strings.Builder
	err := hostedvcsproviders.Seed(t.Context(), command.Exec{}, "git", os.Environ(), &stderr,
		hostedvcsproviders.SeedSettings{URL: filepath.Join(t.TempDir(), "absent.git")})
	if !errors.Is(err, command.ErrExit) || !strings.Contains(err.Error(), "git push main") || !strings.Contains(stderr.String(), "absent.git") {
		t.Errorf("a push to no repository = %v, standard error %q", err, stderr.String())
	}
}
