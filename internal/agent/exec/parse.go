package exec

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"

	"github.com/weaveplatform/infraweave/internal/agent/wire"
	"github.com/weaveplatform/infraweave/internal/iac/modulemetadata"
	"github.com/weaveplatform/infraweave/internal/kernel"
)

// parse is a PARSE run's PERFORMING phase: it describes the module's
// source at the project root, named as the specification names the
// module, and records the document as ModuleMetadataArtifact at version,
// which the server reads before it takes the run's success. It runs no
// tool and no hook: a module has no hooks of its own. It answers the
// note of why the phase failed, empty when it succeeded.
//
// ref: decision 0014 § "Module versions"
func (r *run) parse(ctx context.Context, state wire.WorkerState, version int64) string {
	if state != wire.WorkerStatePERFORMING {
		return "This runner executes no " + string(state) + " phase of a PARSE run."
	}
	md, err := modulemetadata.Describe(os.DirFS(r.dir), r.h.Spec.Stack.Name)
	if err != nil {
		return fmt.Sprintf("The module's source could not be read: %v.", err)
	}
	key, note := r.objectKeys(kernel.RunStatePerforming, version)
	if note != "" {
		return note
	}
	u, err := r.sealArtifact(key(ModuleMetadataArtifact), ModuleMetadataArtifact, func(w io.Writer) error {
		return json.NewEncoder(w).Encode(md) //nolint:wrapcheck // the seal names the write
	})
	if err != nil {
		return fmt.Sprintf("The module's metadata could not be sealed: %v.", err)
	}
	if err := r.send(ctx, version, []upload{u}); err != nil {
		return fmt.Sprintf("The module's metadata could not be uploaded: %v.", err)
	}
	_, _ = fmt.Fprintf(r.log, "infraweave: parsed the module's metadata: %d inputs, %d outputs, %d submodules, %d examples\n",
		len(md.Root.Inputs), len(md.Root.Outputs), len(md.Submodules), len(md.Examples))
	return ""
}
