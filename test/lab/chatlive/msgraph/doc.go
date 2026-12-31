// Package msgraph is the run's Microsoft Teams team as Microsoft Graph shows
// it to the run's bot, with nobody signed in: the organisation's Teams
// licence, the bot's own installation in the team, the team's channels, and
// the messages in one. It is apart from chatlive so that only infraweave-lab
// links Microsoft's SDK.
//
// # Input and output
//
// New takes a credential of the bot's app and the IDs of the team and of the
// app in the organisation's app list. Every call goes to Microsoft Graph over
// HTTPS, and a refusal keeps Graph's own code and message as a Refusal. The
// SDK waits and tries again when Graph limits the app.
//
// # Dependencies
//
// Microsoft's Graph SDK for Go, and chatlive for the messages.
package msgraph
