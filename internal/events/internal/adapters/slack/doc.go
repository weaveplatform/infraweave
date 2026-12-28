// Package slack speaks to Slack: it calls the web API of commercial Slack and
// GovSlack, lays out the messages posted there and checks the signature of what Slack
// sends.
//
// # Input and output
//
// New takes the hosts to call, which only the installation's settings name.
// AuthorizeURL and Exchange connect a workspace. A refusal of Slack's is a
// *port.ChatError with its own code and words, which says whether the same
// call may succeed later. Chat posts and edits the messages of the
// posting core: text from a run is escaped, so it makes no link and mentions
// nobody, and a button's value is the run's ID and nothing else. Verify accepts a request signed with an app's
// secret within five minutes of now. Receiver answers an app's address: it
// checks the signature over the raw body, then forgets a workspace whose
// admins removed the app.
//
// # Dependencies
//
// It imports the connecting, posting and runmessage cores and the domain's port contracts, which it
// implements, platform/crypt and chi. Assembly constructs the client and
// mounts the receiver.
//
// ref: decision 0015 § "Slack, Teams and pull requests"
package slack
