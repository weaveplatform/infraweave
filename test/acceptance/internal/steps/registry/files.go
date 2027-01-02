package registry

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os/exec"
	"path"
	"strings"
	"time"

	"github.com/cucumber/godog"

	"github.com/weaveplatform/infraweave/internal/platform/objectstore"
	"github.com/weaveplatform/infraweave/internal/registry/adapters/protocol/filetoken"
	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
)

// fileSteps check the registry's file URLs, which a server in proxy mode
// answers a download with and serves the archive from.
//
// ref: decision 0014 § "Signed file URLs"
type fileSteps struct {
	w *harness.World
	// init holds the registry host of a scenario whose servers sit behind an
	// HTTPS front, which their file URLs then name.
	init *initSteps
	// err is why the last server start failed, nil when it started.
	err error
}

func (s *fileSteps) register(sc *godog.ScenarioContext) {
	sc.Step(`^the answer's X-Terraform-Get is the server's file URL of the archive of the version "([\w.-]+)", `+
		`kept as "(\w+)"$`, s.fileURL)
	sc.Step(`^the answer's X-Terraform-Get does not begin with the server's file URL prefix$`, s.notFileURL)
	sc.Step(`^the answer is the archive of the version "([\w.-]+)"$`, s.archive)
	harness.ProcessOnly(sc, `^an infraweave server is started with the settings '([^']*)'$`, s.start)
	sc.Step(`^the token of the URL "(\w+)" is sealed again (to expire a minute from now|to have expired a second ago|`+
		`with its last character changed|for the state backend's download purpose|`+
		`for a key of the modules store that holds no object)$`, s.reseal)
	sc.Step(`^a file URL of the archive of the version "([\w.-]+)" is sealed under the scenario's keyring, kept as "(\w+)"$`, s.sealed)
	sc.Step(`^the token of the URL "(\w+)" expires between (\d+) and (\d+) seconds after the request$`, s.lives)
	sc.Step(`^the file answers (\d+) with (?:the archive of the version "([\w.-]+)"|(an empty text)|the text '(.*)')$`,
		s.answers)
	harness.ProcessOnly(sc, `^the scenario's servers reach the object store through a relay of their own$`,
		func() { s.w.RelayStore() })
	harness.ProcessOnly(sc, `^the scenario's object store stops answering$`, s.pause)
	harness.ProcessOnly(sc, `^the scenario's object store answers again$`, s.resume)
	sc.Step(`^it exits before it listens, naming the setting "([\w.]+)" and its values "(\w+)" and "(\w+)"$`, s.refused)
}

// origin is the servers' public URL.
func (s *fileSteps) origin() string {
	if s.init.registry != "" {
		return "https://" + s.init.registry
	}
	return s.w.Origin()
}

// filePrefix is where the server's file URLs begin.
func (s *fileSteps) filePrefix() string { return s.origin() + "/registry/files/" }

// fileURL checks the last answer's X-Terraform-Get: the server's own file
// URL, <public URL>/registry/files/<token>/<name>, with no query, whose
// name is the ID of the version kept as version and .tar.gz. It keeps the
// URL's path as name, for a request to name it.
//
// ref: decision 0014 § "Module protocol", § "Signed file URLs"
func (s *fileSteps) fileURL(version, name string) error {
	raw := s.w.Last().Header.Get("X-Terraform-Get")
	path, ok := strings.CutPrefix(raw, s.origin())
	if !ok || !strings.HasPrefix(raw, s.filePrefix()) {
		return fmt.Errorf("%w: X-Terraform-Get %q does not begin %s", harness.ErrStep, raw, s.filePrefix())
	}
	parts := strings.Split(strings.TrimPrefix(path, "/registry/files/"), "/")
	if len(parts) != 2 || parts[0] == "" || strings.ContainsAny(path, "?#") {
		return fmt.Errorf("%w: X-Terraform-Get %q is no /registry/files/<token>/<name> URL", harness.ErrStep, raw)
	}
	if want := s.w.IDs[version] + ".tar.gz"; parts[1] != want {
		return fmt.Errorf("%w: X-Terraform-Get's name is %s, want %s", harness.ErrStep, parts[1], want)
	}
	s.w.IDs[name] = path
	return nil
}

// notFileURL checks the last answer's X-Terraform-Get is not a file URL
// of the server.
func (s *fileSteps) notFileURL() error {
	raw := s.w.Last().Header.Get("X-Terraform-Get")
	if raw == "" || strings.HasPrefix(raw, s.filePrefix()) {
		return fmt.Errorf("%w: X-Terraform-Get %q is empty or begins %s", harness.ErrStep, raw, s.filePrefix())
	}
	return nil
}

