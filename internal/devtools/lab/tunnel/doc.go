// Package tunnel runs the VCS lab's account-free cloudflared quick tunnel,
// the webhook path from GitHub, Bitbucket Cloud and Azure DevOps to the
// lab's local ingress.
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
// Pinned downloads cloudflared through test/deps.
//
// # Dependencies
//
// cobra for the commands, test/deps for the pinned cloudflared, and
// internal/platform/private for the owner-only files. The tunnel child is
// cloudflared from that pin.
package tunnel
