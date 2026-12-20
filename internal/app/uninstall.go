package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/weaveplatform/infraweave/internal/app/config"
	cloudapi "github.com/weaveplatform/infraweave/internal/cloud/api"
	cloudassembly "github.com/weaveplatform/infraweave/internal/cloud/assembly"
	"github.com/weaveplatform/infraweave/pkg/client/operator"
	"github.com/weaveplatform/infraweave/pkg/sdk"
)

// OperatorKey is an operator key of auth.operator.keys: its ULID and its
// secret, which infraweave uninstall exchanges for an operator token.
type OperatorKey struct {
	ID, Secret string
}

// ErrRemains fails an uninstall that leaves something it was asked to
// delete: a deletion the API refused, an organization that still holds
// it, or a cloud principal the final sweep could not delete.
var ErrRemains = errors.New("uninstall: something this installation created remains")

// The closing lines of an uninstall that deleted, each a fact about what
// no API call can delete.
var uninstallNotes = []string{
	"No AWS principal was created: the installation assumes roles its customers create.",
	"Entra ID keeps a deleted application restorable for 30 days.",
	"Each customer tenant keeps its service principal of an integration application until that tenant's administrator removes it.",
}

// entraSweepSkipped is the line an uninstall under cloud.azure.identity
// platform writes instead of sweeping Entra ID: outside the cluster it
// holds no platform assertion to sign in with.
const entraSweepSkipped = "skipped the sweep of Entra applications the operator application owns: " +
	"cloud.azure.identity platform signs in only inside the cluster under the platform identity, so the sweep must run there"

// Uninstall is infraweave uninstall: it signs in to the operator API at
// server.public_url with key and, organization by organization, lists
// what the installation holds there. Without del it writes one line per
// thing it would delete, "<organization> <kind> <ID> <name>", and
// deletes nothing. With del it deletes, through the operator API's
// deletions, each organization's stacks, then its Azure, Google Cloud and
// AWS integrations, reading each deletion back as a 404, then the
// organization, reading it back as a 404; a deletion refused is written,
// the organization kept and the next one taken. Once every organization
// is gone it deletes the cloud principals cloud's settings still find,
// which only a call that failed half-way leaves, except under
// cloud.azure.identity platform, whose Entra sweep it names as skipped
// since only the cluster holds the platform identity, and writes the closing
// notes. Anything left fails with ErrRemains. Nothing written holds a
// token or a secret.
//
// ref: decision 0020 § "Installation identities"
func Uninstall(ctx context.Context, c config.Config, key OperatorKey, out io.Writer, del bool) error {
	if err := c.Server.RequirePublicURL(); err != nil {
		return err //nolint:wrapcheck // names the setting
	}
	client, err := sdk.New(c.Server.PublicURL, sdk.WithAPIKey(key.ID, key.Secret))
	if err != nil {
		return err //nolint:wrapcheck // names itself
	}
	settings, skipped := c.Cloud, []string(nil)
	if settings.AzureSignsInAsPlatform() {
		settings.Azure = cloudassembly.Settings{}.Azure
		skipped = append(skipped, entraSweepSkipped)
	}
	principals, err := cloudassembly.Principals(cloudassembly.PrincipalsDeps{Settings: settings})
	if err != nil {
		return err //nolint:wrapcheck // names the setting
	}
	return uninstall(ctx, client.Operator, principals, out, del, skipped...)
}

// uninstaller is one run of Uninstall over the operator API's client op
// and the cloud's principals, writing to out.
type uninstaller struct {
	op         *operator.ClientWithResponses
	principals cloudapi.Principals
	out        io.Writer
	del        bool
	// skipped are the sweeps this process cannot run, each written in
	// place of its sweep.
	skipped []string
	// kept names what a refused deletion left, for ErrRemains.
	kept []string
}

func uninstall(
	ctx context.Context,
	op *operator.ClientWithResponses,
	principals cloudapi.Principals,
	out io.Writer,
	del bool,
	skipped ...string,
) error {
	u := &uninstaller{op: op, principals: principals, out: out, del: del, skipped: skipped}
	orgs, err := u.organizations(ctx)
	if err != nil {
		return err
	}
	for _, o := range orgs {
		if err := u.organization(ctx, o); err != nil {
			return err
		}
	}
	if del && len(u.kept) == 0 {
		// A kept integration still holds its principal, so the sweep waits
		// until every organization is gone.
		if err := u.sweep(ctx); err != nil {
			return err
		}
	}
	if del {
		for _, n := range uninstallNotes {
			u.line(n)
		}
	}
	if len(u.kept) > 0 {
		return fmt.Errorf("%w: %s", ErrRemains, strings.Join(u.kept, "; "))
	}
	return nil
}

