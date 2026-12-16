package lab

import (
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/aws"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/azure"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/gcp"
)

// cloudProviders are the clouds infraweave-lab runs the managed cloud
// platform on, each running its tools through cli. This is the one file
// outside the adapters that names a cloud; a new cloud is its adapter and
// one line here. The aws provider keeps its web identity token file in
// credentials.
func cloudProviders(cli provider.CLI, credentials string) *provider.Registry {
	r := &provider.Registry{}
	r.Register(aws.New(cli, credentials))
	r.Register(azure.New(cli))
	r.Register(gcp.New(cli))
	return r
}