// archive checks the last answer's body is the archive the database holds
// the SHA-256 of for the version kept as name.
func (s *fileSteps) archive(ctx context.Context, name string) error {
	var want string
	if err := s.w.Row(ctx, `SELECT archive_sha256 FROM module_versions WHERE id = $1::uuid`,
		[]any{harness.UUIDOf(s.w.IDs[name])}, &want); err != nil {
		return fmt.Errorf("%w: the archive's SHA-256 of %s: %w", harness.ErrStep, name, err)
	}
	sum := sha256.Sum256(s.w.Last().Body)
	if got := hex.EncodeToString(sum[:]); !strings.EqualFold(got, want) {
		return fmt.Errorf("%w: the answer's SHA-256 is %s, the version's archive %s", harness.ErrStep, got, want)
	}
	return nil
}

// start starts one more server with the settings, a JSON object of
// sections, and keeps why it failed.
func (s *fileSteps) start(ctx context.Context, raw string) error {
	var sections map[string]map[string]any
	if err := json.Unmarshal([]byte(raw), &sections); err != nil {
		return fmt.Errorf("%w: the settings %s: %w", harness.ErrStep, raw, err)
	}
	maps.Copy(s.w.Settings, sections)
	_, s.err = s.w.StartServer(ctx, nil)
	return nil
}

// refused checks that the process exited 1 before it listened and named
// the setting and both its values.
func (s *fileSteps) refused(setting, first, second string) error {
	exit, ok := errors.AsType[*exec.ExitError](s.err)
	if !errors.Is(s.err, harness.ErrExited) || !ok || exit.ExitCode() != 1 {
		return fmt.Errorf("%w: infraweave did not exit 1 before listening: %w", harness.ErrStep, s.err)
	}
	for _, want := range []string{setting, first, second} {
		if !strings.Contains(s.err.Error(), want) {
			return fmt.Errorf("%w: it exited without naming %q: %w", harness.ErrStep, want, s.err)
		}
	}
	return nil
}

// fileTokenPath is a file URL's path as /registry/files/<token>/<name>,
// split.
func fileTokenPath(path string) (token, name string, err error) {
	rest, ok := strings.CutPrefix(path, "/registry/files/")
	token, name, cut := strings.Cut(rest, "/")
	if !ok || !cut || token == "" || name == "" {
		return "", "", fmt.Errorf("%w: %q is no /registry/files/<token>/<name> path", harness.ErrStep, path)
	}
	return token, name, nil
}

// asPurpose derives every key for purpose, whatever the caller asks, as a
// token of another surface would be sealed.
type asPurpose struct {
	filetoken.Keys
	purpose string
}

func (a asPurpose) DeriveKey(string) ([]byte, uint32, error) { return a.Keys.DeriveKey(a.purpose) }

// reseal seals the token of the URL kept as name again as the server
// seals one, under the scenario's keyring: a real server's clock cannot
// be moved, so time passes for a URL by sealing its token again with
// another expiry. how names the change: the expiry to seal for, the
// character to change, the other surface's purpose to seal under, or the
// absent key to name. The URL keeps its name after the token.
//
// ref: decision 0014 § "Signed file URLs"
func (s *fileSteps) reseal(ctx context.Context, name, how string) error {
	token, last, err := fileTokenPath(s.w.IDs[name])
	if err != nil {
		return err
	}
	keys, pool, err := s.w.Keyring(ctx)
	if err != nil {
		return err //nolint:wrapcheck // the harness names the keyring
	}
	defer pool.Close()
	// A token opens at the epoch whatever its expiry, so a URL sealed
	// again twice is read both times.
	f, err := filetoken.OpenFile(keys, time.Unix(0, 0), token)
	if err != nil {
		return fmt.Errorf("%w: the URL %s carries no token the keyring opens: %w", harness.ErrStep, s.w.IDs[name], err)
	}
	var sealer filetoken.Keys = keys
	expires := f.Expires
	switch how {
	case "to expire a minute from now":
		expires = time.Now().Add(time.Minute)
	case "to have expired a second ago":
		expires = time.Now().Add(-time.Second)
	case "with its last character changed":
		// A is the first character of the alphabet, B the second.
		changed := "A"
		if strings.HasSuffix(token, "A") {
			changed = "B"
		}
		s.w.IDs[name] = "/registry/files/" + token[:len(token)-1] + changed + "/" + last
		return nil
	case "for the state backend's download purpose":
		sealer = asPurpose{keys, "state-download-url"}
	case "for a key of the modules store that holds no object":
		f.Key = "absent/" + path.Base(f.Key)
	default:
		return fmt.Errorf("%w: no way %q to seal a token again", harness.ErrStep, how)
	}
	sealed, err := filetoken.SealFile(sealer, f.Store, f.Key, expires)
	if err != nil {
		return fmt.Errorf("%w: seal a token again: %w", harness.ErrStep, err)
	}
	s.w.IDs[name] = "/registry/files/" + sealed + "/" + last
	return nil
}