// line writes s and a newline; a writer that fails loses the report,
// not the deletions.
func (u *uninstaller) line(s string) { _, _ = fmt.Fprintln(u.out, s) }

// organizations reads every page of the installation's organizations.
func (u *uninstaller) organizations(ctx context.Context) ([]operator.Organization, error) {
	var out []operator.Organization
	params := &operator.OrganizationsParams{}
	for {
		resp, err := u.op.OrganizationsWithResponse(ctx, params)
		if err != nil {
			return nil, fmt.Errorf("uninstall: list the organizations: %w", err)
		}
		if resp.JSON200 == nil {
			return nil, refusal("list the organizations", resp.HTTPResponse, resp.Body)
		}
		out = append(out, resp.JSON200.Items...)
		if resp.JSON200.NextCursor == nil || *resp.JSON200.NextCursor == "" {
			return out, nil
		}
		params.Cursor = resp.JSON200.NextCursor
	}
}

// item is a stack or an integration of an organization, as its contents
// name it.
type item struct{ kind, id, name string }

// deletionOrder is the order an organization's contents are deleted in:
// stacks first, each taking its attachments and its Google Cloud
// integration with it, then the integrations, Azure's first.
var deletionOrder = []operator.ContentItemKind{
	operator.ContentItemKindStack, operator.ContentItemKindAzure, operator.ContentItemKindGcp, operator.ContentItemKindAws,
}

// contents reads every page of o's accounts and answers what they hold
// in deletionOrder.
func (u *uninstaller) contents(ctx context.Context, o operator.Organization) ([]item, error) {
	byKind := map[operator.ContentItemKind][]item{}
	params := &operator.OrganizationContentsParams{}
	for {
		resp, err := u.op.OrganizationContentsWithResponse(ctx, o.Slug, params)
		if err != nil {
			return nil, fmt.Errorf("uninstall: list the contents of %s: %w", o.Slug, err)
		}
		if resp.JSON200 == nil {
			return nil, refusal("list the contents of "+o.Slug, resp.HTTPResponse, resp.Body)
		}
		for _, a := range resp.JSON200.Items {
			for _, i := range append(append([]operator.ContentItem{}, a.Stacks...), a.Integrations...) {
				byKind[i.Kind] = append(byKind[i.Kind], item{kind: string(i.Kind), id: i.Id, name: i.Name})
			}
		}
		if resp.JSON200.NextCursor == nil || *resp.JSON200.NextCursor == "" {
			break
		}
		params.Cursor = resp.JSON200.NextCursor
	}
	var out []item
	for _, k := range deletionOrder {
		out = append(out, byKind[k]...)
	}
	return out, nil
}

// organization lists o's contents and o, or deletes them, stopping at
// the first deletion refused, which keeps o.
func (u *uninstaller) organization(ctx context.Context, o operator.Organization) error {
	items, err := u.contents(ctx, o)
	if err != nil {
		return err
	}
	// A stack's deletion deletes its Google Cloud integration, which
	// shares its ID, so that integration is only read back.
	stacks := map[string]bool{}
	for _, i := range items {
		name := o.Slug + " " + i.kind + " " + i.id + " " + i.name
		if !u.del {
			u.line(name)
			continue
		}
		withStack := i.kind == string(operator.ContentItemKindGcp) && stacks[i.id]
		if refused := u.deleteItem(ctx, o.Slug, i, withStack); refused != "" {
			u.keep(name, refused)
			u.keep(o.Slug+" organization "+o.Id+" "+o.Name, "it still holds "+i.kind+" "+i.id)
			return nil
		}
		if i.kind == string(operator.ContentItemKindStack) {
			stacks[i.id] = true
		}
		u.line("deleted " + name)
	}
	name := o.Slug + " organization " + o.Id + " " + o.Name
	if !u.del {
		u.line(name)
		return nil
	}
	if refused := u.deleteOrganization(ctx, o.Slug); refused != "" {
		u.keep(name, refused)
		return nil
	}
	u.line("deleted " + name)
	return nil
}

