package user

import (
	"time"

	"github.com/reearth/reearth-accounts/server/pkg/gqlclient/gqlmodel"
)

// Policies is the signed-in user's policy state. Every list is empty when
// the accounts server has no policies configured.
type Policies struct {
	Pending     []PolicyVersion
	Upcoming    []PolicyVersion
	Acceptances []PolicyAcceptance
}

// PolicyVersion is one version of a legal policy. Title and URL are already
// in the user's language. URL is empty when the policy has none.
type PolicyVersion struct {
	Type          string
	Version       string
	Title         string
	URL           string
	EffectiveDate time.Time
	Required      bool
}

// PolicyAcceptance is the highest version of a policy type the user accepted.
type PolicyAcceptance struct {
	Type       string
	Version    string
	AcceptedAt time.Time
}

func toPolicies(m gqlmodel.MePolicies) Policies {
	acceptances := make([]PolicyAcceptance, 0, len(m.PolicyAcceptances))
	for _, a := range m.PolicyAcceptances {
		acceptances = append(acceptances, PolicyAcceptance(a))
	}
	return Policies{
		Pending:     toPolicyVersions(m.PendingPolicies),
		Upcoming:    toPolicyVersions(m.UpcomingPolicies),
		Acceptances: acceptances,
	}
}

func toPolicyVersions(vs []gqlmodel.PolicyVersion) []PolicyVersion {
	res := make([]PolicyVersion, 0, len(vs))
	for _, v := range vs {
		pv := PolicyVersion{
			Type:          v.Type,
			Version:       v.Version,
			Title:         v.Title,
			EffectiveDate: v.EffectiveDate,
			Required:      v.Required,
		}
		if v.URL != nil {
			pv.URL = *v.URL
		}
		res = append(res, pv)
	}
	return res
}
