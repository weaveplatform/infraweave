package bootstrap_test

import (
	"io/fs"
	"path"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"

	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

// ec2Description is what EC2 accepts as a security group's or a rule's
// description: fewer than 256 characters from a-zA-Z0-9. _-:/()#,@[]+=&;{}!$*.
// Terraform's validate and plan accept any string, so a description outside
// it fails only at apply, against the account.
// ref: https://docs.aws.amazon.com/AWSEC2/latest/APIReference/API_CreateSecurityGroup.html
var ec2Description = regexp.MustCompile(`^[a-zA-Z0-9. _\-:/()#,@\[\]+=&;{}!$*]{0,255}$`)

// securityGroupTypes are the resources whose description EC2 checks; the
// ingress and egress blocks of the two group types carry their own.
var securityGroupTypes = map[string]bool{
	"aws_security_group":                  true,
	"aws_default_security_group":          true,
	"aws_security_group_rule":             true,
	"aws_vpc_security_group_ingress_rule": true,
	"aws_vpc_security_group_egress_rule":  true,
}

// literalText returns the literal text of a description: its whole value
// when it is constant, and the text around the interpolations of a
// template, whose interpolated values the check cannot know.
func literalText(t *testing.T, expr hclsyntax.Expression) string {
	t.Helper()
	tmpl, ok := expr.(*hclsyntax.TemplateExpr)
	if !ok {
		if len(expr.Variables()) > 0 {
			return ""
		}
		v, diags := expr.Value(nil)
		if diags.HasErrors() || v.Type() != cty.String || !v.IsKnown() || v.IsNull() {
			return ""
		}
		return v.AsString()
	}
	var b strings.Builder
	for _, part := range tmpl.Parts {
		if lit, ok := part.(*hclsyntax.LiteralValueExpr); ok && lit.Val.Type() == cty.String {
			b.WriteString(lit.Val.AsString())
		}
	}
	return b.String()
}

// securityGroupDescriptions returns each security group description in the
// Terraform source src, keyed by where it is.
func securityGroupDescriptions(t *testing.T, name string, src []byte) map[string]string {
	t.Helper()
	file, diags := hclsyntax.ParseConfig(src, name, hcl.InitialPos)
	if diags.HasErrors() {
		t.Fatal(diags)
	}
	found := map[string]string{}
	add := func(body *hclsyntax.Body) {
		if a, ok := body.Attributes["description"]; ok {
			found[a.SrcRange.String()] = literalText(t, a.Expr)
		}
	}
	for _, block := range file.Body.(*hclsyntax.Body).Blocks { //nolint:forcetypeassert // hclsyntax always parses to its own body
		if block.Type != "resource" || len(block.Labels) != 2 || !securityGroupTypes[block.Labels[0]] {
			continue
		}
		add(block.Body)
		for _, nested := range block.Body.Blocks {
			if nested.Type == "ingress" || nested.Type == "egress" {
				add(nested.Body)
			}
		}
	}
	return found
}

func TestUnitSecurityGroupDescriptionCheckFindsWhatEC2Refuses(t *testing.T) {
	src := []byte(`resource "aws_security_group" "a" {
  description = "the tasks' listeners"
  ingress {
    description = "HTTPS – in"
  }
}
resource "aws_vpc_security_group_egress_rule" "b" {
  description = "server ${each.key} listener"
}
resource "aws_s3_bucket" "c" {
  description = "not EC2's"
}
`)
	got := securityGroupDescriptions(t, "fixture.tf", src)
	var refused, accepted []string
	for _, text := range got {
		if ec2Description.MatchString(text) {
			accepted = append(accepted, text)
		} else {
			refused = append(refused, text)
		}
	}
	if len(got) != 3 || len(refused) != 2 || len(accepted) != 1 || accepted[0] != "server  listener" {
		t.Errorf("descriptions %q: refused %q, accepted %q; want the apostrophe and the dash refused and the template's text accepted", got, refused, accepted)
	}
	if ec2Description.MatchString(strings.Repeat("a", 256)) {
		t.Error("a 256-character description is accepted")
	}
}

func TestUnitEveryAWSSecurityGroupDescriptionIsOneEC2Accepts(t *testing.T) {
	checked := 0
	for _, dir := range []string{"test/terraform", "deploy/terraform"} {
		err := repofiles.Walk(t, dir, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if strings.HasPrefix(d.Name(), ".") && p != dir {
					return fs.SkipDir
				}
				return nil
			}
			if path.Ext(p) != ".tf" {
				return nil
			}
			src, err := repofiles.Read(t, p)
			if err != nil {
				return err
			}
			for where, text := range securityGroupDescriptions(t, p, src) {
				checked++
				if !ec2Description.MatchString(text) {
					t.Errorf("%s: description %q has a character EC2 refuses or is 256 characters or longer", where, text)
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if checked == 0 {
		t.Error("no security group description was found under test/terraform or deploy/terraform")
	}
}
