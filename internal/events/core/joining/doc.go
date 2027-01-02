// Package joining connects an account to teams of Microsoft Teams, with the
// account's own bot or the installation's.
//
// # Input and output
//
// SetApp, DeleteApp and Config manage the account's own bot, and Package is the
// file that offers the bot an account uses in Teams. Inbound finds the bot that a
// request from Teams is addressed to, and Hear takes what the request says of a
// team: a team that the account's own bot is added to is the account's, and one of
// the installation's bot becomes an account's with a code of CreateCode, sent in
// the team once and within ten minutes. A team belongs to one account per bot.
// Reach is the bot and the team by which an account writes to a channel.
// Hear keeps the names of teams and channels as they change and answers what the
// bot says. Refresh is the job, and Read the call, that reads a team from
// Microsoft. No secret or code is in an audit entry or an error.
//
// # Dependencies
//
// It imports the connecting core for the rules that own apps of every chat system
// share, the events port for refusals of the chat system, internal/kernel,
// platform/crypt and platform/queue. The domain's root binds the store and Microsoft.
//
// ref: decision 0015 § "Slack, Teams and pull requests"
package joining
