package adapter

import (
	"testing"

	"github.com/reearth/reearth-accounts/server/pkg/workspace"
	"github.com/stretchr/testify/assert"
)

func TestCanSeeIntegrationMembers(t *testing.T) {
	wid := workspace.NewID()
	readable := &workspace.Operator{ReadableWorkspaces: workspace.IDList{wid}}
	other := &workspace.Operator{ReadableWorkspaces: workspace.IDList{workspace.NewID()}}
	client := &workspace.Client{ID: "svc", Name: "svc"}

	for _, tc := range []struct {
		name string
		call *ClientCall
		op   *workspace.Operator
		want bool
	}{
		{name: "anonymous", want: false},
		{name: "operator that reads the workspace", op: readable, want: true},
		{name: "operator that does not read the workspace", op: other, want: false},
		{name: "registered client with no subject", call: &ClientCall{Client: client}, want: true},
		{
			name: "client acting for an integration that does not read the workspace",
			call: &ClientCall{Client: client, Subject: workspace.IntegrationSubject(workspace.NewIntegrationID()), Operator: other},
			want: false,
		},
		{
			name: "client acting for an integration that reads the workspace",
			call: &ClientCall{Client: client, Subject: workspace.IntegrationSubject(workspace.NewIntegrationID()), Operator: readable},
			want: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			if tc.op != nil {
				ctx = AttachOperator(ctx, tc.op)
			}
			if tc.call != nil {
				ctx = tc.call.Attach(ctx)
			}
			assert.Equal(t, tc.want, CanSeeIntegrationMembers(ctx, wid))
		})
	}
}
