package audit

import (
	"strings"

	"github.com/weaveplatform/infraweave/internal/kernel"
)

// Infraweave is the username of an entry that an administrative run made.
const Infraweave = "infraweave"

// separator stands between an actor's source and identity.
const separator = "::"

// ActorOf is the actor of an entry for what p did: <source>::<identity>, or
// infraweave with the run when a run acted. A worker, a runner and an
// anonymous caller record no entry: theirs is the zero actor, which Record
// refuses, so the change fails with it.
//
// ref: decision 0015 § "Audit trail"
func ActorOf(p kernel.Principal) kernel.AuditActor {
	switch {
	case p.Kind == kernel.PrincipalRun:
		return kernel.AuditActor{Username: Infraweave, Run: p.ActorID, Stack: p.StackID}
	case p.Source == "" || p.Identity == "":
		return kernel.AuditActor{}
	}
	return kernel.AuditActor{Username: p.Source + separator + p.Identity}
}

// named reports whether username is infraweave or <source>::<identity>.
func named(username string) bool {
	source, identity, ok := strings.Cut(username, separator)
	return username == Infraweave || ok && source != "" && identity != ""
}
