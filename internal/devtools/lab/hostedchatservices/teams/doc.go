// Package teams is Microsoft Teams as the hosted-chat-services infrastructure
// runs against it: the settings a run needs and what Microsoft says of them,
// the bot's address while a run lasts, the relay between the run and
// Microsoft, and the removal of what runs left in the team.
//
// Check signs in as the bot's app, asks whether the organisation has a licence
// for Teams, which skips the run when it is missing or has ended, and whether
// the team and the bot are there. Open leads a quick tunnel to an entrance that
// takes only what Teams sends the bot, makes that the bot's address, and adds
// and removes the app until Microsoft's events arrive: a changed address takes
// about half a minute to take effect, and an event sent before is lost. It then
// makes the run's channel. Clean deletes every run's channels, removes the app
// from the team and clears the bot's address.
//
// The relay signs the server in with a client secret made for the run, reads
// the channel, and adds, removes and gives channels to the app for the
// gherkin feature scenarios. The server gets the bot's token, which ends within
// a day, because it calls Teams at the address Microsoft's own signed requests
// name; the bot's client secret goes to Microsoft's login alone.
//
// # Input and output
//
// Microsoft's login, Microsoft Graph and Azure Resource Manager over HTTPS, and
// Teams' requests through the tunnel. The variables LAB_TEAMS_TENANT_ID,
// LAB_TEAMS_APP_ID, LAB_TEAMS_CLIENT_SECRET, LAB_TEAMS_CATALOG_APP_ID,
// LAB_TEAMS_TEAM_ID and LAB_TEAMS_BOT_RESOURCE_ID are read through the Host. The
// tunnel's session files are written to tunnel in the run's directory.
//
// # Dependencies
//
// hostedchatservices for the Service it implements, evidence for the values a
// run keeps to itself, tunnel for the public address, test/lab/chatlive for the
// relay's paths, its msgraph for Microsoft Graph, and chi.
package teams
