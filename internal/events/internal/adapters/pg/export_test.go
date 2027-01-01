package pg

import (
	"github.com/weaveplatform/infraweave/internal/events/internal/core/webhooks"
	"github.com/weaveplatform/infraweave/internal/kernel"
	sqlsearch "github.com/weaveplatform/infraweave/internal/platform/sql/search"
)

// InboxSearch is the inbox's search entity and an account's scope of it.
func InboxSearch() (sqlsearch.Entity, sqlsearch.Scope) {
	return inboxSearch, inboxScope(kernel.NewAccountID())
}

// TrailSearch is the audit trail's search entity and an account's scope of it.
func TrailSearch() (sqlsearch.Entity, sqlsearch.Scope) {
	return trailSearch, trailScope(kernel.NewAccountID())
}

// WebhookSearch is the webhooks' search entity and an account's scope of it.
func WebhookSearch() (sqlsearch.Entity, sqlsearch.Scope) {
	account := kernel.NewAccountID()
	return webhookSearch, webhookScope(account, webhooks.Scope{Reachable: []kernel.ULID{account.ULID}})
}
