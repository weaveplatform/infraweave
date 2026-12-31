# chat-service-integration

## What it proves

That infraweave's Slack and Microsoft Teams integrations work against the
services themselves. A server from the build posts to a real channel, and
what each gherkin feature scenario checks is what the service returns for
the channel afterwards.

On `slack`:

- an account connects its own app to the workspace, and the integration
  reads back with that workspace's ID;
- a NOTIFICATION policy's message is posted once, and the same message is
  edited until the run is `FINISHED`, with the plan's changes in it;
- a message in the policy's own words is posted, and the next one with the
  same `thread_key` replies to it;
- a channel that does not exist fails the delivery, and the account's
  notification inbox says so with Slack's own code, `channel_not_found`;
- `/infraweave subscribe` is refused until the channel has access, then
  posts the stack's runs until `/infraweave unsubscribe`;
- the buttons show a run's changes to a channel with read access, and
  confirm the run only for one that may write.

On `teams`:

- an account enters its own bot, the bot is added to a team, and
  Microsoft's signed request connects the team with its channels;
- a channel that is made in the team appears, and disappears when it is
  deleted;
- a NOTIFICATION policy's message is posted once, and the same message is
  edited until the run is `FINISHED`, with the plan's changes in it;
- a message in the policy's own words is posted, and the next one with the
  same `thread_key` replies to it;
- removing the bot from the team disconnects it.

`@chat-service-integration` places a gherkin feature scenario in the
`chat-service-integration` placement tag group, which no pull request
runs. `@chat-service:<service>` names the chat service it reaches and
places nothing: `gherkin-placement.yaml` lists the `@chat-service:` prefix
under `nonPlacingTags`, and a service's run selects the
gherkin feature scenarios with its tag. The services are `slack` and
`teams`.

**Kind.** `TestE2E`, on outside infrastructure: the live chat service.

## What it does not prove

- **That Slack calls infraweave.** Nobody clicks or types in Slack. The
  gherkin feature scenario sends the command, the button press and the
  return of the admin who accepted the app itself, as Slack documents
  them, signed with the signing secret of an app it made up. Neither
  Slack's requests nor its request URLs are exercised.
- **That the app of infraweave's Slack manifest installs.** The runs post
  with one app that a maintainer installed once. The exchange of the OAuth
  code is answered by the relay, so Slack never sees the account's client
  secret, and the removal of the app is never seen.
- **Where infraweave answers a command or a button in Slack.** The answers
  go to an address at the relay, since only Slack gives out the real ones.
- **Commands and buttons in Teams, and a team that connects with a code.**
  Each starts with a person's message or press, which only Microsoft can
  sign.
- **That a person can upload infraweave's Teams app.** The runs add an app
  that a maintainer published once.
- **GovSlack, GCC, or a server deployed on a cloud.**

