package chat

import (
	"context"
	"net/http"
	"os"
	"path/filepath"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/chat/front"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/chat/workbench"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
)

// service is what differs between Slack and Microsoft Teams.
type service struct {
	name string
	// kind and channelField are what a channel's access calls the service.
	kind, channelField string
	// mention begins a command.
	mention string
	// path answers the connection, and 404 when there is none.
	path string
	// follows is whether the stack's runs are shown in a channel.
	follows func(api.Stack) bool
	// waiting is how a message shows that its run waits for somebody.
	waiting string
	// person begins what a run's history calls somebody of the service.
	person string
	// fallsBack says that an answer for one person becomes one for the channel
	// where the service refuses the first.
	fallsBack bool
	// remove says how to remove the app.
	remove string
	// left is what of the check stays at the service.
	left string
	// before are the steps that connect the service, and after those of its
	// own that follow the common ones.
	before, after func(*walk) []step
}

// services are the ones --service takes.
var services = map[string]service{
	"slack": {
		name:         "Slack",
		kind:         "SLACK",
		channelField: "slackChannelID",
		mention:      "/infraweave",
		path:         "/slack-integration",
		follows:      func(s api.Stack) bool { return s.Integrations.Slack.Activated },
		waiting:      "a yellow bar beside it",
		person:       "Slack user ",
		remove:       "Remove the app from the workspace: in Slack choose the workspace's name, Tools & settings, Manage apps, then Installed apps, the app of this check, App details, and Remove app.",
		left:         "Delete the app of this check at https://api.slack.com/apps: open it, choose Basic Information, and at the bottom choose Delete App.",
		before:       slackSteps,
		after:        func(*walk) []step { return nil },
	},
	"teams": {
		name: "Microsoft Teams", kind: "MICROSOFT_TEAMS", channelField: "teamsChannelID", mention: "@infraweave", path: "/teams-integration",
		follows: func(s api.Stack) bool { return s.Integrations.Teams.Activated },
		waiting: "a yellow or amber heading", person: "Teams user ", fallsBack: true,
		remove: "Remove the app from the team: in Teams choose Apps, then Manage your apps, open the row of infraweave, and choose the bin beside the team.",
		left:   "Delete the custom app in Teams, and in Azure the Azure Bot and its app registration, unless you keep them for another check.",
		before: teamsSteps, after: teamsOwnSteps,
	},
}

// The buttons of a run's message.
const (
	showChanges = "run.show_changes"
	hideChanges = "run.hide_changes"
	confirm     = "run.confirm"
	discard     = "run.discard"
)

// steps are every step for the walk's service.
func (w *walk) steps() []step {
	out := append(w.service.before(w), []step{
		{"A channel without access is refused", true, w.refused},
		{"With read access, the channel follows the stack", true, w.subscribes},
		{"One message follows a run and changes in place", true, w.shows},
		{"The planned changes are shown and hidden", false, w.changes},
		{"With read access, Confirm is refused", false, w.confirmRefused},
		{"With write access, Confirm applies the run", false, w.confirms},
		{"The channel stops following the stack", false, w.unsubscribes},
	}...)
	out = append(out, w.service.after(w)...)
	return append(out, step{"Removing the app disconnects infraweave", false, w.removed})
}

func (w *walk) refused(ctx context.Context) (result, string, error) {
	ok, err := w.does(ctx, "Choose a public channel for the check, one that nobody else needs meanwhile, and "+w.say("subscribe "+workbench.Stack), front.Command, "subscribe")
	if err != nil || !ok {
		return ended(neverCame, err)
	}
	how, note, err := w.answered(ctx, `the answer "You are not allowed to read this Stack, …"`)
	if err != nil {
		return ended("", err)
	}
	follows, err := w.follows(ctx)
	switch {
	case err != nil:
		w.tell(err)
		return failed, refusedByAPI, nil
	case follows:
		return failed, "The channel follows the stack without access.", nil
	case w.public && w.service.fallsBack:
		// The refusal itself is right, and who saw it is a step of its own.
		return passed, note, nil
	}
	return how, note, nil
}

func (w *walk) subscribes(ctx context.Context) (result, string, error) {
	if ok, err := w.may(ctx, "READ"); err != nil || !ok {
		return ended(refusedByAPI, err)
	}
	w.op.Say("The channel may now read the stack. Again, " + w.say("subscribe "+workbench.Stack))
	if ok, err := w.until(ctx, "the channel follow the stack", w.follows); err != nil || !ok {
		return ended(neverCame, err)
	}
	return w.sees(ctx, `Does the channel show "Subscribed to `+workbench.Stack+`" to everybody?`)
}

