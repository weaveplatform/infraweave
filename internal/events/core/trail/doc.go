// Package trail reads the audit trail: an account's entries, and how long
// they are kept.
//
// # Input and output
//
// Search and Suggest read the entries of one account, newest first, by the
// filters Fields lists. RetentionDays is how long an entry is kept, and Prune
// deletes the older ones of every account and organization. Metadata
// describes an entry's resource with the fields the API gives its type.
//
// # Dependencies
//
// It imports internal/kernel, kernel/search and the access and stacks domains'
// APIs, which name the account and the stack of a run that acted. The domain's root
// binds them and the store.
// platform/audit writes the entries, in the transactions of the changes they
// describe.
//
// ref: decision 0015 § "Audit trail"
package trail
