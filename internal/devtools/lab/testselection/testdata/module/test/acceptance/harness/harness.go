package harness

import hostingenvironments "example.com/fixture/test/lab/hosting-environments"

// Profiles are the capability profile files the run reads.
var Profiles = hostingenvironments.Files

// Run runs the steps.
func Run(steps ...func()) {
	for _, s := range steps {
		s()
	}
}
