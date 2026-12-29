// Package teams talks to Microsoft Teams: it receives what Teams sends to a bot
// and calls Microsoft's bot API.
//
// # Input and output
//
// Receiver answers the requests to a bot's address. Verifier checks the token of
// each one before its body is read: Microsoft's issuer, the bot as the audience,
// the time, and an RS256 signature by one of the keys Microsoft publishes, which
// are fetched twice a day and once a minute at most for a key that is not known.
// Signed then vouches for the request's service and the address of the bot API,
// so that no call goes to an address Microsoft did not name, and the receiver
// refuses a tenant other than the bot's. A refusal is status-only. In a
// connected team it hands a command or a pressed button to Requests, and answers
// a button with the card of its run as it is now, or with a text.
//
// Client calls the bot API at such an address as a bot, with the bot's own token,
// which it keeps until shortly before it ends. Chat writes to an account's
// channels: a run's message as an Adaptive Card and a policy's own words as
// Markdown, cut to what Teams takes. Each button holds a proof that it was made
// for its run and account, which Genuine checks. Chat also describes who sent a
// request, by Microsoft's member list of the channel, and answers them in
// private where Teams can. A refusal of Microsoft's is a
// port.ChatError with Microsoft's code and message. No secret, token or text of a
// message is in an error or the log.
//
// # Dependencies
//
// It imports the joining core, whose Microsoft it implements, the posting and
// chatting cores, whose Chat and System it implements, the access API, the run message, the events port, kernel, chi, golang-jwt and internal/platform packages. The events domain's assembly
// constructs it.
//
// ref: decision 0015 § "Slack, Teams and pull requests"
// ref: https://learn.microsoft.com/en-us/azure/bot-service/rest-api/bot-framework-rest-connector-authentication
package teams
