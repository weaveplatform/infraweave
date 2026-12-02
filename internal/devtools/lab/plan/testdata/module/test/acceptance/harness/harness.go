package harness

// Run runs the steps.
func Run(steps ...func()) {
	for _, s := range steps {
		s()
	}
}
