package rendering

import (
	eventsapi "github.com/weaveplatform/infraweave/internal/events/api"
	"github.com/weaveplatform/infraweave/internal/platform/internalerror"
	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
)

var words = map[string]string{
	runsapi.UpdatedKind:            "A run on ${{ event.run_updated.stack.name }} is ${{ event.run_updated.run.state }}: ${{ event.run_updated.urls.run }}",
	registryapi.VersionUpdatedKind: "Version ${{ event.module_version.version.number }} of ${{ event.module_version.module.name }} is ${{ event.module_version.version.state }}.",
	internalerror.Kind:             "${{ event.internal_error.error }}\n\n${{ event.internal_error.message }}",
	eventsapi.WorkerUsageKind:      "${{ event.worker_usage.message }}",
}

// Words is the template of what a message about an event of kind says when
// its rule has no words of its own.
func Words(kind string) string { return words[kind] }
