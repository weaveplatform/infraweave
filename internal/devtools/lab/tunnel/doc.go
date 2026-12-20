// Package tunnel runs the account-free cloudflared quick tunnel through
// which the internet reaches a run: the webhook path from a hosted version
// control provider to the run's local ingress, and the issuer of the
// runner's Dex that a cloud deployment signs users in through.
//
// Install copies the checksum-pinned Linux cloudflared to a new file.
// Process builds the child that tunnels to a loopback origin, with an empty
// private config and none of the parent's credentials in its environment.
// Run supervises one child in a fresh private session directory: it
// publishes the tunnel's URL once cloudflared prints one, stops a child
// that has not opened within OpenBound, and records how the session ended
// only after the child and its output reader are joined, with the exit
// status of a child that ended before it opened. ReadURL reads the
// session's URL as it stands; URL waits for it up to a wait, checking once
// for a wait of 0, and fails, with ErrUnopened naming how cloudflared
// ended or OpenBound for a session that ended unopened, or naming the
// wait. Stop asks the session's Run to stop and verifies the recorded
// end: a tunnel that opened and then exited on its own is a failure.
// Reset clears an ended session's files, so a new session can run in its
// directory. ReadLog returns the session's redacted, bounded cloudflared
// log, and ScrapeMetrics reads the cloudflared series of its running
// metrics server, so a failed phase can tell a webhook the provider never
// sent from one the tunnel lost.
//
// Quick opens a run's tunnel in one call: it installs the pinned
// cloudflared into the session directory, runs it under Run in this
// process and waits for its URL, starting a fresh session up to Attempts
// times, after Backoff and then twice as long each time, while
// trycloudflare.com refuses to open one.
//
// Reach proves that a tunnel which has opened reaches the run before any
// webhook points at it: its hostname resolves through every public
// resolver, by default Cloudflare's and Google's DNS-over-HTTPS APIs at
// 1.1.1.1 and 8.8.8.8, never the runner's own resolver or its cache, and
// a probe sent to its public URL is recorded by a listener Reach holds on
// the tunnel's origin address. An answer to the probe alone proves
// nothing. Past ReachBound it fails with ErrUnreachable, naming the
// hostname and each check that never passed, with the DNS status of each
// resolver's last answer: NOERROR with no address, NXDOMAIN, SERVFAIL, or
// another code by its number. A DoH resolver also answers a zone's name
// servers (NameServers), from the same APIs PublicDoH lists.
//
// NewCommand serves these as infraweave-lab's tunnel install, run, url and
// stop; url waits DefaultWait unless --wait, the setting tunnel.wait, says
// otherwise.
//
// # Input and output
//
// A session directory holds session.json, ready.json, stop.json,
// metrics.json and result.json, each written once, atomically and readable
// by its owner alone, and refused when another user may read it, when it
// is not a regular file, or when it names another session. metrics.json
// names the loopback address of cloudflared's metrics server once it
// prints it. cloudflared.log keeps the child's output, every line with
// credential-named values replaced, up to LogBound bytes. url prints the
// tunnel's URL; nothing else is printed. cloudflared's output reaches only
// that log and never an error, so errors carry no native log material.
// Pinned downloads cloudflared through test/deps. Reach and NameServers send DNS JSON
// queries over HTTPS and one probe request a round, and serves the probe
// path, ProbePath, on the origin address until it returns.
//
// # Dependencies
//
// cobra for the commands, chi for Reach's probe listener, test/deps for
// the pinned cloudflared, and internal/platform/private for the
// owner-only files. The tunnel child is cloudflared from that pin; Reach
// reaches the public resolvers' DNS-over-HTTPS APIs.
package tunnel
