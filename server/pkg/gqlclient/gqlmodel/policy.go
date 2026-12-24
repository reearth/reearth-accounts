package gqlmodel

import "time"

type PolicyVersion struct {
	Type          string    `graphql:"type"`
	Version       string    `graphql:"version"`
	Title         string    `graphql:"title"`
	URL           *string   `graphql:"url"`
	EffectiveDate time.Time `graphql:"effectiveDate"`
	Required      bool      `graphql:"required"`
}

type PolicyAcceptance struct {
	Type       string    `graphql:"type"`
	Version    string    `graphql:"version"`
	AcceptedAt time.Time `graphql:"acceptedAt"`
}

type MePolicies struct {
	PendingPolicies   []PolicyVersion    `graphql:"pendingPolicies"`
	UpcomingPolicies  []PolicyVersion    `graphql:"upcomingPolicies"`
	PolicyAcceptances []PolicyAcceptance `graphql:"policyAcceptances"`
}
