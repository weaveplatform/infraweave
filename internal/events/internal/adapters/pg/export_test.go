package pg

import (
	"github.com/weaveplatform/infraweave/internal/kernel"
	sqlsearch "github.com/weaveplatform/infraweave/internal/platform/sql/search"
)

// InboxSearch is the inbox's search entity and an account's scope of it.
func InboxSearch() (sqlsearch.Entity, sqlsearch.Scope) {
	return inboxSearch, inboxScope(kernel.NewAccountID())
}
