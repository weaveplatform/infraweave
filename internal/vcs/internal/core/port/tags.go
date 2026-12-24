package port

import "context"

// Tag is a tag of a repository and the commit it names, empty when the
// provider does not answer it.
type Tag struct{ Name, Commit string }

// Tagger lists a repository's newest tags.
type Tagger interface {
	// Tags lists at most limit of repo's tags, the newest first as the
	// provider orders them; ErrNotFound when repo is missing. The order of
	// tags on one commit is the provider's own, which none documents.
	Tags(ctx context.Context, repo Repository, limit int) ([]Tag, error)
}