A person checks what needs one with
[`infraweave-lab chat`](infraweave-lab.md#infraweave-lab-chat). The other
`slack*.feature` and `teams*.feature` files prove the same steps on pull
requests against `test/slackapi` and `test/teamsapi`, which stand in for
Slack and Microsoft.

## Hosting environments

| Hosting environment | Capability profile file | Provisioned test infrastructure | Status |
|---|---|---|---|
| `local-machine` | `test/lab/hosting-environments/local-machine/chat-service-integration.yaml` | `hosted-chat-services` | runs |

## Run trigger cadence

`nightly-if-changed` on `main` (`11 2 * * *`), for each service only when
something the capability profile covers changed since that service's last
pass, and `manual-dispatch`, which always runs every service. The last
pass is the newest commit with the commit status
`local-machine/chat-service-integration/<service>`, which only a passed run
posts.

## Selection

| Run trigger cadence | What runs |
|---|---|
| `pull-request` | never: pull requests run the features against the fakes in the `core` and `integrations` parallel job partitions |
| `main-publish` | nothing |
| `nightly-if-changed` | each service whose covered packages, `@chat-service-integration` features or capability profile file changed, one job each |
| `weekly-if-changed` | nothing |

## Provisioned test infrastructure and prerequisites

[`hosted-chat-services`](provisioned-test-infrastructure.md#hosted-chat-services)
starts a relay to the service beside one `local-docker-services`
deployment. For `teams` it also opens a quick tunnel, which needs Linux.

A maintainer sets up each service once, and creates the GitHub environment
`hosted-chat-services`, admitting only `main` and with no reviewer. All its
settings are secrets, the IDs too, because GitHub prints variables into the
public log.

### Slack

1. Make a public channel in a test workspace that is used for nothing
   else. A run deletes every message of its app there.
2. At [api.slack.com/apps](https://api.slack.com/apps), make an app from
   the manifest `test/lab/chatlive/slack-app-manifest.json` and install it
   in that workspace. The manifest is the one infraweave gives an account,
   with `channels:history` besides, by which the run reads the channel
   back, and with addresses that lead nowhere.
3. Invite the app to the channel: `/invite @<the app's name>`.
4. Set these in the environment:

| Secret | Holds | The run reads it as |
|---|---|---|
| `CHAT_SLACK_BOT_TOKEN` | the app's bot token, `xoxb-…`, which does not expire | `LAB_SLACK_BOT_TOKEN` |
| `CHAT_SLACK_CHANNEL_ID` | the channel's ID, `C…` | `LAB_SLACK_CHANNEL_ID` |
| `CHAT_SLACK_MEMBER_ID` | the ID of a person in the workspace, `U…`, named as the one who acts | `LAB_SLACK_MEMBER_ID` |

Preflight asks Slack before anything is provisioned. It fails, naming the
setting, when one is missing, and with Slack's own code when Slack refuses
the token, the member or the channel. It also fails when the app lacks a
permission of the manifest, naming it, and when the app is not in the
channel.

### Microsoft Teams

1. Have a tenant with a subscription that includes Teams, and a licence of
   it assigned to somebody.
2. Make a bot as [an account does](../implementation/teams.md): a
   single-tenant app in Entra with a client secret, and an Azure bot of that
   app with the Teams channel. Leave its messaging endpoint empty: a run sets
   and clears it.
3. Grant the app two Microsoft Graph application permissions, with an
   administrator's consent: `TeamsAppInstallation.ReadWriteAndConsentSelfForTeam.All`,
   by which it adds itself to the team, and `LicenseAssignment.Read.All`, by
   which it reads whether there is a licence.
4. Give the app's service principal a role on the Azure bot, and on nothing
   else, that may read and write it, such as Azure Bot Service Contributor.
5. Make the app package with
   [`infraweave-lab teams-app-package`](infraweave-lab.md#infraweave-lab-teams-app-package)
   and publish it to the organisation's app list. It is the package infraweave
   gives an account, with permissions besides that count only in the team the
   app is in: to read its messages, and to read, make and delete its
   channels.
6. Make a private team that is used for nothing else. One run at a time adds
   the app to it, and deletes every channel whose name starts with
   `infraweave run`.
7. Set these in the environment:

| Secret | Holds | The run reads it as |
|---|---|---|
| `CHAT_TEAMS_TENANT_ID` | the tenant's ID | `LAB_TEAMS_TENANT_ID` |
| `CHAT_TEAMS_APP_ID` | the app's application ID in Entra | `LAB_TEAMS_APP_ID` |
| `CHAT_TEAMS_CLIENT_SECRET` | the app's client secret, which Entra ends after at most two years | `LAB_TEAMS_CLIENT_SECRET` |
| `CHAT_TEAMS_CATALOG_APP_ID` | the published app's ID in the organisation's app list, which is not the application ID | `LAB_TEAMS_CATALOG_APP_ID` |
| `CHAT_TEAMS_TEAM_ID` | the team's group ID | `LAB_TEAMS_TEAM_ID` |
| `CHAT_TEAMS_BOT_RESOURCE_ID` | the Azure bot's resource ID, `/subscriptions/…/botServices/…` | `LAB_TEAMS_BOT_RESOURCE_ID` |

Preflight signs in as the app, and then looks for a licence: a subscription
with the service plan `TEAMS1` that is enabled or in its grace period, and
that somebody has a licence of. Without one the run is skipped. Then it asks
for the team and the bot. A setting that is missing or refused fails the run,
with Microsoft's own code. An app that is not in the app list fails it when
the run first adds the app.

## Entry point

```sh
infraweave-lab run --hosting-environment local-machine --capability-profile chat-service-integration \
  --chat-service slack
infraweave-lab down --directory <the run's directory>
```

`chat-service-integration.yml` calls `run` once for each service. `down`
finishes the cleanup of a cancelled job, and needs the same variables.

## System under test

Servers A and B from the build, as the process target, on the run's
`local-docker-services` deployment. The gherkin feature scenario plays the
worker, over the worker protocol. The test process, the servers and Terraform
start without the `LAB_SLACK_*` and `LAB_TEAMS_*` variables.

### Slack

`slack.url` is the relay's address on loopback.

**The token.** Only `infraweave-lab` reads the bot token. The relay gives
the server a token made for the run in answer to the OAuth exchange, takes
only that one, and puts the real one in its place on the way to Slack. It
forwards `chat.postMessage`, `chat.update`, `conversations.info` and
`users.info`, the methods infraweave calls, and refuses every other.

**The reads.** The gherkin feature scenarios ask the relay for the
channel's messages. It reads the channel at most every 1.5 seconds, within
Slack's limit of about fifty a minute.

### Microsoft Teams

`teams.login_url` is the relay's address on loopback. The keys of
Microsoft's requests, and the bot's API, are Microsoft's own.

**The secret.** Only `infraweave-lab` reads the client secret. The account
enters one made for the run. The relay takes only that one, signs in to
Microsoft with the real one, for the bot's API alone, and gives the server
the bot's token, which ends within a day.

**The tunnel.** Teams' requests come through a quick tunnel to an entrance
that answers one path, the bot's messaging endpoint, and passes them on to
the server of the current gherkin feature scenario. Nothing else of the server or the relay can be
reached through it.

**The address.** The run sets the bot's messaging endpoint once. A new
endpoint takes effect after about half a minute, and an event that Microsoft
sent before that is lost for good. So the run adds and removes the app until
three events in a row arrive, and gives up after ten minutes.

**The team.** The gherkin feature scenarios ask the relay to add and remove
the app, to make and delete channels, and for the messages of the run's
channel, all through Microsoft Graph as the app. It reads the channel at most
every 1.5 seconds.

## Evidence

The run directory's records and `evidence/`, for 14 days: `result.json`,
whose `chatService` names the service; `cleanup.json`, whose `chat`
section says how many messages or channels were deleted; and a failed
gherkin feature scenario's server logs. When a run ends, its settings, the
tokens and secrets made of them or for the run, and the IDs of the workspace
or team, the channels, the app and the member are replaced in every file it
leaves, and what people call the workspace and the member in `evidence/`. The
same values are masked or replaced in the job's log. The service's errors keep
their code and message.

## Cleanup and readback

The run removes what is left at the service before it starts, which clears
what an interrupted run left, and again on every exit, passed or failed. The
Docker services are removed and read back absent even when that fails.

**Slack.** The app's own messages are deleted from the channel, a thread's
replies before its first message. The run then reads the channel again, and a
message of the app that remains fails the run. Messages of people are left
alone.

**Microsoft Teams.** The runs' channels are deleted, which needs the app to be
in the team; then the app is removed, until Microsoft no longer lists it
there; then the bot's messaging endpoint is cleared. Each happens whether or
not the one before failed. Teams keeps a deleted channel for 30 days, so each
run's channels have a name of their own.

One run at a time uses a service, which the workflow's concurrency group
holds: a run would delete another's messages and channels.

## Pass, skip and fail rules

- Pass: every selected gherkin feature scenario passes and cleanup is
  clean.
- Fail: a missing or refused setting, a failed test or a failed cleanup.
- Skip: only `teams`, when the organisation has no licence for Teams or it has
  ended. The job passes and says that the service was skipped, not passed. It
  posts no commit status and no coverage, so the next night asks again.
- A failure opens an issue for the service, or comments on the open one.
  It never blocks a merge.

## Cost and approval

Free GitHub-hosted runners, a free Slack workspace, a free Azure bot and one
licence for Microsoft Teams. The environment's branch rule is the only
approval.
