// Package teamsapi is a fake of the parts of Microsoft that infraweave's
// Teams bot calls and is called by: the login that gives a bot its token, the
// keys Microsoft signs its requests with, the bot API of teams, channels,
// messages and members, and signed requests of a team.
//
// # Input and output
//
// New starts the fake on a loopback port and Close stops it. An App is a bot
// of one tenant, and a Team belongs to a tenant and holds the bots added to it.
// Fail scripts an answer of one operation, Messages are what the bots wrote, and
// Signed is a request as Microsoft signs it. The fake keeps every message by
// channel and ID, so that an edit of one that is not there fails as in Teams.
// A bot reaches only the teams of its own tenant that it was added to.
//
// # Dependencies
//
// chi, golang-jwt and the standard library.
package teamsapi
