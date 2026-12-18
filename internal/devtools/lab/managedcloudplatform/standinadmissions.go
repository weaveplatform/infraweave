package managedcloudplatform

import (
	"fmt"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"

	gherkin "github.com/cucumber/gherkin/go/v42"
	messages "github.com/cucumber/messages/go/v34"

	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
)

// verdictStep is the step of a credential federation gherkin feature
// scenario that records its admission: the relying party, its cloud and
// the verdict.
var verdictStep = regexp.MustCompile(
	`^the relying party "([^"]+)" of "([a-z]+)" (admitted|refused) (?:the run "\w+"(?: in preparation, naming its integration| while it planned and while it applied)?|` +
		`the attachment of its integration to the server, naming its role)$`,
)

// featureScenario is one gherkin feature scenario of the
// FederationProfile's feature: the combination its tags name and the
// relying party and verdict its verdict step names.
type featureScenario struct {
	combination CombinationRecord
	party       string
	cloud       string
	expect      string
}

// federationScenarios are the gherkin feature scenarios of the feature
// file that name a verdict, each with its combination.
func federationScenarios(file string) ([]featureScenario, error) {
	r, err := os.Open(file) //nolint:gosec // the capability profile's own feature
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errStandIn, err)
	}
	defer func() { _ = r.Close() }()
	doc, err := gherkin.ParseGherkinDocument(r, (&messages.Incrementing{}).NewId)
	if err != nil {
		return nil, fmt.Errorf("%w: %s: %w", errStandIn, file, err)
	}
	var out []featureScenario
	for _, pk := range gherkin.Pickles(*doc, file, (&messages.Incrementing{}).NewId) {
		var s featureScenario
		for _, t := range pk.Tags {
			dimension, value, _ := strings.Cut(strings.TrimPrefix(t.Name, "@"), ":")
			switch dimension {
			case capabilityprofile.DimensionCredentialIssuingPath:
				s.combination.CredentialIssuingPath = value
			case capabilityprofile.DimensionWorkerPoolCloud:
				s.combination.WorkerPoolCloud = value
			case capabilityprofile.DimensionRunDeploysIntoCloud:
				s.combination.RunDeploysIntoCloud = value
			}
		}
		for _, st := range pk.Steps {
			if m := verdictStep.FindStringSubmatch(st.Text); m != nil {
				s.party, s.cloud, s.expect = m[1], m[2], deployment.ExpectGranted
				if m[3] == "refused" {
					s.expect = deployment.ExpectRefused
				}
			}
		}
		if s.party != "" {
			out = append(out, s)
		}
	}
	return out, nil
}

// standInAdmissions are the admissions the gherkin feature scenarios of
// file record when each passes against parties: its relying party's
// verdict, with the value's hash of a granted one, for a run of its own.
func standInAdmissions(file string, parties []deployment.RelyingParty) ([]Admission, error) {
	scenarios, err := federationScenarios(file)
	if err != nil {
		return nil, err
	}
	out := make([]Admission, 0, len(scenarios))
	for i, s := range scenarios {
		j := slices.IndexFunc(parties, func(p deployment.RelyingParty) bool { return p.Name == s.party && p.Cloud == s.cloud })
		if j < 0 {
			return nil, fmt.Errorf("%w: the manifest names no relying party %s of %s", errStandIn, s.party, s.cloud)
		}
		a := Admission{
			CredentialIssuingPath: s.combination.CredentialIssuingPath, WorkerPoolCloud: s.combination.WorkerPoolCloud,
			RunDeploysIntoCloud: s.combination.RunDeploysIntoCloud, RelyingParty: s.party, Expect: s.expect,
			Run: "01JSTANDINRUN" + strconv.Itoa(i),
		}
		if s.expect == deployment.ExpectGranted {
			a.ValueSHA256 = parties[j].Value.SHA256
		}
		out = append(out, a)
	}
	return out, nil
}
