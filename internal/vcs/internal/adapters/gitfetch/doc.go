// Package gitfetch fetches one commit's tree with Git on the server:
// Fetcher implements port.Fetcher for every provider over the HTTPS clone
// URL the provider's Source answers. It fetches the commit itself, one
// commit deep where the server advertises shallow support, or every
// branch's history with multi_ack and no haves for a provider whose
// server negotiates no other fetch, and writes the commit's tree, or the
// tree under a root, with a symbolic link kept as one and a submodule
// left out.
//
// ref: decision 0012 § "Source access for runs"
//
// # Input and output
//
// It sends HTTP requests to the repository's host through rawgit's
// transport, so a fetch keeps rawgit's constraints: https alone for the
// URL and every redirect, and SHA-1 object IDs from go-git's sha1cd. A
// credential goes as HTTP basic authentication, never in the URL, and no
// error carries it. A fetch writes under a new directory of the system's
// temporary directory, counting every byte it writes, the pack, its index
// and the tree's files, against its limit; past it the fetch is
// port.ErrTooLarge. A failed fetch removes everything it wrote, and a
// fetched tree's Close removes the tree. A fetch ends by its context's
// deadline or Timeout, whichever is sooner.
//
// # Dependencies
//
// It imports go-git's transport, protocol, object and filesystem storage
// packages, go-billy's osfs, internal/kernel, rawgit and the domain's port
// package. The domain's assembly constructs it.
package gitfetch
