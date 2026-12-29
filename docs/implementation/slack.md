# Using infraweave from Slack

An account connected to a Slack workspace can show its runs in channels, and
people there can trigger, confirm and discard runs.

## Connect a workspace

An admin of the account connects it to one workspace. Either the installation
has a Slack app (`slack.client_id` and its neighbours in the
[configuration reference](configuration.md)), and you start at step 5, or the
account enters its own.

You need:

- **An account admin** of infraweave, with an API token or key.
- **A public HTTPS address** of infraweave, set as `server.public_url`. Slack
  sends commands, buttons and events to it, and only accepts
  [an HTTPS address](https://docs.slack.dev/authentication/installing-with-oauth)
  to return to.
- **Somebody who may install apps** in the workspace. Workspace owners can
  [restrict that](https://slack.com/help/articles/360003125231) to people they
  approve.

Then, in this order:

1. `GET /api/v1/slack-app-manifest` answers the manifest: a JSON string whose
   value is the JSON to paste. `jq -r .` turns one into the other.
2. Open [api.slack.com/apps](https://api.slack.com/apps), choose **Create New
   App**, then **From a manifest**. Choose the workspace, choose **JSON**,
   replace what is there with the manifest, and choose **Next** and
   **Create**
   ([Slack's description](https://docs.slack.dev/app-manifests/configuring-apps-with-app-manifests)).
   An app that isn't distributed can only be installed in the workspace it was
   created in, so choose the one to connect.
3. On the app's page **Basic Information**, under **App Credentials**, are the
   client ID, the client secret and the signing secret.
   `POST /api/v1/slack-app-config/set` takes them as `clientId`,
   `clientSecret` and `signingSecret`.
4. On the app's page **App Manifest**, let Slack
   [verify the request URL](https://docs.slack.dev/reference/app-manifest).
   Where the page doesn't offer it, open **Event Subscriptions** and choose
   **Retry** beside the request URL. infraweave can only answer Slack once it
   has the signing secret, so this fails before step 3. Without it, infraweave
   never learns that the app was removed.
5. `POST /api/v1/slack-integration/oauth/redirect` answers `providerUrl`. Open
   it within ten minutes in a browser that is signed in to Slack and to
   infraweave, and choose **Allow**. The browser has to be signed in to
   infraweave as the user who made the request: a request made with an API key
   can't be finished in a browser that is signed in as somebody else.
6. `GET /api/v1/slack-integration` answers the workspace once it is
   connected, and 404 before.

The app asks for these
[permissions](https://docs.slack.dev/reference/scopes), and reads no messages:

| Permission | Why |
|---|---|
| `channels:read` | Names the public channels |
| `chat:write`, `chat:write.public` | Writes messages, also in public channels that the app is no member of |
| `links:write` | Allows previews of addresses in messages, which infraweave turns off |
| `commands` | Offers `/infraweave` |
| `users:read` | Tells who sent a command or chose a button |
| `team:read` | Names the workspace |

To disconnect the workspace, remove the app in Slack: choose the workspace's
name, **Tools & settings**, **Manage apps**, **Installed apps**, the app, **App
details** and
[**Remove app**](https://slack.com/help/articles/360003125231).

## Give access

Nobody can do anything from Slack until an admin allows it, in one of three
ways:

- **A channel grant.** `POST /api/v1/managed-user-group-integrations` gives
  the people in a channel `READ`, `WRITE` or `ADMIN` on a space and the spaces
  below it. It covers members of the connected workspace only. People of
  another company who share the channel through Slack Connect get nothing from
  it, and neither does somebody whose workspace Slack does not state. Give
  such a person access in one of the next two ways.
- **A managed user's Slack member ID.** `slackMemberID` on the managed user
  gives that person their own permissions in every channel.
- **A login policy.** In an account that uses login policies, the policy
  alone decides, on `input.slack`. A policy that fails refuses. `input.slack.team.id`
  is the workspace the person belongs to, so a policy that requires yours
  refuses people of another company in a shared channel:

  ```rego
  package infraweave

  allow if input.slack.team.id == "T0123456789"

  roles["platform"]["space-writer"] if input.slack.team.id == "T0123456789"
  ```

  `is_stranger` does not tell them apart: Slack sets it to false for somebody
  who shares a channel with the app.

## Commands

| Command | What it does | Needs |
|---|---|---|
| `/infraweave subscribe <stack>` | Shows the stack's runs in the channel | read |
| `/infraweave unsubscribe <stack>` | Stops showing them | read |
| `/infraweave trigger <stack>` | Triggers a tracked run | write |
| `/infraweave help` | Lists the commands | nothing |

`<stack>` is the stack's slug. A private channel needs the app as a member:
invite it with `/invite`.

## Buttons

A run's message shows its planned changes to people who can read the stack,
with **Show planned changes** and **Hide planned changes**. **Confirm** and
**Discard** need write access, and follow the same rules as in infraweave: a
run that lacks an approval cannot be confirmed, and one that was already
confirmed, discarded or replaced does not change.

The run's history and the audit trail name the person by their Slack member
ID, and the managed user who has that ID.

## A policy's own message

A notification policy can write its own `message`, with Slack's markup:

```rego
slack contains {
  "channel_id": "C0EXAMPLE",
  "message": "*Ready*: ${{ event.run_updated.run.commit.message }}",
} if input.run_updated.state == "READY"
```

Put text from the event in a `${{ … }}` placeholder. infraweave escapes what a
placeholder inserts, so a commit message that holds `<!channel>` or
`<https://example.com|a link>` arrives as plain text. Write markup outside the
placeholder, because markup inside one is escaped too.

**Warning:** text that the policy joins into the message in Rego, as
`sprintf("Ready: %s", [input.run_updated.run.commit.message])` does, is sent
as it is. Whoever writes the commit message can then mention the whole channel
or hide an address behind other words.

A bare web address still becomes a link that shows the address itself.
