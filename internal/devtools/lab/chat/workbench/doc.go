// Package workbench is the infraweave installation that infraweave-lab chat
// checks a chat service with: PostgreSQL, object storage and a Git server in
// containers, a server and a launcher built from the checkout, a front with a
// public address, and one stack whose every tracked run waits for
// confirmation.
//
// # Input and output
//
// Start answers a Bench once the worker has registered and the stack tracks
// its commit, and Close ends every process, container and file of it, also
// after a Start that failed half-way. Quick makes the public address with a
// cloudflared quick tunnel, and Given uses the operator's own. The children's
// output goes to files of a private temporary directory, which Close removes;
// a child that ends before it is ready has the end of its output in the error.
// The children get a new key for sealing secrets and none of the environment's
// credentials.
//
// # Dependencies
//
// test/deps for the containers, testcontainers-go for the container that joins
// the runs to the machine, internal/devtools/lab's command, tunnel and
// chat/front, test/lab/tenant for the first account and pkg/sdk for the API.
package workbench
