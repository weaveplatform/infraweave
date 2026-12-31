// Package chatlive is how the gherkin feature scenarios of a run on
// hosted-chat-services reach the live chat service: they read the messages in
// the run's channel, the workspace the run posts to and what infraweave
// answered to a command or button, and they add and remove the run's app and
// its channels. Everything goes through the run's relay, which alone holds the
// service's credentials. The package also holds the manifests of the Slack and
// Teams apps the runs post with: infraweave's own, and leave to read the
// channel's messages back and, in Teams, to change the team's channels.
//
// # Input and output
//
// New takes the relay's origin on loopback, which the deployment manifest's
// chat section names. Workspace, Messages and Answers each ask it once and
// return what it answers, or its refusal, which carries the service's own
// error code; so do Bot, AddApp, RemoveApp, CreateChannel and DeleteChannel.
// Attach says which server on loopback gets the service's requests. AnswerURL
// is an address whose requests the relay keeps. SlackAppManifest is embedded,
// and TeamsAppPackage packs the Teams app of a bot. Nothing is written.
//
// # Dependencies
//
// The standard library.
package chatlive
