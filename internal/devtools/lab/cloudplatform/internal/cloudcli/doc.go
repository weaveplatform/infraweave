// Package cloudcli reads cloud CLI responses without publishing their contents.
//
// # Input and output
//
// Read takes a provider's CLI arguments and decodes its JSON response.
// Its errors name the command without including arguments or CLI output.
//
// # Dependencies
//
// The lab's command runner provides timeouts and process cancellation.
package cloudcli