func (w *walk) shows(ctx context.Context) (result, string, error) {
	if ok, err := w.trigger(ctx); err != nil || !ok {
		return ended("The run did not come to wait for confirmation.", err)
	}
	return w.sees(ctx, "The run now waits for confirmation. Is there exactly one message about it, whose state changed in place, with "+
		w.service.waiting+" and the buttons Confirm and Discard?")
}

func (w *walk) changes(ctx context.Context) (result, string, error) {
	if ok, err := w.does(ctx, "On the message, choose Show planned changes.", front.Press, showChanges); err != nil || !ok {
		return ended(neverCame, err)
	}
	if ok, err := w.yes(ctx, "Does the message now list terraform_data.check?"); err != nil || !ok {
		return ended(seenOnly, err)
	}
	if ok, err := w.does(ctx, "On the message, choose Hide planned changes.", front.Press, hideChanges); err != nil || !ok {
		return ended(neverCame, err)
	}
	return w.sees(ctx, "Is the list gone again?")
}

func (w *walk) confirmRefused(ctx context.Context) (result, string, error) {
	if ok, err := w.does(ctx, "On the message, choose Confirm. infraweave must refuse, because the channel may only read.", front.Press, confirm); err != nil || !ok {
		return ended(neverCame, err)
	}
	ok, err := w.yes(ctx, "Did infraweave tell you, and nobody else, that you are not allowed to write to the stack?")
	if err != nil {
		return ended("", err)
	}
	n, err := w.times(ctx, "CONFIRMED")
	switch {
	case err != nil:
		w.tell(err)
		return failed, refusedByAPI, nil
	case n > 0:
		return failed, "The run was confirmed without write access.", nil
	case !ok:
		return failed, seenOnly, nil
	}
	return passed, "", nil
}

func (w *walk) confirms(ctx context.Context) (result, string, error) {
	if ok, err := w.may(ctx, "WRITE"); err != nil || !ok {
		return ended(refusedByAPI, err)
	}
	w.op.Say("The channel may now write to the stack. On the message, choose Confirm again.")
	if ok, err := w.reaches(ctx, "FINISHED"); err != nil || !ok {
		return ended("The run did not finish.", err)
	}
	if ok, err := w.byPerson(ctx, "CONFIRMED"); err != nil || !ok {
		return ended("The run's history does not say that somebody of the service confirmed it.", err)
	}
	return w.sees(ctx, "Does the same message now say FINISHED, without the buttons Confirm and Discard?")
}

func (w *walk) unsubscribes(ctx context.Context) (result, string, error) {
	w.op.Say("Now " + w.say("unsubscribe "+workbench.Stack))
	if ok, err := w.until(ctx, "the channel stop following the stack", func(ctx context.Context) (bool, error) {
		follows, err := w.follows(ctx)
		return !follows, err
	}); err != nil || !ok {
		return ended(neverCame, err)
	}
	return passed, "", nil
}

func (w *walk) removed(ctx context.Context) (result, string, error) {
	w.op.Say(w.service.remove)
	if ok, err := w.until(ctx, "the app being removed", func(ctx context.Context) (bool, error) {
		connected, err := w.connected(ctx)
		return !connected, err
	}); err != nil || !ok {
		return ended(neverCame, err)
	}
	return passed, "", nil
}

// file puts something for the operator in the private directory.
func (w *walk) file(name string, content []byte) (string, error) {
	path := filepath.Join(w.directory, name)
	return path, os.WriteFile(path, content, 0o600) //nolint:wrapcheck // names the file
}

// connects waits until the service is connected.
func (w *walk) connects(ctx context.Context) (result, string, error) {
	if ok, err := w.until(ctx, w.service.name+" being connected", w.connected); err != nil || !ok {
		return ended(neverCame, err)
	}
	return passed, "", nil
}

func slackSteps(w *walk) []step {
	return []step{
		{"An app is made from infraweave's manifest", true, w.slackApp},
		{"infraweave takes the app's credentials", true, func(ctx context.Context) (result, string, error) {
			w.op.Say(
				"On the app's page Basic Information, under App Credentials, are the Client ID, the Client Secret and the Signing Secret. They go to the infraweave of this check alone.",
			)
			return w.enters(ctx, "/slack-app-config/set", func(again bool) (any, error) {
				var in api.SlackAppConfigInput
				for _, c := range []struct {
					into      *string
					name, env string
					secret    bool
				}{
					{&in.ClientId, "Client ID", "LAB_SLACK_CLIENT_ID", false},
					{&in.ClientSecret, "Client Secret", "LAB_SLACK_CLIENT_SECRET", true},
					{&in.SigningSecret, "Signing Secret", "LAB_SLACK_SIGNING_SECRET", true},
				} {
					var err error
					if *c.into, err = w.credential(ctx, c.name, c.env, c.secret, again); err != nil {
						return nil, err
					}
				}
				return in, nil
			})
		}},
		{"Slack verifies the request address", true, func(ctx context.Context) (result, string, error) {
			ok, err := w.does(
				ctx,
				"infraweave can now answer Slack's question whether the address is its own. On the app's page App Manifest, choose the link that verifies the Request URL. "+
					"Where there is none, open Event Subscriptions and choose Retry beside the Request URL, then Save Changes if it is offered.",
				front.Verification,
				"",
			)
			if err != nil || !ok {
				return ended(neverCame, err)
			}
			return w.sees(ctx, "Does the page say Verified?")
		}},
		{"An admin of the workspace accepts the app", true, w.slackConnect},
	}
}

