// Package cloudauth_test breaks agent-cloud-fakes once: platform/sql is
// outside its allow list, while the cloud domain's AWS STS fake, which
// agent-isolation refuses elsewhere in the agent, is on it.
package cloudauth_test

import (
	_ "github.com/weaveplatform/infraweave/internal/cloud/awsfake"
	_ "github.com/weaveplatform/infraweave/internal/platform/sql"
)
