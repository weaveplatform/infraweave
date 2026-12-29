// Package chat is infraweave-lab's chat command: a check of the Slack or
// Microsoft Teams integration against the real service, which a maintainer
// starts by hand. No scheduled or pull-request run can do it, because it
// needs a person who signs in to the service and sees what a channel shows.
//
// The command starts an infraweave of its own (chat/workbench), leads the
// operator through connecting the service, giving a channel access, following
// a run, acting on it and removing the app, one instruction at a time, and
// checks each result through infraweave's API and the requests that came in.
// It asks only about what a person alone can see.
//
// # Input and output
//
// The settings come from the load function NewCommand is given: the chat
// section of infraweave-lab's configuration. The service's credentials are no
// setting: they come from LAB_SLACK_CLIENT_ID, LAB_SLACK_CLIENT_SECRET,
// LAB_SLACK_SIGNING_SECRET, LAB_TEAMS_TENANT_ID, LAB_TEAMS_APP_ID and
// LAB_TEAMS_CLIENT_SECRET, or from the terminal, which shows no secret, and go
// to infraweave's API alone. The command writes one Markdown file with the
// outcome of each step, whose every word but the commit and the date is
// written in this package, so it can be published. It refuses to run without
// a terminal, and removes all it started, also after a failure or an
// interrupt.
//
// # Dependencies
//
// cobra for the command, golang.org/x/term for the terminal,
// internal/devtools/lab's chat/workbench for the installation, chat/front for
// the service's requests, command for the processes and evidence to scrub
// errors.
package chat
