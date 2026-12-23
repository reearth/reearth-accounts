package adapter

import (
	"context"

	"github.com/reearth/reearth-accounts/server/internal/usecase/interfaces"
	"github.com/reearth/reearth-accounts/server/pkg/legal"
	"github.com/reearth/reearth-accounts/server/pkg/user"
	"github.com/reearth/reearth-accounts/server/pkg/workspace"
	"github.com/reearth/reearthx/appx"
)

type ContextKey string

type authInfoKey struct{}

var AuthInfoKey = authInfoKey{}

const (
	contextUser     ContextKey = "user"
	contextOperator ContextKey = "operator"
	contextUsecases ContextKey = "usecases"
	contextConfig   ContextKey = "config"
	contextClient   ContextKey = "client"
)

func AttachClient(ctx context.Context, c legal.Client) context.Context {
	return context.WithValue(ctx, contextClient, c)
}

func Client(ctx context.Context) legal.Client {
	c, _ := ctx.Value(contextClient).(legal.Client)
	return c
}

func AttachUser(ctx context.Context, u *user.User) context.Context {
	return context.WithValue(ctx, contextUser, u)
}

func AttachOperator(ctx context.Context, o *workspace.Operator) context.Context {
	return context.WithValue(ctx, contextOperator, o)
}

func AttachUsecases(ctx context.Context, u *interfaces.Container) context.Context {
	ctx = context.WithValue(ctx, contextUsecases, u)
	return ctx
}

func User(ctx context.Context) *user.User {
	if v := ctx.Value(contextUser); v != nil {
		if u, ok := v.(*user.User); ok {
			return u
		}
	}
	return nil
}

func Operator(ctx context.Context) *workspace.Operator {
	if v := ctx.Value(contextOperator); v != nil {
		if v2, ok := v.(*workspace.Operator); ok {
			return v2
		}
	}
	return nil
}

func GetAuthInfo(ctx context.Context) *appx.AuthInfo {
	if v := ctx.Value(AuthInfoKey); v != nil {
		if v2, ok := v.(appx.AuthInfo); ok {
			return &v2
		}
	}
	return nil
}

// Login is empty for a request without a token.
func Login(ctx context.Context) interfaces.Login {
	ai := GetAuthInfo(ctx)
	if ai == nil {
		return interfaces.Login{}
	}
	return interfaces.Login{
		Email:         ai.Email,
		EmailVerified: ai.EmailVerified,
		Issuer:        ai.Iss,
		Sub:           ai.Sub,
		Token:         ai.Token,
	}
}

func Usecases(ctx context.Context) *interfaces.Container {
	return ctx.Value(contextUsecases).(*interfaces.Container)
}

func AttachConfig(ctx context.Context, config interface{}) context.Context {
	return context.WithValue(ctx, contextConfig, config)
}

func GetConfig(ctx context.Context) interface{} {
	return ctx.Value(contextConfig)
}
