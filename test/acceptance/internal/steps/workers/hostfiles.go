package workers

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/cucumber/godog"

	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
)

// hostFile is a file of the scenario's host that the launchers started
// after it mount read-only into every phase of each run, as an
// operator's extra_mounts does: a value the run's configuration reads
// that changes outside the tool when the scenario rewrites it.
type hostFile struct {
	path, target string
}

func (l *launcherSteps) registerHostFiles(sc *godog.ScenarioContext) {
	sc.Step(`^the launchers started from now on mount the host file "(\w+)", holding "([^"]*)", at "([^"]+)"$`,
		l.mountHostFile)
	sc.Step(`^the host file "(\w+)" now holds "([^"]*)"$`, l.rewriteHostFile)
}

// mountHostFile writes the host file name holding content and adds it to
// the extra mounts of the launchers started after it, at target.
func (l *launcherSteps) mountHostFile(name, content, target string) error {
	if _, ok := l.hostFiles[name]; ok {
		return fmt.Errorf("%w: the host file %q is already mounted", harness.ErrStep, name)
	}
	if err := os.MkdirAll(l.w.Dir, 0o750); err != nil {
		return fmt.Errorf("host file %s: %w", name, err)
	}
	f := hostFile{path: filepath.Join(l.w.Dir, "host-"+name+".txt"), target: target}
	l.hostFiles[name] = f
	return writeHostFile(f.path, content)
}

// rewriteHostFile replaces the content of the mounted host file name in
// place, so the bind mount of every later run container reads it.
func (l *launcherSteps) rewriteHostFile(name, content string) error {
	f, ok := l.hostFiles[name]
	if !ok {
		return fmt.Errorf("%w: no host file %q is mounted", harness.ErrStep, name)
	}
	return writeHostFile(f.path, content)
}

// writeHostFile writes content to path readable by the run's user, whose
// container reads the file through its bind mount and not as the
// scenario's user.
func writeHostFile(path, content string) error {
	if err := os.WriteFile(path, []byte(content+"\n"), 0o644); err != nil { //nolint:gosec // the run's user reads it
		return fmt.Errorf("host file: %w", err)
	}
	if err := os.Chmod(path, 0o644); err != nil { //nolint:gosec // as above
		return fmt.Errorf("host file: %w", err)
	}
	return nil
}

// hostFileMounts appends the scenario's host files to the extra mounts in
// the launcher settings' docker section, each read-only.
func (l *launcherSteps) hostFileMounts(settings map[string]any) {
	if len(l.hostFiles) == 0 {
		return
	}
	d, _ := settings["docker"].(map[string]any)
	mounts, _ := d["extra_mounts"].([]string)
	for _, f := range l.hostFiles {
		mounts = append(mounts, f.path+":"+f.target+":ro")
	}
	d["extra_mounts"] = mounts
}
