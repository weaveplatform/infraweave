package port

import (
	"context"
	"io"
	"io/fs"
)

// Fetch is a fetch of one commit's tree on the server: the repository's
// HTTPS Git URL, the credential it fetches with, nil for none, the full
// commit hash, the directory of the commit that becomes the tree's root,
// the whole tree when empty, and the most bytes the fetch may write.
// WholeHistory fetches every branch's history rather than the commit
// alone, for a provider whose server negotiates no other fetch.
type Fetch struct {
	URL          string
	Credential   *Credential
	Commit       string
	Root         string
	Limit        int64
	WholeHistory bool
}

// Tree is a fetched commit's tree, a symbolic link kept as one; Close
// removes it.
type Tree interface {
	fs.ReadLinkFS
	io.Closer
}

// Fetcher fetches a commit's tree with Git. It refuses a URL that is not
// https as ErrRepositoryURL, answers a commit or root the repository
// lacks as ErrNotFound and a fetch that would write more than its limit
// as ErrTooLarge, and ends by ctx's deadline; a host that does not answer
// is kernel.ErrUnavailable. No error carries the credential.
//
// ref: decision 0012 § "Source access for runs"
type Fetcher interface {
	Fetch(ctx context.Context, f Fetch) (Tree, error)
}

// Archiver packs a commit as a run's source on the server: the commit's
// tree, which sparse narrows to the files under its paths, and a shallow
// .git with no remote, or, when f.Root is set, the tree of that directory
// alone at the archive's top with no .git, written to w as a gzipped tar. It refuses as
// Fetcher does, and an archive whose tar would be more than f's limit is
// ErrTooLarge. No error, and no byte of the archive, carries the
// credential.
//
// ref: decision 0012 § "Source access for runs"
type Archiver interface {
	Archive(ctx context.Context, f Fetch, sparse []string, w io.Writer) error
}

// WholeHistory is a provider whose Git server serves a fetch only of
// every branch's history, such as Azure DevOps, whose negotiation
// requires multi_ack.
type WholeHistory interface {
	WholeHistory() bool
}