// sealed keeps as name a file URL of the archive of the version kept as
// version, sealed under the scenario's keyring to expire in a minute, as
// a server in proxy mode would hand it out.
func (s *fileSteps) sealed(ctx context.Context, version, name string) error {
	var key string
	if err := s.w.Row(ctx, `SELECT archive_key FROM module_versions WHERE id = $1::uuid`,
		[]any{harness.UUIDOf(s.w.IDs[version])}, &key); err != nil {
		return fmt.Errorf("%w: the archive key of %s: %w", harness.ErrStep, version, err)
	}
	keys, pool, err := s.w.Keyring(ctx)
	if err != nil {
		return err //nolint:wrapcheck // the harness names the keyring
	}
	defer pool.Close()
	token, err := filetoken.SealFile(keys, objectstore.Modules, key, time.Now().Add(time.Minute))
	if err != nil {
		return fmt.Errorf("%w: seal a token: %w", harness.ErrStep, err)
	}
	s.w.IDs[name] = "/registry/files/" + token + "/" + path.Base(key)
	return nil
}

// lives checks that the token of the URL kept as name expires between
// least and most seconds from now, which a step that follows the request
// at once reads as how long the server signed it for.
func (s *fileSteps) lives(ctx context.Context, name string, least, most int) error {
	token, _, err := fileTokenPath(s.w.IDs[name])
	if err != nil {
		return err
	}
	keys, pool, err := s.w.Keyring(ctx)
	if err != nil {
		return err //nolint:wrapcheck // the harness names the keyring
	}
	defer pool.Close()
	f, err := filetoken.OpenFile(keys, time.Unix(0, 0), token)
	if err != nil {
		return fmt.Errorf("%w: the URL %s carries no token the keyring opens: %w", harness.ErrStep, s.w.IDs[name], err)
	}
	if left := time.Until(f.Expires); left < time.Duration(least)*time.Second || left > time.Duration(most)*time.Second {
		return fmt.Errorf("%w: the token expires in %s, want %d to %d seconds", harness.ErrStep, left, least, most)
	}
	return nil
}

// answers checks the last answer to a file URL: its status and what it
// holds, the version's archive, an empty text or the given text.
func (s *fileSteps) answers(ctx context.Context, status int, version, empty, text string) error {
	r := s.w.Last()
	if r.Status != status {
		return fmt.Errorf("%w: answered %d, want %d: %s %s", harness.ErrStep, r.Status, status,
			r.Header.Get("Content-Type"), r.Body)
	}
	media := "text/plain"
	if version != "" {
		media = "application/gzip"
	}
	if got, _, _ := strings.Cut(r.Header.Get("Content-Type"), ";"); got != media {
		return fmt.Errorf("%w: answered %q, want %q", harness.ErrStep, got, media)
	}
	switch {
	case version != "":
		return s.archive(ctx, version)
	case empty != "":
		if len(r.Body) != 0 {
			return fmt.Errorf("%w: the body is %q, want none", harness.ErrStep, r.Body)
		}
	default:
		if got := strings.TrimRight(string(r.Body), "\n"); got != text {
			return fmt.Errorf("%w: the body is %q, want %q", harness.ErrStep, got, text)
		}
	}
	return nil
}

// relay is the relay the scenario's servers reach the object store
// through, which the scenario asked for before they started.
func (s *fileSteps) relay() (*harness.StoreRelay, error) {
	r := s.w.StoreRelay()
	if r == nil {
		return nil, fmt.Errorf("%w: the scenario's servers do not reach the object store through a relay", harness.ErrStep)
	}
	return r, nil
}

// pause stops the relay's listener, so the servers' requests of the
// object store are refused. The store's own container keeps running,
// since every @objectstore scenario shares it.
func (s *fileSteps) pause() error {
	r, err := s.relay()
	if err != nil {
		return err
	}
	return r.Pause() //nolint:wrapcheck // the relay names the fault
}

// resume listens again where pause stopped.
func (s *fileSteps) resume(ctx context.Context) error {
	r, err := s.relay()
	if err != nil {
		return err
	}
	return r.Resume(ctx) //nolint:wrapcheck // the relay names the fault
}
