package postgres_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/problem"
	stackshttp "github.com/weaveplatform/infraweave/internal/stacks/adapters/http"
)

// problemOf is err's problem type and its body, failing when err is no
// problem.
func problemOf(t *testing.T, err error) problem.Problem {
	t.Helper()
	pe, ok := errors.AsType[*problem.Error](err)
	if !ok {
		t.Fatalf("err = %v, want a problem", err)
	}
	return pe.Problem
}

// TestAccHandlers drives each Stacks operation through the domain's
// partial over the fixture's service, as the route table hands it a
// request it has authorized, and checks the view and each refusal.
func TestAccHandlers(t *testing.T) {
	f := newFixture(t)
	s := stackshttp.New(f.svc, f.graph, f.authz, f.spaces, f.catalog)
	admin := kernel.WithPrincipal(t.Context(), f.admin)
	writer := kernel.WithPrincipal(t.Context(), f.writer)
	reader := kernel.WithPrincipal(t.Context(), f.reader)
	tf := api.StackConfigVendorInput{Terraform: &api.StackConfigVendorTerraformInput{
		Version: new(">= 1.5, < 2.0"), Workspace: new("prod"),
	}}
	in := api.StackInput{
		Name: "Infra", Repository: "infra", Branch: "main", Space: new("team"),
		Labels: &[]string{"b", "a"}, BeforePlan: &[]string{"make"}, VendorConfig: &tf,
		Provider: new(api.VCSProviderGITLAB), Administrative: new(true),
	}
	created, err := s.StackCreate(admin, api.StackCreateRequestObject{
		Body: &api.StackCreateRequest{Input: in, ManageState: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	v := created.(api.StackCreate201JSONResponse).Body
	if v.Id != "infra" || v.Space != "team" || v.SpaceDetails.Id != "team" || v.Administrative ||
		v.Provider != api.VCSProviderGITLAB || !v.ManagesStateFile || v.State != api.StackStateNONE ||
		!reflect.DeepEqual(v.Labels, []string{"a", "b"}) ||
		!reflect.DeepEqual(v.Hooks.BeforePlan, []string{"make"}) || v.Hooks.AfterRun == nil ||
		v.AttachedContexts == nil || !v.CanWrite || len(v.AllowedActions) != 4 {
		t.Errorf("created %+v", v)
	}
	vendor, err := v.VendorConfig.AsStackConfigVendorTerraform()
	if err != nil || *vendor.Version != ">= 1.5, < 2.0" || *vendor.Workspace != "prod" ||
		vendor.WorkflowTool != api.TerraformWorkflowToolTERRAFORMFOSS {
		t.Errorf("vendorConfig %+v, %v", vendor, err)
	}

	in.TerraformVersion = new("1.9.0")
	in.Description = new("ours")
	updated, err := s.StackUpdate(admin, api.StackUpdateRequestObject{StackId: "infra", Body: &in})
	if err != nil {
		t.Fatal(err)
	}
	v = updated.(api.StackUpdate200JSONResponse).Body
	if vendor, _ := v.VendorConfig.AsStackConfigVendorTerraform(); *v.Description != "ours" ||
		*vendor.Version != "1.9.0" {
		t.Errorf("updated %+v, vendor %+v", v, vendor)
	}
	tag := updated.(api.StackUpdate200JSONResponse).Headers.ETag
	if tag == nil || *tag != `"2"` {
		t.Errorf("the update's ETag = %v", tag)
	}
	stale := `"1"`
	_, err = s.StackPatch(admin, api.StackPatchRequestObject{
		StackId: "infra", Params: api.StackPatchParams{IfMatch: &stale},
		Body: &api.MergePatch{"branch": "dev"},
	})
	if !errors.Is(err, kernel.ErrStale) {
		t.Errorf("a patch of a stale version = %v", err)
	}
	patched, err := s.StackPatch(admin, api.StackPatchRequestObject{
		StackId: "infra", Params: api.StackPatchParams{IfMatch: tag},
		Body: &api.MergePatch{"description": nil, "labels": []any{"c"}, "autodeploy": true},
	})
	if err != nil {
		t.Fatal(err)
	}
	p := patched.(api.StackPatch200JSONResponse)
	if vendor, _ := p.Body.VendorConfig.AsStackConfigVendorTerraform(); p.Body.Description != nil ||
		!reflect.DeepEqual(p.Body.Labels, []string{"c"}) || !p.Body.Autodeploy ||
		p.Body.Branch != "main" || p.Body.Space != "team" || p.Body.Provider != api.VCSProviderGITLAB ||
		!reflect.DeepEqual(p.Body.Hooks.BeforePlan, []string{"make"}) ||
		*vendor.Version != "1.9.0" || *vendor.Workspace != "prod" || *p.Headers.ETag != `"3"` {
		t.Errorf("patched %+v, vendor %+v", p.Body, vendor)
	}
	_, err = s.StackPatch(admin, api.StackPatchRequestObject{
		StackId: "infra", Body: &api.MergePatch{"labels": []any{"a", "a"}},
	})
	if inv, ok := errors.AsType[*kernel.Invalid](err); !ok || inv.Errors[0].Pointer != "/labels/1" {
		t.Errorf("a patch with a duplicate label = %v", err)
	}
	_, err = s.StackPatch(admin, api.StackPatchRequestObject{StackId: "gone"})
	if p := problemOf(t, err); p.Status != 404 {
		t.Errorf("a patch of a missing stack = %+v", p)
	}
	in.Description = new("ours")

	tofu := api.StackInput{
		Name: "Tofu", Repository: "infra", Branch: "main", Space: new("team"), Provider: new(api.VCSProviderGIT),
		VendorConfig: &api.StackConfigVendorInput{Opentofu: &api.StackConfigVendorOpenTofuInput{
			Concise: new(true), LockfileReadonly: new(true),
		}},
	}
	created, err = s.StackCreate(admin, api.StackCreateRequestObject{
		Body: &api.StackCreateRequest{Input: tofu, Slug: new("tofu")},
	})
	if err != nil {
		t.Fatal(err)
	}
	ot, err := created.(api.StackCreate201JSONResponse).Body.VendorConfig.AsStackConfigVendorOpenTofu()
	if err != nil || !ot.Concise || !ot.LockfileReadonly || ot.WorkflowTool != api.OpenTofuWorkflowToolOPENTOFU {
		t.Errorf("an OpenTofu stack's vendorConfig %+v, %v", ot, err)
	}
	external := func(at string, err error) {
		t.Helper()
		inv, ok := errors.AsType[*kernel.Invalid](err)
		if !ok || len(inv.Errors) != 1 ||
			inv.Errors[0].Pointer != at+"/vendorConfig/opentofu/externalStateAccessEnabled" ||
			inv.Errors[0].Reason != kernel.ReasonRule {
			t.Errorf("external state access without managed state = %v", err)
		}
	}
	tofu.VendorConfig.Opentofu.ExternalStateAccessEnabled = new(true)
	_, err = s.StackCreate(admin, api.StackCreateRequestObject{
		Body: &api.StackCreateRequest{Input: tofu, Slug: new("tofu-external")},
	})
	external("/input", err)
	_, err = s.StackUpdate(admin, api.StackUpdateRequestObject{StackId: "tofu", Body: &tofu})
	external("", err)
	tofu.VendorConfig.Opentofu.ExternalStateAccessEnabled = nil
	tf.Terraform.ExternalStateAccessEnabled = new(true)
	if _, err := s.StackUpdate(
		admin,
		api.StackUpdateRequestObject{StackId: "infra", Body: &in},
	); err != nil {
		t.Fatal(err)
	}
	infra, err := f.svc.BySlug(t.Context(), f.acct, "infra")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := f.svc.Settings(t.Context(), f.acct, infra.ID); err != nil ||
		!got.ExternalStateAccess {
		t.Errorf("a managed stack's external state access = %+v, %v", got.ExternalStateAccess, err)
	}
	tf.Terraform.ExternalStateAccessEnabled = nil

	listed, err := s.Stacks(
		reader,
		api.StacksRequestObject{Params: api.StacksParams{Limit: new(int32(1))}},
	)
	if err != nil {
		t.Fatal(err)
	}
	page := listed.(api.Stacks200JSONResponse).Body
	if len(page.Items) != 1 || page.Items[0].Id != "infra" || page.NextCursor == nil ||
		page.Items[0].CanWrite {
		t.Errorf("first page %+v", page)
	}
	listed, err = s.Stacks(reader, api.StacksRequestObject{Params: api.StacksParams{
		Cursor: page.NextCursor,
	}})
	if err != nil {
		t.Fatal(err)
	}
	if page := listed.(api.Stacks200JSONResponse).Body; len(page.Items) != 1 ||
		page.Items[0].Id != "tofu" || page.NextCursor != nil {
		t.Errorf("second page %+v", page)
	}
	empty := kernel.WithPrincipal(t.Context(), kernel.Principal{AccountID: f.acct})
	listed, err = s.Stacks(empty, api.StacksRequestObject{})
	if err != nil || len(listed.(api.Stacks200JSONResponse).Body.Items) != 0 {
		t.Errorf("a list for a caller who reads nothing = %+v, %v", listed, err)
	}

	for _, c := range []struct {
		name string
		call func() (any, error)
	}{
		{"lock", func() (any, error) {
			return s.StackLock(writer, api.StackLockRequestObject{
				StackId: "infra", Body: &api.StackLockRequest{Note: new("mine")},
			})
		}},
		{"star", func() (any, error) {
			return s.StarSet(reader, api.StarSetRequestObject{
				StackId: "infra", Body: &api.StarSetRequest{Star: true},
			})
		}},
		{"disable", func() (any, error) {
			return s.StackDisable(admin, api.StackDisableRequestObject{StackId: "infra"})
		}},
		{"enable", func() (any, error) {
			return s.StackEnable(admin, api.StackEnableRequestObject{StackId: "infra"})
		}},
	} {
		if _, err := c.call(); err != nil {
			t.Errorf("%s = %v", c.name, err)
		}
	}
	read, err := s.Stack(reader, api.StackRequestObject{StackId: "infra"})
	if err != nil {
		t.Fatal(err)
	}
	if v := read.(api.Stack200JSONResponse).Body; !v.Starred || *v.LockedBy != "writer" ||
		*v.LockNote != "mine" || v.LockedAt == nil || v.IsDisabled {
		t.Errorf("read %+v", v)
	}
	if tag := read.(api.Stack200JSONResponse).Headers.ETag; tag == nil || *tag == `"3"` {
		t.Errorf("the read's ETag after four writes = %v", tag)
	}
	_, err = s.StackLock(admin, api.StackLockRequestObject{StackId: "infra"})
	if p := problemOf(t, err); p.Status != 409 || p.LockedBy != "writer" {
		t.Errorf("a second lock = %+v", p)
	}
	_, err = s.StackUnlock(reader, api.StackUnlockRequestObject{StackId: "infra"})
	if p := problemOf(t, err); p.Status != 403 || p.Action != "STACK_UNLOCK_FORCE" {
		t.Errorf("another caller's unlock = %+v", p)
	}
	if _, err := s.StackUnlock(writer, api.StackUnlockRequestObject{StackId: "infra"}); err != nil {
		t.Errorf("the holder's unlock = %v", err)
	}

	_, err = s.StackCreate(admin, api.StackCreateRequestObject{
		Body: &api.StackCreateRequest{Input: in},
	})
	if p := problemOf(t, err); p.Status != 409 {
		t.Errorf("a create of a taken slug = %+v", p)
	}
	hidden := in
	hidden.Space = new("hidden")
	_, err = s.StackUpdate(admin, api.StackUpdateRequestObject{StackId: "infra", Body: &hidden})
	if p := problemOf(t, err); p.Status != 404 {
		t.Errorf("a move to a hidden space = %+v", p)
	}
	_, err = s.Stack(admin, api.StackRequestObject{StackId: "gone"})
	if p := problemOf(t, err); p.Status != 404 {
		t.Errorf("a missing stack = %+v", p)
	}
	bad := in
	bad.TerraformVersion = new("latest")
	_, err = s.StackCreate(admin, api.StackCreateRequestObject{
		Body: &api.StackCreateRequest{Input: bad, Slug: new("other")},
	})
	if inv, ok := errors.AsType[*kernel.Invalid](
		err,
	); !ok ||
		inv.Errors[0].Pointer != "/input/terraformVersion" {
		t.Errorf("a bad version = %v", err)
	}

	in.Name = "Infra Renamed"
	if _, err := s.StackUpdate(
		admin,
		api.StackUpdateRequestObject{StackId: "infra", Body: &in},
	); err != nil {
		t.Fatal(err)
	}
	reslugged, err := s.StackReslug(admin, api.StackReslugRequestObject{StackId: "infra"})
	if err != nil || reslugged.(api.StackReslug200JSONResponse).Body.Id != "infra-renamed" {
		t.Errorf("Reslug = %+v, %v", reslugged, err)
	}
	_, err = s.StackDelete(admin, api.StackDeleteRequestObject{
		StackId: "infra-renamed", Params: api.StackDeleteParams{IfMatch: &stale},
	})
	if !errors.Is(err, kernel.ErrStale) {
		t.Errorf("a delete of a stale version = %v", err)
	}
	deleted, err := s.StackDelete(admin, api.StackDeleteRequestObject{StackId: "infra-renamed"})
	if err != nil {
		t.Fatal(err)
	}
	if v := deleted.(api.StackDelete200JSONResponse).Body; !v.Deleted || v.Deleting {
		t.Errorf("deleted %+v", v)
	}
	_, err = s.StackDelete(admin, api.StackDeleteRequestObject{StackId: "infra-renamed"})
	if p := problemOf(t, err); p.Status != 404 {
		t.Errorf("a second delete = %+v", p)
	}

	anonymous := context.Background()
	for name, call := range map[string]func() error{
		"stacks": func() error { _, err := s.Stacks(anonymous, api.StacksRequestObject{}); return err },
		"stack": func() error {
			_, err := s.Stack(anonymous, api.StackRequestObject{StackId: "tofu"})
			return err
		},
		"stackCreate": func() error {
			_, err := s.StackCreate(anonymous, api.StackCreateRequestObject{
				Body: &api.StackCreateRequest{Input: tofu},
			})
			return err
		},
		"stackUpdate": func() error {
			_, err := s.StackUpdate(anonymous, api.StackUpdateRequestObject{StackId: "tofu", Body: &tofu})
			return err
		},
		"stackDelete": func() error {
			_, err := s.StackDelete(anonymous, api.StackDeleteRequestObject{StackId: "tofu"})
			return err
		},
		"stackPatch": func() error {
			_, err := s.StackPatch(anonymous, api.StackPatchRequestObject{StackId: "tofu"})
			return err
		},
		"stackReslug": func() error {
			_, err := s.StackReslug(anonymous, api.StackReslugRequestObject{StackId: "tofu"})
			return err
		},
	} {
		if p := problemOf(t, call()); p.Status != 401 {
			t.Errorf("%s with no principal = %+v", name, p)
		}
	}
	if _, err := json.Marshal(v); err != nil {
		t.Errorf("the view does not encode: %v", err)
	}
}

// TestAccHandlersUnavailable checks that each operation fails, and not
// as a missing stack, once the database is gone.
func TestAccHandlersUnavailable(t *testing.T) {
	f := newFixture(t)
	s := stackshttp.New(f.svc, f.graph, f.authz, f.spaces, f.catalog)
	ctx := kernel.WithPrincipal(t.Context(), f.admin)
	in := api.StackInput{Name: "Infra", Repository: "infra", Branch: "main", Space: new("team"), Provider: new(api.VCSProviderGIT)}
	if _, err := s.StackCreate(ctx, api.StackCreateRequestObject{
		Body: &api.StackCreateRequest{Input: in},
	}); err != nil {
		t.Fatal(err)
	}
	f.db.Close()
	for name, call := range map[string]func() error{
		"stacks": func() error { _, err := s.Stacks(ctx, api.StacksRequestObject{}); return err },
		"stack": func() error {
			_, err := s.Stack(ctx, api.StackRequestObject{StackId: "infra"})
			return err
		},
		"stackCreate": func() error {
			_, err := s.StackCreate(ctx, api.StackCreateRequestObject{
				Body: &api.StackCreateRequest{Input: in, Slug: new("other")},
			})
			return err
		},
		"stackUpdate": func() error {
			_, err := s.StackUpdate(ctx, api.StackUpdateRequestObject{StackId: "infra", Body: &in})
			return err
		},
		"stackDelete": func() error {
			_, err := s.StackDelete(ctx, api.StackDeleteRequestObject{StackId: "infra"})
			return err
		},
		"stackPatch": func() error {
			_, err := s.StackPatch(ctx, api.StackPatchRequestObject{StackId: "infra"})
			return err
		},
		"stackDisable": func() error {
			_, err := s.StackDisable(ctx, api.StackDisableRequestObject{StackId: "infra"})
			return err
		},
		"stackEnable": func() error {
			_, err := s.StackEnable(ctx, api.StackEnableRequestObject{StackId: "infra"})
			return err
		},
		"starSet": func() error {
			_, err := s.StarSet(ctx, api.StarSetRequestObject{
				StackId: "infra", Body: &api.StarSetRequest{Star: true},
			})
			return err
		},
	} {
		err := call()
		if pe, ok := errors.AsType[*problem.Error](
			err,
		); err == nil ||
			ok && pe.Problem.Status == 404 {
			t.Errorf("%s on a closed database = %v", name, err)
		}
	}
}

// TestAccHandlersTerragrunt reads a Terragrunt stack back as Terragrunt:
// its settings, whether infraweave keeps its state as its create decided,
// and the releases its runs would use, each vendor and constraint read
// from the catalogue once a page and null where none is listed.
func TestAccHandlersTerragrunt(t *testing.T) {
	f := newFixture(t)
	s := stackshttp.New(f.svc, f.graph, f.authz, f.spaces, f.catalog)
	admin := kernel.WithPrincipal(t.Context(), f.admin)
	create := func(name string, top *string, tg api.StackConfigVendorTerragruntInput) api.Stack {
		t.Helper()
		res, err := s.StackCreate(admin, api.StackCreateRequestObject{
			Body: &api.StackCreateRequest{ManageState: true, Input: api.StackInput{
				Name: name, Repository: "infra", Branch: "main", Space: new("team"), Provider: new(api.VCSProviderGIT),
				TerraformVersion: top,
				VendorConfig:     &api.StackConfigVendorInput{Terragrunt: &tg},
			}},
		})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		return res.(api.StackCreate201JSONResponse).Body
	}
	read := func(v api.Stack) api.StackConfigVendorTerragrunt {
		t.Helper()
		tg, err := v.VendorConfig.AsStackConfigVendorTerragrunt()
		if err != nil || tg.Kind != api.StackConfigVendorTerragruntKindStackConfigVendorTerragrunt {
			t.Fatalf("%s's vendorConfig %+v, %v", v.Id, tg, err)
		}
		return tg
	}
	versions := func(tg, tool *string, t api.TerragruntTool) api.EffectiveTerragruntVersionResult {
		return api.EffectiveTerragruntVersionResult{
			EffectiveTerragruntVersion: tg, EffectiveTerraformVersion: tool, Tool: t,
		}
	}

	tofu := create("Tofu", nil, api.StackConfigVendorTerragruntInput{
		Tool: new(api.TerragruntToolOPENTOFU), TerragruntVersion: new("~> 0.93.0"),
		TerraformVersion: new("~> 1.10.0"), UseRunAll: true, UseStateManagement: new(false),
	})
	if tg := read(tofu); tofu.ManagesStateFile || tg.UseStateManagement ||
		tg.Tool != api.TerragruntToolOPENTOFU || !tg.UseRunAll ||
		*tg.TerragruntVersion != "~> 0.93.0" || *tg.TerraformVersion != "~> 1.10.0" ||
		!reflect.DeepEqual(tg.EffectiveVersions,
			versions(new("0.93.3"), new("1.10.7"), api.TerragruntToolOPENTOFU)) {
		t.Errorf("an OpenTofu Terragrunt stack: %+v, managed %t", tg, tofu.ManagesStateFile)
	}
	plain := create("Plain", nil, api.StackConfigVendorTerragruntInput{})
	if tg := read(plain); !plain.ManagesStateFile || !tg.UseStateManagement ||
		tg.Tool != api.TerragruntToolTERRAFORMFOSS || tg.TerragruntVersion != nil ||
		!reflect.DeepEqual(tg.EffectiveVersions,
			versions(new("0.93.3"), new("1.14.0"), api.TerragruntToolTERRAFORMFOSS)) {
		t.Errorf("a Terragrunt stack with no settings: %+v", tg)
	}
	pinned := create("Pinned", new("1.13.4"), api.StackConfigVendorTerragruntInput{
		TerragruntVersion: new("0.92.1"), TerraformVersion: new("~> 1.14.0"),
	})
	if tg := read(pinned); !reflect.DeepEqual(tg.EffectiveVersions,
		versions(new("0.92.1"), new("1.13.4"), api.TerragruntToolTERRAFORMFOSS)) {
		t.Errorf("terraformVersion takes precedence: %+v", tg.EffectiveVersions)
	}
	unmet := create("Unmet", nil, api.StackConfigVendorTerragruntInput{
		Tool: new(api.TerragruntToolOPENTOFU), TerragruntVersion: new("~> 0.50.0"),
		TerraformVersion: new(">= 2.0"),
	})
	if tg := read(unmet); !reflect.DeepEqual(tg.EffectiveVersions,
		versions(nil, nil, api.TerragruntToolOPENTOFU)) {
		t.Errorf("constraints no release meets: %+v", tg.EffectiveVersions)
	}

	// An update keeps the state management the create decided.
	updated, err := s.StackUpdate(admin, api.StackUpdateRequestObject{
		StackId: "tofu", Body: &api.StackInput{
			Name: "Tofu", Repository: "infra", Branch: "main", Space: new("team"), Provider: new(api.VCSProviderGIT),
			VendorConfig: &api.StackConfigVendorInput{Terragrunt: &api.StackConfigVendorTerragruntInput{
				UseStateManagement: new(true),
			}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if v := updated.(api.StackUpdate200JSONResponse).Body; v.ManagesStateFile ||
		read(v).UseStateManagement {
		t.Errorf("the update turned state management on: %+v", read(v))
	}

	// A page reads each vendor and constraint once: five stacks name six,
	// the updated first and the last the same two as the second.
	create("Again", nil, api.StackConfigVendorTerragruntInput{})
	f.catalog.reads = 0
	page, err := s.Stacks(admin, api.StacksRequestObject{})
	if err != nil {
		t.Fatal(err)
	}
	if n := len(page.(api.Stacks200JSONResponse).Body.Items); n != 5 || f.catalog.reads != 6 {
		t.Errorf("a page of %d stacks read the catalogue %d times, want 6", n, f.catalog.reads)
	}
	f.catalog.err = errors.New("catalogue down")
	if _, err := s.Stacks(admin, api.StacksRequestObject{}); !errors.Is(err, f.catalog.err) {
		t.Errorf("a page while the catalogue fails = %v", err)
	}
	if _, err := s.Stack(admin, api.StackRequestObject{StackId: "pinned"}); !errors.Is(err,
		f.catalog.err) {
		t.Errorf("a read while the catalogue fails = %v", err)
	}
}

// TestAccHandlersEffectiveVersion reads the release a stack's next run
// takes when its version is a range, of Terraform in
// effectiveTerraformVersion and of OpenTofu in its vendorConfig, null for
// an exact version, none and a range no listed release meets, and
// OpenTofu's features by the lowest release the version admits.
func TestAccHandlersEffectiveVersion(t *testing.T) {
	f := newFixture(t)
	s := stackshttp.New(f.svc, f.graph, f.authz, f.spaces, f.catalog)
	admin := kernel.WithPrincipal(t.Context(), f.admin)
	n := 0
	create := func(top *string, vendor api.StackConfigVendorInput) api.Stack {
		t.Helper()
		n++
		res, err := s.StackCreate(admin, api.StackCreateRequestObject{Body: &api.StackCreateRequest{Input: api.StackInput{
			Name: fmt.Sprintf("s%d", n), Repository: "infra", Branch: "main", Space: new("team"),
			Provider: new(api.VCSProviderGIT), TerraformVersion: top, VendorConfig: &vendor,
		}}})
		if err != nil {
			t.Fatal(err)
		}
		return res.(api.StackCreate201JSONResponse).Body
	}
	for _, c := range []struct{ top, own, want *string }{
		{top: new("~> 1.13.0"), want: new("1.13.4")},
		{own: new(">= 1.0"), want: new("1.14.0")},
		{top: new("1.13.4"), own: new(">= 1.0")},
		{own: new("= 1.13.4")},
		{own: new(">= 2.0")},
		{},
	} {
		v := create(c.top, api.StackConfigVendorInput{Terraform: &api.StackConfigVendorTerraformInput{Version: c.own}})
		if !reflect.DeepEqual(v.EffectiveTerraformVersion, c.want) {
			t.Errorf("Terraform %+v: %v", c, v.EffectiveTerraformVersion)
		}
	}
	for _, c := range []struct {
		version, want *string
		missing       string
	}{
		{version: new("~> 1.10.0"), want: new("1.10.7"), missing: "CPU_PROFILING 1.11.0,EPHEMERAL_RESOURCES 1.11.0,JSON_INTO 1.12.0"},
		{version: new("1.9.1"), missing: "CONCISE 1.10.0,CPU_PROFILING 1.11.0,EPHEMERAL_RESOURCES 1.11.0,JSON_INTO 1.12.0,OTEL_TRACING 1.10.0"},
		{},
	} {
		v := create(nil, api.StackConfigVendorInput{Opentofu: &api.StackConfigVendorOpenTofuInput{Version: c.version}})
		got, err := v.VendorConfig.AsStackConfigVendorOpenTofu()
		if err != nil {
			t.Fatal(err)
		}
		var missing []string
		for _, f := range got.SupportedFeatures {
			if f.Supported != (f.RequiredVersion == nil) {
				t.Errorf("feature %+v", f)
			}
			if !f.Supported {
				missing = append(missing, string(f.Feature)+" "+*f.RequiredVersion)
			}
		}
		if !reflect.DeepEqual(got.EffectiveVersion, c.want) || len(got.SupportedFeatures) != 7 ||
			strings.Join(missing, ",") != c.missing || v.EffectiveTerraformVersion != nil {
			t.Errorf("OpenTofu %v: effective %v, missing %v", c.version, got.EffectiveVersion, missing)
		}
	}

	down := errors.New("vendors down")
	f.catalog.err = down
	if _, err := s.Stack(admin, api.StackRequestObject{StackId: "s1"}); !errors.Is(err, down) {
		t.Errorf("a view whose catalogue fails = %v", err)
	}
}
