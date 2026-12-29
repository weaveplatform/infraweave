# Using infraweave from Microsoft Teams

An account can be connected to any number of teams in one Microsoft tenant,
through a bot that is added to each team.

## Connect a team

The bot belongs either to the installation (`teams.app_id` and its neighbours
in the [configuration reference](configuration.md)) or to the account. An
account's own bot is used in place of the installation's.

To make the account's own bot, you need:

- **An account admin** of infraweave, with an API token or key.
- **A public HTTPS address** of infraweave, set as `server.public_url`. Teams
  sends messages and buttons to it.
- **A Microsoft 365 tenant with Teams** and a licence that has it:
  [Microsoft 365 Basic, Standard, E1, E3, E5, Developer or Education](https://learn.microsoft.com/en-us/microsoftteams/platform/concepts/build-and-test/prepare-your-o365-tenant).
  A plan whose name says "no Teams" needs the add-on Microsoft Teams Enterprise.
  A
  [developer sandbox](https://learn.microsoft.com/en-us/office/developer-program/microsoft-365-developer-program-faq)
  is only for Visual Studio subscribers and Microsoft partners, among others.
- **An Azure subscription** in which you may create resources, and the right to
  register an app in the Microsoft Entra tenant of the teams. The Azure Bot is
  created in the subscription, and its app is registered in a tenant.
- **A Teams admin**, to allow the upload of a custom app or to do it.

Register the bot's app in the same tenant as the teams. infraweave refuses a
request from any other tenant than the one you enter, and Microsoft
[no longer creates](https://learn.microsoft.com/en-us/azure/bot-service/bot-service-quickstart-registration)
bots that serve more than one.

Then, in this order:

1. `GET /api/v1/teams-app-config` answers `messagingEndpoint`, which is the
   account's before it has a bot.
2. In the [Azure portal](https://portal.azure.com), choose **Create a
   resource**, look for `bot`, and choose **Azure Bot** and **Create**. Choose
   **Single Tenant** as the type of app, and let Azure create the Microsoft App
   ID. If the subscription belongs to another tenant than the teams, register an
   app in the teams' tenant first and choose the existing registration
   ([Microsoft's description](https://learn.microsoft.com/en-us/azure/bot-service/abs-quickstart)).
3. On the bot's page **Configuration**, enter `messagingEndpoint` as the
   **Messaging endpoint** and choose **Apply**. The page also has the
   **Microsoft App ID** and the **App Tenant ID**.
4. Beside the Microsoft App ID, choose **Manage Password**, then **Certificates
   & secrets** and **New client secret**. Copy its **Value** at once: Azure
   shows it only now. The **Secret ID** is something else.
5. On the bot's page **Channels**, choose **Microsoft Teams**, agree to the
   terms, choose the commercial cloud, or GCC for a tenant in Microsoft's GCC,
   and choose **Apply**
   ([Microsoft's description](https://learn.microsoft.com/en-us/azure/bot-service/channel-connect-teams)).
6. `POST /api/v1/teams-app-config/set` takes them as `tenantID`, `appID` and
   `clientSecret`, and `cloud` with `GCC` for a tenant in Microsoft's GCC.
7. `GET /api/v1/teams-app-package` answers the app as a ZIP file. It only does
   so once infraweave has the bot, because the package names it.

The bot needs no permission in Microsoft Graph and nobody's consent there.

### Bring the app to Teams

A Teams admin does one of these two, in the
[Teams admin center](https://admin.teams.microsoft.com):

- **Upload the app for everybody.** Under **Teams apps**, **Manage apps**,
  choose **Actions** and **Upload new app**, and choose the ZIP file. It can
  take some hours until people see the app.
- **Let people upload custom apps.** Under **Teams apps**, **Setup policies**,
  choose the policy of those people, such as **Global**, and turn on **Upload
  custom apps**. Under **Manage apps**, **Actions**, **Org-wide app settings**,
  turn on the settings under **Custom apps**. The change can take up to a day.
  In the team, **Manage team**, **Settings**, **Member permissions** has **Allow
  members to upload custom apps**. Then, in Teams, choose **Apps**, **Manage
  your apps**, **Upload an app** and **Upload a custom app**, and choose the ZIP
  file.

Microsoft describes
[the settings](https://learn.microsoft.com/en-us/microsoftteams/teams-custom-app-policies-and-settings)
and
[the upload](https://learn.microsoft.com/en-us/microsoftteams/platform/concepts/deploy-and-publish/apps-upload).
When a later version of infraweave answers another package, upload it in place
of the first one.

### Add the app to a team

Choose the app, **Add**, a channel of the team, and **Go**:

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

## Give access

Nobody can do anything from Teams until an admin allows it, in one of three
ways:

- **A channel grant.** `POST /api/v1/managed-user-group-integrations` with the
  type `MICROSOFT_TEAMS` and `teamsChannelID` gives the people in a channel
  `READ`, `WRITE` or `ADMIN` on a space and the spaces below it. It covers
  people of the connected tenant only. Guests, and people of another tenant who
  share the channel, get nothing from it.
- **A managed user's Entra object ID.** `teamsUserID` on the managed user gives
  that person their own permissions in every channel, also a guest. A guest's
  object ID is the one in the tenant of the team.
- **A login policy.** In an account that uses login policies, the policy alone
  decides, on `input.teams`. A policy that fails refuses. `input.teams.team.id`
  is the Entra tenant the person belongs to:

  ```rego
  package infraweave

  allow if input.teams.team.id == "11111111-1111-4111-8111-111111111111"

  roles["platform"]["space-writer"] if input.teams.channel.id == "19:0123456789abcdef@thread.tacv2"
  ```

  Guests are refused before a login policy is asked, because Microsoft doesn't
  say which organization they come from. Name channels by their ID: Teams
  usually sends no name.

## Commands

Mention the bot in a channel of a connected team:

| Command | What it does | Needs |
|---|---|---|
| `@infraweave subscribe <stack>` | Shows the stack's runs in the channel | read |
| `@infraweave unsubscribe <stack>` | Stops showing them | read |
| `@infraweave trigger <stack>` | Triggers a tracked run | write |
| `@infraweave help` | Lists the commands | nothing |

`<stack>` is the stack's slug. In a private or shared channel, add the app to the
channel first. Commands don't work in personal or group chats, because access
belongs to a channel.

An answer that is only for you is a private message, which Teams deletes after a
day. Where Teams can't send one, the answer is a reply that the channel can see.

## Buttons

A run's message shows its planned changes to people who can read the stack,
with **Show planned changes** and **Hide planned changes**. **Confirm** and
**Discard** need write access, and follow the same rules as in infraweave: a
run that lacks an approval cannot be confirmed, and one that was already
confirmed, discarded or replaced does not change.

A copy of the message in another channel works with the access of that channel. A
card whose data was changed does nothing.

The run's history and the audit trail name the person by their Entra object ID,
and the managed user who has that ID.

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
