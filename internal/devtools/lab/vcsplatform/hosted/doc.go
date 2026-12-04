// Package hosted opens the delivery path used by the hosted VCS providers.
//
// # Input and output
//
// It reads the configured repository scope and starts a run-owned quick tunnel.
//
// # Dependencies
//
// It uses GitHub, Bitbucket Cloud and Azure DevOps APIs and the pinned cloudflared tool.
package hosted
