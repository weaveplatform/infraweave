package cloud

import (
	"fmt"
	"time"

	"github.com/cucumber/godog"

	"github.com/weaveplatform/infraweave/internal/cloud/adapters/aws/awsfake"
	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
)

// The launchers' AWS identity, distinct from the servers': the access
// key its credentials carry. The secret is 40 characters, since SigV4's
// HMAC key under FIPS 140-3 needs at least 112 bits.
const (
	launcherKey    = "AKIALAUNCHERACCEPT01"
	launcherSecret = "launcher0secret0key0for0the0fake0sts0000"
)

// registerWorker registers the steps of roles a worker assumes.
func (s *stsSteps) registerWorker(sc *godog.ScenarioContext) {
	harness.ProcessOnly(sc, `^the launchers hold AWS credentials of the identity "(arn:aws:iam::(\d{12}):[^"]+)"$`, s.launcherIdentity)
	sc.Step(`^the AWS role "([^"]+)" trusts the launchers' identity with the external ID "([^"]+)" `+
		`for up to (\d+) hours$`, s.trustLaunchers)
	sc.Step(`^the launchers' identity made each assumption that issued the run "(\w+)" credentials$`, s.byLaunchers)
	sc.Step(`^AWS STS issued the run "(\w+)" credentials of the role "([^"]+)" for its verified federation token `+
		`with the subject "([^"]+)", unsigned, with the session name "([^"]+)" and (\d+) seconds$`, s.federated)
}

// launcherIdentity gives the launchers and worker controllers the scenario
// starts from now on an access key of the IAM identity arn in account,
// which the fake knows, as their own AWS identity.
func (s *stsSteps) launcherIdentity(arn, account string) error {
	if s.fake == nil {
		return fmt.Errorf("%w: no AWS STS in this scenario", harness.ErrStep)
	}
	s.fake.AddCaller(launcherKey, account, arn)
	s.launcher = arn
	s.w.SetLauncherEnv("AWS_ACCESS_KEY_ID", launcherKey)
	s.w.SetLauncherEnv("AWS_SECRET_ACCESS_KEY", launcherSecret)
	return nil
}

// trustLaunchers adds role, whose trust policy names the launchers'
// identity and the external ID id, a pattern after the scenario's names
// resolve, and whose sessions may last up to hours.
func (s *stsSteps) trustLaunchers(role, id string, hours int) error {
	if s.launcher == "" {
		return fmt.Errorf("%w: the launchers hold no AWS credentials", harness.ErrStep)
	}
	s.fake.AddRole(awsfake.Role{
		ARN: role, Trusted: []string{s.launcher}, ExternalID: s.w.Resolve(id),
		MaxDuration: time.Duration(hours) * time.Hour,
	})
	return nil
}

// byLaunchers checks that every call that issued the run kept as run
// credentials was an AssumeRole signed with the launchers' key, so the
// worker assumed each role and the servers none.
func (s *stsSteps) byLaunchers(run string) error {
	calls, err := s.issued(run)
	if err != nil {
		return err
	}
	if len(calls) == 0 {
		return fmt.Errorf("%w: AWS STS issued the run %s no credentials", harness.ErrStep, run)
	}
	for _, c := range calls {
		if c.Action != "AssumeRole" || c.AccessKeyID != launcherKey {
			return fmt.Errorf("%w: %s of %s was signed by %q, not the launchers' key", harness.ErrStep,
				c.Action, c.RoleARN, c.AccessKeyID)
		}
	}
	return nil
}

// federated checks the one call that issued the run kept as run
// credentials for its federation token: an unsigned
// AssumeRoleWithWebIdentity of role, whose token verified with the
// subject given, with no external ID or session tags, the session name
// given and seconds.
func (s *stsSteps) federated(run, role, subject, session string, seconds int) error {
	calls, err := s.issued(run)
	if err != nil {
		return err
	}
	var found []awsfake.Call
	for _, c := range calls {
		if c.Action == "AssumeRoleWithWebIdentity" {
			found = append(found, c)
		}
	}
	if len(found) != 1 {
		return fmt.Errorf("%w: %d calls issued the run %s credentials for its federation token",
			harness.ErrStep, len(found), run)
	}
	c := found[0]
	if c.RoleARN != role || c.AccessKeyID != "" || !c.Verified || c.Claims.String("sub") != s.w.Resolve(subject) ||
		c.ExternalID != "" || len(c.Tags) != 0 || c.SessionName != s.w.Resolve(session) ||
		c.Duration != time.Duration(seconds)*time.Second {
		return fmt.Errorf("%w: assumed %s as %q, signed by %q, with the subject %q, the external ID %q, "+
			"the tags %v and %s", harness.ErrStep, c.RoleARN, c.SessionName, c.AccessKeyID,
			c.Claims.String("sub"), c.ExternalID, c.Tags, c.Duration)
	}
	return nil
}
