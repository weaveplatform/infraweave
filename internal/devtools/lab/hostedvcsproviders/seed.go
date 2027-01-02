package hostedvcsproviders

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
)

// ErrSeedURL is returned by Seed for settings that name no repository.
var ErrSeedURL = errors.New("SEED_URL names the repository to seed")

// SeedSettings name the empty repository to seed and who pushes.
type SeedSettings struct {
	// URL is the repository's clone URL; it is required.
	URL string
	// User is the user the token belongs to; empty is "git" when Token
	// is set.
	User string
	// Token is the push credential; empty leaves the credentials to git's
	// own helpers.
	Token string
}

// seedIdentity is every commit's and the tag's author, committer and
// tagger. It is part of every hash internal/vcs/adapters/labrepo names.
var seedIdentity = []string{
	"GIT_AUTHOR_NAME=infraweave lab", "GIT_AUTHOR_EMAIL=lab@infraweave.invalid",
	"GIT_COMMITTER_NAME=infraweave lab", "GIT_COMMITTER_EMAIL=lab@infraweave.invalid",
}

// credentialHelper is the shell text git runs when a remote asks for
// credentials. It reads the token from the environment, so the token is
// in no argument and no file: SEED_USER and SEED_TOKEN expand in the shell
// git starts, never here.
const credentialHelper = `!f() { echo "username=${SEED_USER:-git}"; echo "password=${SEED_TOKEN}"; }; f` //nolint:gosec // the helper reads the token from the environment; it holds none

// seedCommit is one commit of the history: the files it writes, its
// message, and its author and committer date.
type seedCommit struct {
	files   [][2]string
	message string
	date    string
	// branch, when set, is checked out as a new branch before the files
	// are written.
	branch string
	// tag, when set, is an annotated tag of the commit with the same date.
	tag string
}

// seedHistory is the history every repository starts with:
//
//	base    README.md, main.tf
//	tagged  main.tf                         tagged v1, annotated
//	head    main.tf, modules/net/main.tf    main's head
//	dev     dev.tf                          dev's head, on head
var seedHistory = []seedCommit{
	{files: [][2]string{{"README.md", "# lab\n"}, {"main.tf", "# base\n"}}, message: "base", date: "2026-01-01T00:00:00Z"},
	{files: [][2]string{{"main.tf", "# tagged\n"}}, message: "tagged", date: "2026-01-01T01:00:00Z", tag: "v1"},
	{files: [][2]string{{"main.tf", "# head\n"}, {"modules/net/main.tf", "# net\n"}}, message: "head", date: "2026-01-01T02:00:00Z"},
	{branch: "dev", files: [][2]string{{"dev.tf", "# dev\n"}}, message: "dev", date: "2026-01-01T03:00:00Z"},
}

// Seed pushes the fixed history to the empty repository at s.URL. Every
// author, committer and tagger date is fixed and no configuration is
// read, so each push writes the same commits, whose hashes
// internal/vcs/adapters/labrepo names.
//
// git runs through r with environ and the history's identity, in a new
// temporary directory Seed removes; its standard error goes to stderr
// unchanged, because the provisioner that runs Seed retries a push whose
// failure Terraform's output shows as transient.
func Seed(ctx context.Context, r command.Runner, git string, environ []string, stderr io.Writer, s SeedSettings) (err error) {
	if s.URL == "" {
		return ErrSeedURL
	}
	dir, err := os.MkdirTemp("", "infraweave-seed-")
	if err != nil {
		return fmt.Errorf("seed: %w", err)
	}
	defer func() {
		if rmErr := os.RemoveAll(dir); rmErr != nil {
			err = errors.Join(err, fmt.Errorf("seed: %w", rmErr))
		}
	}()
	env := slices.Concat(environ, []string{"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull}, seedIdentity)
	if s.Token != "" {
		user := s.User
		if user == "" {
			user = "git"
		}
		env = append(env, "SEED_USER="+user, "SEED_TOKEN="+s.Token)
	}
	// step names a git command in its error; a push's step leaves out
	// the URL, which may carry a user name.
	run := func(step, date string, args ...string) error {
		e := env
		if date != "" {
			e = slices.Concat(env, []string{"GIT_AUTHOR_DATE=" + date, "GIT_COMMITTER_DATE=" + date})
		}
		err := command.Run(ctx, r, command.Spec{Path: git, Args: args, Dir: dir, Env: e, Stderr: stderr, Label: step})
		if err != nil {
			return fmt.Errorf("seed: %s: %w", step, err)
		}
		return nil
	}
	setup := [][]string{
		{"init", "-q", "--object-format=sha1", "-b", "main"},
		{"config", "commit.gpgsign", "false"},
		{"config", "tag.gpgsign", "false"},
		{"config", "core.autocrlf", "false"},
	}
	if s.Token != "" {
		setup = append(setup, []string{"config", "credential.helper", credentialHelper})
	}
	for _, args := range setup {
		if err := run("git "+args[0]+" "+args[1], "", args...); err != nil {
			return err
		}
	}
	for _, c := range seedHistory {
		if err := seedOne(dir, c, run); err != nil {
			return err
		}
	}
	// main goes first and alone, so a host that takes an empty
	// repository's first branch as its default takes main.
	if err := run("git push main", "", "push", "-q", s.URL, "refs/heads/main:refs/heads/main"); err != nil {
		return err
	}
	return run("git push dev v1", "", "push", "-q", s.URL, "refs/heads/dev:refs/heads/dev", "refs/tags/v1:refs/tags/v1")
}

// seedOne writes and commits c in the work tree at dir.
func seedOne(dir string, c seedCommit, run func(step, date string, args ...string) error) error {
	if c.branch != "" {
		if err := run("git checkout -b "+c.branch, "", "checkout", "-q", "-b", c.branch); err != nil {
			return err
		}
	}
	for _, f := range c.files {
		path := filepath.Join(dir, filepath.FromSlash(f[0]))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil { //nolint:gosec // a work tree git reads
			return fmt.Errorf("seed: %w", err)
		}
		if err := os.WriteFile(path, []byte(f[1]), 0o644); err != nil { //nolint:gosec // a work tree git reads
			return fmt.Errorf("seed: %w", err)
		}
	}
	if err := run("git add "+c.message, "", "add", "-A"); err != nil {
		return err
	}
	if err := run("git commit "+c.message, c.date, "commit", "-q", "-m", c.message); err != nil {
		return err
	}
	if c.tag != "" {
		return run("git tag "+c.tag, c.date, "tag", "-a", c.tag, "-m", c.tag)
	}
	return nil
}
