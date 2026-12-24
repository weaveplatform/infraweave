package ci

import (
	"path"
	"regexp"
	"slices"
	"strings"
)

var (
	labMask  = regexp.MustCompile(`infraweave-lab"? identifiers mask --file "?[^"\s]+"?`)
	labCheck = regexp.MustCompile(`infraweave-lab"? identifiers check --file "?[^"\s]+"?`)
	// secretReference is a secret an expression reads.
	secretReference = regexp.MustCompile(`secrets\.([A-Z0-9_]+)`)
	// accountSecret are the names of the secrets whose value names a cloud
	// account: a role, a key, a service account, an identifier or an inputs
	// file.
	accountSecret = regexp.MustCompile(
		`_ROLE$|_(TENANT|SUBSCRIPTION)_ID$|_INPUTS$|_IDENTIFIERS$|_WORKLOAD_IDENTITY_PROVIDER$|_SERVICE_ACCOUNT$|_GCP_(WRITER|DELETER)$|KMS_[A-Z0-9_]*KEY$`,
	)
	// checkedPath is an argument of identifiers check below the runner's
	// temporary directory.
	checkedPath = regexp.MustCompile(`"\$RUNNER_TEMP/([^"]+)"`)
	runnerTemp  = regexp.MustCompile(`^\$\{\{ *runner\.temp *\}\}/`)
	// overridesStatus finds a condition under which a step runs after a failed
	// one; without it the failed check itself ends the job's uploads.
	overridesStatus = regexp.MustCompile(`\b(always|failure|cancelled)\(\)`)
	anExpression    = regexp.MustCompile(`\$\{\{[^}]*\}\}`)
)

// secretsOf are the secrets the step's inputs, environment and script read.
func secretsOf(s Step) []string {
	var out []string
	read := func(text string) {
		for _, m := range secretReference.FindAllStringSubmatch(text, -1) {
			out = append(out, m[1])
		}
	}
	read(s.Run)
	for _, m := range []map[string]string{s.With, s.Env} {
		for _, v := range m {
			read(v)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// cloudIdentifiers holds every job that reads a secret naming a cloud
// account to masking those secrets' identifiers before any other step reads
// a secret, and to searching everything it uploads for them first: a public
// repository serves the log and the artifacts to anyone.
func cloudIdentifiers(w *Workflows, _ *config) []Finding {
	var fs findings
	for _, wf := range w.Files {
		for _, j := range wf.Jobs {
			var accounts []string
			for _, s := range j.Steps {
				accounts = append(accounts, slices.DeleteFunc(secretsOf(s), func(name string) bool { return !accountSecret.MatchString(name) })...)
			}
			if len(accounts) == 0 {
				continue
			}
			mask := slices.IndexFunc(j.Steps, func(s Step) bool { return labMask.MatchString(s.Run) })
			if mask < 0 {
				fs.add(wf.File, j.ID, "%s uses a cloud's secrets and runs no infraweave-lab identifiers mask", j.ID)
				continue
			}
			for _, s := range j.Steps[:mask] {
				if len(secretsOf(s)) > 0 {
					fs.add(wf.File, j.ID, "%s reads secrets in %s before it masks them", j.ID, s.Name)
				}
			}
			masked := secretsOf(Step{Env: map[string]string{"": j.Steps[mask].Env["CLOUD_IDENTIFIERS"]}})
			slices.Sort(accounts)
			for _, name := range slices.Compact(accounts) {
				if !slices.Contains(masked, name) {
					fs.add(wf.File, j.ID, "%s masks nothing of %s", j.ID, name)
				}
			}
			uploadsSearched(&fs, wf.File, &j)
		}
	}
	return fs
}

// uploadsSearched holds each upload of j to depending on an identifiers
// check before it that searches every path the upload names.
func uploadsSearched(fs *findings, file string, j *Job) {
	var searched []string
	passed := ""
	for _, s := range j.Steps {
		if labCheck.MatchString(s.Run) && s.ID != "" {
			passed = "steps." + s.ID + ".outcome == 'success'"
			for _, m := range checkedPath.FindAllStringSubmatch(s.Run, -1) {
				searched = append(searched, m[1])
			}
		}
		if !strings.HasPrefix(s.Uses, "actions/upload-artifact@") {
			continue
		}
		for upload := range strings.Lines(s.With["path"]) {
			upload = anExpression.ReplaceAllString(runnerTemp.ReplaceAllString(strings.TrimSpace(upload), ""), "X")
			switch {
			case upload == "":
			case passed == "" || overridesStatus.MatchString(s.If) && !strings.Contains(s.If, passed):
				fs.add(file, j.ID, "%s uploads %s without an infraweave-lab identifiers check that passed", j.ID, upload)
			case !slices.ContainsFunc(searched, func(p string) bool {
				matched, _ := path.Match(p, upload)
				return matched || p == upload || strings.HasPrefix(upload, p+"/")
			}):
				fs.add(file, j.ID, "%s uploads %s, which its infraweave-lab identifiers check does not search", j.ID, upload)
			}
		}
	}
}