func (w *walk) slackApp(ctx context.Context) (result, string, error) {
	var manifest string
	if ok, err := w.api(ctx, http.MethodGet, "/slack-app-manifest", nil, &manifest); err != nil || !ok {
		return ended(refusedByAPI, err)
	}
	path, err := w.file("slack-manifest.json", []byte(manifest))
	if err != nil {
		return ended("", err)
	}
	w.op.Say("The app's manifest is in this file:\n\n    " + path + "\n\nOpen https://api.slack.com/apps, choose Create New App, then From a manifest, choose your workspace, " +
		"choose JSON, put the file's content in place of what is there, choose Next and then Create.")
	return w.sees(ctx, "Did Slack create the app, without an error about the manifest?")
}

func (w *walk) slackConnect(ctx context.Context) (result, string, error) {
	var to api.OAuthRedirect
	if ok, err := w.api(ctx, http.MethodPost, "/slack-integration/oauth/redirect", nil, &to); err != nil || !ok {
		return ended(refusedByAPI, err)
	}
	w.op.Say("Within ten minutes, open this address in the browser where you are signed in to Slack, and choose Allow:\n\n    " + to.ProviderUrl)
	return w.connects(ctx)
}

func teamsSteps(w *walk) []step {
	return []step{
		{"A bot is registered in Azure", true, func(ctx context.Context) (result, string, error) {
			var config api.TeamsAppConfig
			if ok, err := w.api(ctx, http.MethodGet, "/teams-app-config", nil, &config); err != nil || !ok {
				return ended(refusedByAPI, err)
			}
			w.op.Say("In the Azure portal, open your Azure Bot resource, or create one of the type Single Tenant in the tenant of your team. " +
				"docs/implementation/teams.md says how. On its page Configuration, set this Messaging endpoint and choose Apply:\n\n    " + config.MessagingEndpoint +
				"\n\nOn its page Channels, add Microsoft Teams with the messaging of the commercial cloud, or of GCC for a GCC tenant.")
			return w.sees(ctx, "Did Azure take the endpoint, and does Channels list Microsoft Teams?")
		}},
		{"infraweave takes the bot's credentials", true, func(ctx context.Context) (result, string, error) {
			w.op.Say(
				"The bot's page Configuration has the Microsoft App ID and the App Tenant ID. A client secret is made under Manage Password. It goes to the infraweave of this check alone.",
			)
			return w.enters(ctx, "/teams-app-config/set", func(again bool) (any, error) {
				in, cloud := api.TeamsAppConfigInput{}, api.TeamsCloud("COMMERCIAL")
				for _, c := range []struct {
					into      *string
					name, env string
					secret    bool
				}{
					{&in.TenantID, "App Tenant ID", "LAB_TEAMS_TENANT_ID", false},
					{&in.AppID, "Microsoft App ID", "LAB_TEAMS_APP_ID", false},
					{&in.ClientSecret, "Client secret (its Value, not its Secret ID)", "LAB_TEAMS_CLIENT_SECRET", true},
				} {
					var err error
					if *c.into, err = w.credential(ctx, c.name, c.env, c.secret, again); err != nil {
						return nil, err
					}
				}
				gcc, err := w.yes(ctx, "Is the tenant in Microsoft's GCC, the cloud for the US government?")
				if gcc {
					cloud = "GCC"
				}
				in.Cloud = &cloud
				return in, err
			})
		}},
		{"Teams takes the app package, and adding it connects the team", true, w.teamsConnect},
	}
}

func (w *walk) teamsConnect(ctx context.Context) (result, string, error) {
	var pack []byte
	if ok, err := w.api(ctx, http.MethodGet, "/teams-app-package", nil, &pack); err != nil || !ok {
		return ended(refusedByAPI, err)
	}
	path, err := w.file("infraweave-teams.zip", pack)
	if err != nil {
		return ended("", err)
	}
	w.op.Say("The app package is this file:\n\n    " + path + "\n\nIn Teams choose Apps, Manage your apps, Upload an app, Upload a custom app, and choose the file. " +
		"Then choose Add to a team, and choose a public channel of the team for the check.")
	return w.connects(ctx)
}
