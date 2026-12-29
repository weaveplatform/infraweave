# Using infraweave from Microsoft Teams

An account can be connected to any number of teams in one Microsoft tenant,
through a bot that is added to each team.

## Connect a team

The bot belongs either to the installation (`teams.app_id` and its neighbours
in the [configuration reference](configuration.md)) or to the account. An
account's own bot is used in place of the installation's.

To make the account's own bot:

1. `GET /api/v1/teams-app-config` answers `messagingEndpoint`, which is the
   account's before it has a bot.
2. In Azure, register a single-tenant bot in your tenant with that address as
   its messaging endpoint, add the Microsoft Teams channel, and make a client
   secret for its app.
3. `POST /api/v1/teams-app-config/set` takes the tenant's ID, the app's ID and
   the client secret, and `cloud` with `GCC` for a tenant in Microsoft's GCC.
4. `GET /api/v1/teams-app-package` answers a ZIP file. A Teams admin uploads it
   under **Manage apps**.

Then add the app to a team:

- **The account's own bot** connects each team it is added to.
- **The installation's bot** needs a code, because it serves several accounts.
  `POST /api/v1/teams-integration/connect-code` answers one with the command
  that somebody sends in the team, `@infraweave connect <code>`. The code works
  once and for ten minutes. Until then the bot only says how to connect. A team
  belongs to one account on this bot.

`GET /api/v1/teams-integration` lists the teams with their channels and the
channels' IDs, and follows them as they are made, renamed and deleted. To
disconnect a team, remove the app from it in Teams.

Teams works in Microsoft's commercial cloud and GCC, not in GCC High or DoD.

## What infraweave accepts from Teams

A request counts only with a token that Microsoft signed for the bot in the
address, that has not expired, and that names the address of the bot API. A
request from a tenant other than the bot's is refused. infraweave needs to
reach `login.microsoftonline.com`, `login.botframework.com` and the bot API,
such as `smba.trafficmanager.net`. Teams must reach the messaging endpoint.

## Show runs in a channel

A notification policy with a `teams` rule puts one message about each run in a
channel. The message changes as the run goes on:

```rego
teams contains {
  "channel_id": "19:0123456789abcdef@thread.tacv2",
  "mention_users": ["11111111-1111-4111-8111-111111111111"],
} if input.run_updated.state == "QUEUED"
```

| Field | Value |
|---|---|
| `channel_id` | The channel's ID, from `GET /api/v1/teams-integration`. Required |
| `mention_users` | People to mention in the message of a run, by their Entra object ID or user principal name |
| `message` | Text of the policy's own in place of the run's message, posted each time |
| `thread_key` | Any text. Messages with the same key are replies to the first one |

A bot can't mention a group in Teams. The policy template "Teams Channels with
Labels" sends the runs of each stack to the channels that its labels name, such
as `teams:19:0123456789abcdef@thread.tacv2`.

When a message can't be delivered, the notification inbox says so with
Microsoft's code, such as `BotNotInConversationRoster` when the app was removed
from the team.

## A policy's own message

A `message` is written in Markdown. HTML is not supported:

```rego
teams contains {
  "channel_id": "19:0123456789abcdef@thread.tacv2",
  "message": "**Ready**: ${{ event.run_updated.run.commit.message }}",
} if input.run_updated.state == "READY"
```

Put text from the event in a `${{ … }}` placeholder. infraweave escapes what a
placeholder inserts, so a commit message that holds `[a link](https://example.com)`
arrives as plain text. Write Markdown outside the placeholder, because Markdown
inside one is escaped too.

**Warning:** text that the policy joins into the message in Rego, as
`sprintf("Ready: %s", [input.run_updated.run.commit.message])` does, is sent
as it is. Whoever writes the commit message can then hide an address behind other
words.

A bare web address still becomes a link that shows the address itself. A
`message` can't mention anybody.
