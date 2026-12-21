package http

import (
	"context"

	configapi "github.com/weaveplatform/infraweave/internal/configuration/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/port"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

// configure fills v's attachedContexts, config and runtimeConfig from
// m's rows, and attachedPolicies with those p may read; each list stays
// empty while its reader is unbound.
func (s Server) configure(ctx context.Context, p kernel.Principal, m port.Module, v *api.Module) error {
	if err := s.policies(ctx, p, m, v); err != nil {
		return err
	}
	if s.attached.Contexts == nil || s.attached.Environment == nil {
		return nil
	}
	acct := p.AccountID
	as, own, err := s.svc.Configuration(ctx, acct, m.ID)
	if err != nil {
		return err //nolint:wrapcheck // the store names the read
	}
	attached, err := s.attached.Contexts.AttachedContexts(ctx, acct, as)
	if err != nil {
		return err //nolint:wrapcheck // the configuration domain names the read
	}
	in := configapi.ResolveRequest{Elements: own}
	bySlug := make(map[string]api.StackContextAttachment, len(attached))
	for _, c := range attached {
		view := contextView(c)
		v.AttachedContexts = append(v.AttachedContexts, view)
		bySlug[c.Slug] = view
		in.Contexts = append(in.Contexts, configapi.ContextPriority{
			Context: c.Attachment.Context, Priority: c.Attachment.Priority, Auto: c.Attachment.Auto,
		})
	}
	for _, e := range own {
		v.Config = append(v.Config, elementView(e))
	}
	resolved, err := s.attached.Environment.ResolveFor(ctx, acct, in)
	if err != nil {
		return err //nolint:wrapcheck // the configuration domain names the read
	}
	for _, e := range resolved.Elements {
		out := api.ConfigElementWithSource{Element: elementView(e)}
		if e.Source != configapi.SourceModule {
			if c, ok := bySlug[e.Context]; ok {
				out.Context = &c
			}
		}
		v.RuntimeConfig = append(v.RuntimeConfig, out)
	}
	return nil
}

// contextView is a context attachment as the module view answers it.
func contextView(c configapi.AttachedContext) api.StackContextAttachment {
	config := make([]api.ConfigElement, 0, len(c.Config))
	for _, e := range c.Config {
		config = append(config, elementView(e))
	}
	labels := c.Labels
	if labels == nil {
		labels = []string{}
	}
	return api.StackContextAttachment{
		Id: c.Attachment.ID.String(), ContextId: c.Slug, ContextName: c.Name,
		ContextDescription: c.Description, ContextLabels: labels, ContextHooks: hooksOf(c.Hooks),
		Config: config, Priority: c.Attachment.Priority, IsAutoattached: c.Attachment.Auto,
	}
}

// elementView is e as the API answers it; a write-only value is never
// answered.
func elementView(e configapi.Element) api.ConfigElement {
	v := api.ConfigElement{
		Id: e.Name, Type: api.ENVIRONMENTVARIABLE, Checksum: e.Checksum,
		Description: e.Description, FileMode: e.FileMode, WriteOnly: e.WriteOnly,
	}
	if e.FileMount {
		v.Type = api.FILEMOUNT
	}
	if !e.WriteOnly && e.Value != nil {
		value := string(e.Value.Reveal())
		v.Value = &value
	}
	if !e.CreatedAt.IsZero() {
		v.CreatedAt = new(unix(e.CreatedAt.Unix()))
	}
	return v
}

// hooksOf is each phase's commands, an empty list for a phase with none.
func hooksOf(h map[string][]string) api.Hooks {
	at := func(phase string) []string {
		if cmds := h[phase]; cmds != nil {
			return cmds
		}
		return []string{}
	}
	return api.Hooks{
		BeforeInit: at(stacksapi.BeforeInit), AfterInit: at(stacksapi.AfterInit),
		BeforePlan: at(stacksapi.BeforePlan), AfterPlan: at(stacksapi.AfterPlan),
		BeforeApply: at(stacksapi.BeforeApply), AfterApply: at(stacksapi.AfterApply),
		BeforeDestroy: at(stacksapi.BeforeDestroy), AfterDestroy: at(stacksapi.AfterDestroy),
		BeforePerform: at(stacksapi.BeforePerform), AfterPerform: at(stacksapi.AfterPerform),
		AfterRun: at(stacksapi.AfterRun),
	}
}