// keep writes what a refused deletion left and why, and keeps it for
// ErrRemains.
func (u *uninstaller) keep(name, why string) {
	u.line("kept " + name + ": " + why)
	u.kept = append(u.kept, name)
}

// deleteItem deletes i of org and reads the deletion back as a 404, by
// deleting it again, or only reads it back when withStack says its
// stack's deletion deleted it; it answers why it could not, or "".
func (u *uninstaller) deleteItem(ctx context.Context, org string, i item, withStack bool) string {
	del := func() (reply, error) {
		if i.kind == string(operator.ContentItemKindStack) {
			resp, err := u.op.OrganizationStackDeleteWithResponse(ctx, org, i.id)
			if err != nil {
				return reply{}, err //nolint:wrapcheck // answered as the reason
			}
			return reply{resp.HTTPResponse, resp.Body}, nil
		}
		resp, err := u.op.OrganizationIntegrationDeleteWithResponse(ctx, org, operator.OrganizationIntegrationDeleteParamsKind(i.kind), i.id)
		if err != nil {
			return reply{}, err //nolint:wrapcheck // answered as the reason
		}
		return reply{resp.HTTPResponse, resp.Body}, nil
	}
	if withStack {
		return deleteThenGone(nil, del)
	}
	return deleteThenGone(del, del)
}

// deleteOrganization deletes org and reads it back as a 404; it answers
// why it could not, or "".
func (u *uninstaller) deleteOrganization(ctx context.Context, org string) string {
	return deleteThenGone(func() (reply, error) {
		resp, err := u.op.OrganizationDeleteWithResponse(ctx, org)
		if err != nil {
			return reply{}, err //nolint:wrapcheck // answered as the reason
		}
		return reply{resp.HTTPResponse, resp.Body}, nil
	}, func() (reply, error) {
		resp, err := u.op.OrganizationWithResponse(ctx, org)
		if err != nil {
			return reply{}, err //nolint:wrapcheck // answered as the reason
		}
		return reply{resp.HTTPResponse, resp.Body}, nil
	})
}

// reply is an operator API answer the generated client has already read
// and closed.
type reply struct {
	resp *http.Response
	body []byte
}

// deleteThenGone sends del, when there is one, accepting 200, 204 and a
// 404 for what is already gone, then read, which must answer 404; it
// answers why either fell short, or "".
func deleteThenGone(del, read func() (reply, error)) string {
	if del != nil {
		r, err := del()
		switch {
		case err != nil:
			return err.Error()
		case r.resp.StatusCode != http.StatusOK && r.resp.StatusCode != http.StatusNoContent && r.resp.StatusCode != http.StatusNotFound:
			return answered("the deletion", r.resp, r.body)
		}
	}
	r, err := read()
	switch {
	case err != nil:
		return err.Error()
	case r.resp.StatusCode != http.StatusNotFound:
		return answered("the read-back", r.resp, r.body)
	}
	return ""
}

// sweep deletes every cloud principal the installation's settings still
// find, writing each, and keeps one it could not delete.
func (u *uninstaller) sweep(ctx context.Context) error {
	for _, s := range u.skipped {
		u.line(s)
	}
	found, err := u.principals.List(ctx)
	if err != nil {
		return fmt.Errorf("%w: list the cloud principals: %w", ErrRemains, err)
	}
	for _, p := range found {
		name := "installation " + p.Kind + " " + p.ID + " " + p.Name
		if err := u.principals.Delete(ctx, p); err != nil {
			u.keep(name, err.Error())
			continue
		}
		u.line("deleted " + name)
	}
	return nil
}

// answered is what resp, an answer short of what was asked, says: its
// status, with its problem's slug and detail when it is one, and never
// its body otherwise.
func answered(what string, resp *http.Response, body []byte) string {
	if p, ok := sdk.AsProblem(sdk.Check(resp, body)); ok {
		return fmt.Sprintf("%s answered %d %s: %s", what, resp.StatusCode, p.Slug(), p.Detail)
	}
	return fmt.Sprintf("%s answered %d", what, resp.StatusCode)
}

// refusal is a listing the operator API refused.
func refusal(what string, resp *http.Response, body []byte) error {
	return fmt.Errorf("%w: %s", ErrUninstall, answered(what, resp, body))
}

// ErrUninstall is a listing the operator API refused, before anything is
// deleted from it.
var ErrUninstall = errors.New("uninstall")
