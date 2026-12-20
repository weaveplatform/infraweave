package managedcloudplatform

import "github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/azure"

// Preflight reads the azure provider's virtual machine family quotas.
var _ familyQuota = (*azure.Provider)(nil)
