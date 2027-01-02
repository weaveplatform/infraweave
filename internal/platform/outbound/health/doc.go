// Package health keeps whether each integration works, from how the calls
// infraweave made for it ended.
//
// Three failures in a row make an integration FAILING and one success makes it
// HEALTHY. The count is in the database, so replicas agree on it. The change
// to FAILING raises one internal error in the integration's account, and a
// recovery raises none. The object store, the key service and the signer are
// kept the same way for the whole installation, without an internal error.
//
// ref: decision 0017 § "Integration status"
//
// # Input and output
//
// A Store is the outbound.Recorder of a process. Record takes a call without
// waiting, and Run writes the calls until its context ends and then those that
// are left. Of answers the health of an account's integrations. Delete
// forgets one integration, and Purge those of an account.
//
// # Dependencies
//
// It imports platform/outbound for the calls, platform/internalerror for the
// report, platform/sql, platform/tx and internal/kernel. The vcs, cloud and
// events domains read it, and the app runs it.
package health
