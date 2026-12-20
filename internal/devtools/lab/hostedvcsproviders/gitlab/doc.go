// Package gitlab is GitLab as a provider of the vcs platform: GitLab
// Community Edition in a container the run starts on the runner, and, for
// a run attached to a cloud deployment, which cannot reach that container,
// Hosted, the lab's group on gitlab.com. GitLab.com grants group and
// project access tokens on paid tiers alone, and a self-managed instance
// on every tier.
//
// Start issues the run's certificate, starts the container on the
// loopback with it, waits for the sign-in page and makes the
// administrator's token, which the root and the push of the fixed
// history use. Its hooks reach the run over the Docker bridge: Start
// allows local requests in the application settings, then restarts Puma
// and Sidekiq, whose in-memory copies of the settings would otherwise
// refuse those hooks until they expire. Remaining reads back the run's
// projects and removes for good any it finds, marking it for deletion
// first, as GitLab requires; Stop removes the container and reads back
// that it is gone.
//
// Provider.Attached is Hosted, which a run reaches only when it is
// attached to a cloud deployment, never because a variable is set. It
// starts nothing and mints nothing: the root makes the run's group, named
// as a run repository is, as a subgroup of the lab's group, with the
// group owner's stored token. Its Sweep lists the lab group's own
// subgroups and deletes those named as run repositories more than a day
// old, since the cloud hosting environments share the group; its
// Remaining reads the run's projects and group back by path, which GitLab
// renames when it marks one for deletion.
//
// # Input and output
//
// The container needs no prerequisite. It runs the Docker CLI, reaches
// the container over HTTPS through the run's CA, and keeps the
// certificate, the CA bundle and the token in the provider's private
// directory. Hosted reads LAB_GITLAB_GROUP and LAB_GITLAB_TOKEN, both
// secrets, reaches gitlab.com's API with the token in a header alone, and
// writes nothing.
//
// # Dependencies
//
// internal/devtools/lab/hostedvcsproviders for the provider contract,
// internal/devtools/lab/pki for the certificate, internal/devtools/lab/
// journal for the token's file and test/deps for the image's pin.
package gitlab
