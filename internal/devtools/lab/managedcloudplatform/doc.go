// Package managedcloudplatform is the managed cloud platform: a run that
// hosts the platform in a cloud, its worker pools in every cloud, and
// onboards it through the runner's one Dex.
//
// startIdentityProvider starts that Dex. The cloud deployment fetches its
// issuer's discovery document itself, so the issuer is the public URL of
// the run's quick tunnel, which is known only once the tunnel opens. It
// therefore starts a loopback front that answers 503, opens the tunnel to
// the front, applies the runner's services root with Dex alone and that
// URL as Dex's issuer, points the front at Dex's HTTPS port, verified
// against the run's CA, and waits up to DiscoveryBound for the issuer's
// discovery document to name the issuer through the tunnel. The
// IdentityProvider it returns reads that document again on Healthy, since
// a tunnel that restarts has another URL and the deployment trusts one
// issuer, and Stop stops the tunnel and the front; the run's teardown
// destroys the services root.
//
// # Input and output
//
// Below the run directory it writes tunnel/, the quick tunnel's session,
// and services/, the services root's run: its journal, which records
// Dex's issuer, its PKI, its Terraform stage, readiness.json and dex.json,
// Dex's client secret and the test user's bcrypt hash, each readable by
// its owner alone. The front listens on a free loopback port; discovery
// is read over HTTPS through the tunnel.
//
// # Dependencies
//
// internal/devtools/lab's localdockerservices for the services root,
// tunnel for the quick tunnel, pki for the run's CA, command for the
// runner of Terraform and Docker, evidence for private files, and
// deployedserver for the lab's Dex client and user; test/deps for Dex's
// image pin.
package managedcloudplatform
