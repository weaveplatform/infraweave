# chat-service-integration

## What it proves

That infraweave's Slack integration works against Slack itself. A server
from the build posts to a real channel, and what each
gherkin feature scenario checks is what Slack returns for the channel
afterwards:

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

`@chat-service-integration` places a gherkin feature scenario in the
`chat-service-integration` placement tag group, which no pull request
runs. `@chat-service:<service>` names the chat service it reaches and
places nothing: `gherkin-placement.yaml` lists the `@chat-service:` prefix
under `nonPlacingTags`, and a service's run selects the
gherkin feature scenarios with its tag. The one service is `slack`.

**Kind.** `TestE2E`, on outside infrastructure: the live chat service.

## What it does not prove

- **That Slack calls infraweave.** Nobody clicks or types in Slack. The
  gherkin feature scenario sends the command, the button press and the
  return of the admin who accepted the app itself, as Slack documents
  them, signed with the signing secret of an app it made up. Neither
  Slack's requests nor its request URLs are exercised.
- **That the app of infraweave's manifest installs.** The runs post with
  one app that a maintainer installed once. The exchange of the OAuth code
  is answered by the relay, so Slack never sees the account's client
  secret, and the removal of the app is never seen.
- **Where infraweave answers a command or a button.** The answers go to an
  address at the relay, since only Slack gives out the real ones.
- **GovSlack, or a server deployed on a cloud.**

A person checks the first three with
[`infraweave-lab chat`](infraweave-lab.md#infraweave-lab-chat). The
`slack*.feature` files prove the same steps on pull requests against
`test/slackapi`, which stands in for Slack.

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
deployment. Nothing outside reaches the runner, so no tunnel opens.

A maintainer sets up Slack once:

1. Make a public channel in a test workspace that is used for nothing
   else. A run deletes every message of its app there.
2. At [api.slack.com/apps](https://api.slack.com/apps), make an app from
   the manifest `test/lab/chatlive/slack-app-manifest.json` and install it
   in that workspace. The manifest is the one infraweave gives an account,
   with `channels:history` besides, by which the run reads the channel
   back, and with addresses that lead nowhere.
3. Invite the app to the channel: `/invite @<the app's name>`.
4. Create the GitHub environment `hosted-chat-services`, admitting only
   `main` and with no reviewer, and set these in
   it. The IDs are secrets because GitHub prints variables into the
   public log:

| Setting | Kind | Holds | The run reads it as |
|---|---|---|---|
| `CHAT_SLACK_BOT_TOKEN` | secret | the app's bot token, `xoxb-…`, which does not expire | `LAB_SLACK_BOT_TOKEN` |
| `CHAT_SLACK_CHANNEL_ID` | secret | the channel's ID, `C…` | `LAB_SLACK_CHANNEL_ID` |
| `CHAT_SLACK_MEMBER_ID` | secret | the ID of a person in the workspace, `U…`, named as the one who acts | `LAB_SLACK_MEMBER_ID` |

Preflight asks Slack before anything is provisioned. It fails, naming the
setting, when one is missing, and with Slack's own code when Slack refuses
the token, the member or the channel. It also fails when the app lacks a
permission of the manifest, naming it, and when the app is not in the
channel.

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
`local-docker-services` deployment. `slack.url` is the relay's address on
loopback. The gherkin feature scenario plays the worker, over the worker
protocol.

**The token.** Only `infraweave-lab` reads the bot token. The relay gives
the server a token made for the run in answer to the OAuth exchange, takes
only that one, and puts the real one in its place on the way to Slack. It
forwards `chat.postMessage`, `chat.update`, `conversations.info` and
`users.info`, the methods infraweave calls, and refuses every other. The
test process, the servers and Terraform start without the `LAB_SLACK_*`
variables.

**The reads.** The gherkin feature scenarios ask the relay for the
channel's messages. It reads the channel at most every 1.5 seconds, within
Slack's limit of about fifty a minute.

## Evidence

The run directory's records and `evidence/`, for 14 days: `result.json`,
whose `chatService` names the service; `cleanup.json`, whose `chat`
section says how many messages were deleted; and a failed
gherkin feature scenario's server logs. When a run ends, the token, the run's own token
and the IDs of the workspace, the channel, the app and the member are
replaced in every file it leaves, and what people call the workspace and
the member in `evidence/`. The same values are masked or replaced in the
job's log. Slack's errors keep their code and message.

## Cleanup and readback

The run deletes the app's own messages from the channel before it starts,
which clears what an interrupted run left, and again on every exit,
passed or failed. A thread's replies go before its first message. It then
reads the channel again, and a message of the app that remains fails the
run. Messages of people are left alone. The Docker services are removed
and read back absent even when the messages could not be deleted.

One run at a time uses the channel, which the workflow's concurrency group
holds: a run would delete another's messages.

## Pass, skip and fail rules

- Pass: every selected gherkin feature scenario passes and cleanup is
  clean.
- Fail: a missing or refused setting, a failed test or a failed cleanup.
- Skip: never.
- A failure opens an issue for the service, or comments on the open one.
  It never blocks a merge.

## Cost and approval

Free GitHub-hosted runners and a free Slack workspace. The environment's
branch rule is the only approval.
