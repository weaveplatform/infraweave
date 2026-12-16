package aws

import "time"

// SetPollInterval sets the wait between two readbacks of an asynchronous
// delete, so a test does not wait for the cloud's own pace.
func (p *Provider) SetPollInterval(d time.Duration) { p.interval = d }

// RemoverActions are the IAM actions each deletable kind declares.
func RemoverActions() map[string][]string {
	out := make(map[string][]string, len(removers))
	for kind, r := range removers {
		out[kind] = r.actions
	}
	return out
}

// ListActions are the IAM actions LabResources needs beyond the readbacks'.
func ListActions() []string { return labListActions }
