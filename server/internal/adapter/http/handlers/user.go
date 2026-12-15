package handlers

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/labstack/echo/v4"
	"github.com/reearth/reearth-accounts/server/internal/adapter"
	"github.com/reearth/reearth-accounts/server/internal/adapter/http/httpmodel"
	httpinternal "github.com/reearth/reearth-accounts/server/internal/adapter/http/internal"
	"github.com/reearth/reearth-accounts/server/internal/usecase/interfaces"
	"github.com/reearth/reearth-accounts/server/pkg/applog"
	"github.com/reearth/reearth-accounts/server/pkg/id"
	"github.com/reearth/reearth-accounts/server/pkg/user"
	"github.com/reearth/reearth-accounts/server/pkg/workspace"
	"github.com/reearth/reearthx/appx"
	"github.com/reearth/reearthx/rerror"
	"github.com/samber/lo"
)

type UserHandler struct {
	loginTime adapter.LoginTimeSource
	photos    adapter.PhotoSigner
}

func NewUserHandler(photos adapter.PhotoSigner, loginTime adapter.LoginTimeSource) *UserHandler {
	return &UserHandler{loginTime: loginTime, photos: photos}
}

// Me godoc
// @Tags User
// @Summary Get current user
// @Security BearerAuth
// @Param expand query string false "comma-separated expansions; allowed: my_workspace"
// @Produce json
// @Success 200 {object} httpmodel.MeResponse
// @Failure 400 {object} internal.ErrorResponse
// @Failure 401 {object} internal.ErrorResponse
// @Failure 500 {object} internal.ErrorResponse
// @Router /api/users/me [get]
func (h *UserHandler) Me(c echo.Context) error {
	ctx := c.Request().Context()
	u, err := httpinternal.RequireUser(c)
	if err != nil {
		return err
	}
	res := httpmodel.NewMeResponse(ctx, h.photos, u)
	if requestedExpansions(c).has(ExpandMyWorkspace) {
		w, err := httpinternal.Usecases(c).Workspace.FetchByID(ctx, u.Workspace(), httpinternal.Operator(c))
		if err != nil && !errors.Is(err, rerror.ErrNotFound) {
			return err
		}
		if w != nil {
			ws, err := workspaceResponses(c, h.photos, workspace.List{w}, httpmodel.MemberUsers{}, httpmodel.ViewerOf(u, httpinternal.Operator(c)))
			if err != nil {
				return err
			}
			res.MyWorkspace = ws[0]
		}
	}
	return c.JSON(http.StatusOK, res)
}

// UpdateMe godoc
// @Tags User
// @Summary Update current user
// @Security BearerAuth
// @Accept json
// @Produce json
// @Param body body httpmodel.UpdateMeRequest true "fields to update"
// @Success 200 {object} httpmodel.MeResponse
// @Failure 400 {object} internal.ErrorResponse
// @Failure 401 {object} internal.ErrorResponse
// @Router /api/users/me [patch]
func (h *UserHandler) UpdateMe(c echo.Context) error {
	ctx := c.Request().Context()
	req := &httpmodel.UpdateMeRequest{}
	if err := httpinternal.BindValidate(c, req); err != nil {
		return err
	}
	u, err := httpinternal.Usecases(c).User.UpdateMe(ctx, req.ToInteractorInput(), httpinternal.Operator(c))
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, httpmodel.NewMeResponse(c.Request().Context(), h.photos, u))
}

// DeleteMe godoc
// @Tags User
// @Summary Delete current user
// @Security BearerAuth
// @Produce json
// @Success 204
// @Failure 401 {object} internal.ErrorResponse
// @Router /api/users/me [delete]
func (h *UserHandler) DeleteMe(c echo.Context) error {
	ctx := c.Request().Context()
	u, err := httpinternal.RequireUser(c)
	if err != nil {
		return err
	}
	if err := httpinternal.Usecases(c).User.DeleteMe(ctx, u.ID(), httpinternal.Operator(c)); err != nil {
		return err
	}
	return c.NoContent(http.StatusNoContent)
}

// RemoveMyAuth godoc
// @Tags User
// @Summary Remove an auth provider from the current user
// @Security BearerAuth
// @Param sub path string true "auth provider/sub"
// @Produce json
// @Success 200 {object} httpmodel.MeResponse
// @Router /api/users/me/auths/{sub} [delete]
func (h *UserHandler) RemoveMyAuth(c echo.Context) error {
	ctx := c.Request().Context()
	sub := c.Param("sub")
	u, err := httpinternal.Usecases(c).User.RemoveMyAuth(ctx, sub, httpinternal.Operator(c))
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, httpmodel.NewMeResponse(c.Request().Context(), h.photos, u))
}

// GetMFAStatus godoc
// @Tags User
// @Summary Get the current user's MFA enrollment
// @Security BearerAuth
// @Produce json
// @Success 200 {object} httpmodel.MFAStatusResponse
// @Failure 401 {object} internal.ErrorResponse
// @Router /api/users/me/mfa [get]
func (h *UserHandler) GetMFAStatus(c echo.Context) error {
	ctx := c.Request().Context()
	s, err := httpinternal.Usecases(c).User.GetMFAStatus(ctx, httpinternal.Operator(c))
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, httpmodel.MFAStatusResponse{Enrolled: s.Enrolled})
}

// EnableMFA godoc
// @Tags User
// @Summary Start MFA enrollment for the current user
// @Security BearerAuth
// @Produce json
// @Success 200 {object} httpmodel.MFAEnrollResponse
// @Failure 400 {object} internal.ErrorResponse
// @Failure 401 {object} internal.ErrorResponse
// @Router /api/users/me/mfa [post]
func (h *UserHandler) EnableMFA(c echo.Context) error {
	ctx := c.Request().Context()
	url, err := httpinternal.Usecases(c).User.EnableMFA(ctx, httpinternal.Operator(c))
	if err != nil {
		return err
	}
	c.Response().Header().Set("Cache-Control", "no-store")
	return c.JSON(http.StatusOK, httpmodel.MFAEnrollResponse{EnrollmentURL: url})
}

// DisableMFA godoc
// @Tags User
// @Summary Remove MFA enrollment from the current user
// @Security BearerAuth
// @Produce json
// @Success 204
// @Failure 400 {object} internal.ErrorResponse
// @Failure 401 {object} internal.ErrorResponse
// @Router /api/users/me/mfa [delete]
func (h *UserHandler) DisableMFA(c echo.Context) error {
	ctx := c.Request().Context()
	if err := httpinternal.Usecases(c).User.DisableMFA(ctx, httpinternal.Operator(c)); err != nil {
		return err
	}
	return c.NoContent(http.StatusNoContent)
}

// RegenerateMFARecoveryCode godoc
// @Tags User
// @Summary Replace the current user's MFA recovery code
// @Description Returns 401 with message recent_login_required and a WWW-Authenticate step-up challenge when the login behind the token is older than the configured window.
// @Security BearerAuth
// @Produce json
// @Success 200 {object} httpmodel.MFARecoveryCodeResponse
// @Failure 400 {object} internal.ErrorResponse
// @Failure 401 {object} internal.ErrorResponse
// @Router /api/users/me/mfa/recovery-code [post]
func (h *UserHandler) RegenerateMFARecoveryCode(c echo.Context) error {
	ctx := c.Request().Context()
	code, err := httpinternal.Usecases(c).User.RegenerateMFARecoveryCode(ctx, httpinternal.Operator(c), h.loginTime.Read(ctx))
	if err != nil {
		return err
	}
	c.Response().Header().Set("Cache-Control", "no-store")
	return c.JSON(http.StatusOK, httpmodel.MFARecoveryCodeResponse{RecoveryCode: code})
}

// Deactivate godoc
// @Tags User
// @Summary Soft-delete a user (sets deleted_at; maintainer role required)
// @Security BearerAuth
// @Produce json
// @Param id path string true "user ID"
// @Success 200 {object} httpmodel.UserResponse
// @Failure 403 {object} internal.ErrorResponse
// @Failure 404 {object} internal.ErrorResponse
// @Router /api/users/{id}/deactivate [post]
func (h *UserHandler) Deactivate(c echo.Context) error {
	ctx := c.Request().Context()
	uid, err := id.UserIDFrom(c.Param("id"))
	if err != nil {
		return badRequest("invalid user id")
	}
	u, err := httpinternal.Usecases(c).User.Deactivate(ctx, uid, httpinternal.Operator(c))
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, httpmodel.NewUserResponse(c.Request().Context(), h.photos, u, httpmodel.MaintainerViewer()))
}

// Restore godoc
// @Tags User
// @Summary Restore a soft-deleted user (clears deleted_at; maintainer role required)
// @Security BearerAuth
// @Produce json
// @Param id path string true "user ID"
// @Success 200 {object} httpmodel.UserResponse
// @Failure 403 {object} internal.ErrorResponse
// @Failure 404 {object} internal.ErrorResponse
// @Router /api/users/{id}/restore [post]
func (h *UserHandler) Restore(c echo.Context) error {
	ctx := c.Request().Context()
	uid, err := id.UserIDFrom(c.Param("id"))
	if err != nil {
		return badRequest("invalid user id")
	}
	u, err := httpinternal.Usecases(c).User.Restore(ctx, uid, httpinternal.Operator(c))
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, httpmodel.NewUserResponse(c.Request().Context(), h.photos, u, httpmodel.MaintainerViewer()))
}

// Get godoc
// @Tags User
// @Summary Get a user by ID
// @Security BearerAuth
// @Param id path string true "user ID"
// @Produce json
// @Success 200 {object} httpmodel.UserResponse
// @Failure 404 {object} internal.ErrorResponse
// @Router /api/users/{id} [get]
func (h *UserHandler) Get(c echo.Context) error {
	ctx := c.Request().Context()
	uid, err := id.UserIDFrom(c.Param("id"))
	if err != nil {
		return httpinternal.NewError(http.StatusBadRequest, "invalid user id", nil)
	}
	res, err := httpinternal.Usecases(c).User.FetchByID(ctx, id.UserIDList{uid})
	if err != nil {
		return err
	}
	if len(res) == 0 || res[0] == nil {
		return rerror.ErrNotFound
	}

	userResponses := httpmodel.NewUserResponses(c.Request().Context(), h.photos, res, httpmodel.ViewerOf(httpinternal.User(c), httpinternal.Operator(c)))

	// platform_roles/workspaces expose cross-tenant role and membership info, so
	// only enrich when the caller is requesting their own record.
	if me := httpinternal.User(c); me != nil && me.ID() == uid {
		if err := applyPermittablesToResponses(ctx, c, userResponses, res); err != nil {
			return err
		}
	}

	return c.JSON(http.StatusOK, userResponses[0])
}

// List godoc
// @Tags User
// @Summary List users by IDs (optionally paginated with alias filter)
// @Description Default form returns an array of users. When page, page_size, or alias is supplied, a paginated object is returned instead: {"items": [user...], "pagination": {"page", "page_size", "total"}}.
// @Security BearerAuth
// @Param ids query string false "comma-separated user IDs"
// @Param alias query string false "alias filter (requires pagination)"
// @Param page query int false "page (default 1)"
// @Param page_size query int false "page size (default 50, max 100)"
// @Produce json
// @Success 200 {array} httpmodel.UserResponse "array form; the paginated form returns an object wrapper (see description)"
// @Router /api/users [get]
func (h *UserHandler) List(c echo.Context) error {
	ctx := c.Request().Context()
	uc := httpinternal.Usecases(c).User

	idsParam := c.QueryParam("ids")
	var ids id.UserIDList
	if idsParam != "" {
		parsed, err := httpmodel.ParseUserIDs(strings.Split(idsParam, ","))
		if err != nil {
			return httpinternal.NewError(http.StatusBadRequest, "invalid user id in ids", nil)
		}
		ids = parsed
	}

	// Paginated form when page/page_size/alias supplied.
	if c.QueryParam("page") != "" || c.QueryParam("page_size") != "" || c.QueryParam("alias") != "" {
		var pp httpinternal.PageParams
		if err := c.Bind(&pp); err != nil {
			return err
		}
		page, size := pp.Normalized()
		var alias *string
		if a := c.QueryParam("alias"); a != "" {
			alias = &a
		}
		res, err := uc.FetchByIDsWithPagination(ctx, ids, alias, interfaces.FetchByIDsWithPaginationParam{Page: int64(page), Size: int64(size)})
		if err != nil {
			return err
		}
		return c.JSON(http.StatusOK, httpinternal.NewPageResult(httpmodel.NewUserResponses(c.Request().Context(), h.photos, res.Users, httpmodel.ViewerOf(httpinternal.User(c), httpinternal.Operator(c))), page, size, res.TotalCount))
	}

	res, err := uc.FetchByID(ctx, ids)
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, httpmodel.NewUserResponses(c.Request().Context(), h.photos, res, httpmodel.ViewerOf(httpinternal.User(c), httpinternal.Operator(c))))
}

// ListAll godoc
// @Tags User
// @Summary List all users across all tenants (platform owner or maintainer role required)
// @Security BearerAuth
// @Param keyword query string false "keyword filter (matches name, alias, or email)"
// @Param status query string false "active (default), deleted, or all"
// @Param page query int false "page (default 1)"
// @Param page_size query int false "page size (default 50, max 100)"
// @Produce json
// @Success 200 {object} httpinternal.PageResult[httpmodel.UserResponse]
// @Failure 400 {object} internal.ErrorResponse
// @Failure 403 {object} internal.ErrorResponse
// @Router /api/users/all [get]
func (h *UserHandler) ListAll(c echo.Context) error {
	ctx := c.Request().Context()
	uc := httpinternal.Usecases(c).User

	var kw *string
	if k := c.QueryParam("keyword"); k != "" {
		kw = &k
	}

	status := user.StatusActive
	if s := c.QueryParam("status"); s != "" {
		switch user.StatusFilter(s) {
		case user.StatusActive, user.StatusDeleted, user.StatusAll:
			status = user.StatusFilter(s)
		default:
			return httpinternal.NewError(http.StatusBadRequest, "status must be one of: active, deleted, all", nil)
		}
	}

	var pp httpinternal.PageParams
	if err := c.Bind(&pp); err != nil {
		return err
	}
	page, size := pp.Normalized()

	res, err := uc.FindAll(ctx, interfaces.FindAllUsersParam{Keyword: kw, Status: status, Page: int64(page), Size: int64(size), Operator: httpinternal.Operator(c)})
	if err != nil {
		return err
	}

	userResponses := httpmodel.NewUserResponses(c.Request().Context(), h.photos, res.Users, httpmodel.MaintainerViewer())
	if err := applyPermittablesToResponses(ctx, c, userResponses, res.Users); err != nil {
		return err
	}

	return c.JSON(http.StatusOK, httpinternal.NewPageResult(userResponses, page, size, res.TotalCount))
}

// applyPermittablesToResponses enriches user responses with platform_roles/workspaces,
// batch-fetching Permittable records (and resolving role/workspace names) for however
// many users are passed in. Shared by ListAll (many users) and Get (a single user) so
// both expose the same fields.
func applyPermittablesToResponses(ctx context.Context, c echo.Context, userResponses []*httpmodel.UserResponse, users user.List) error {
	if len(users) == 0 {
		return nil
	}

	userIDs := make(user.IDList, 0, len(users))
	for _, u := range users {
		userIDs = append(userIDs, u.ID())
	}
	perms, err := httpinternal.Usecases(c).Permittable.FindByUserIDs(ctx, userIDs)
	if err != nil && !errors.Is(err, rerror.ErrNotFound) {
		return err
	}

	// Build role name map (ULID → name) for resolving platform roles and workspace roles.
	roleNames := map[string]string{}
	if uc := httpinternal.Usecases(c); uc.Role != nil {
		roles, roleErr := uc.Role.FindAll(ctx)
		if roleErr != nil {
			applog.Error(ctx, "failed to fetch roles for name resolution, falling back to raw IDs", applog.Err(roleErr))
		}
		for _, r := range roles {
			roleNames[r.ID().String()] = r.Name()
		}
	}

	// Build workspace info map (ULID → {Name, Alias}) for all workspaces referenced
	// in the permittable workspace roles.
	wsInfo := map[string]httpmodel.WorkspaceInfo{}
	wsIDSet := map[string]bool{}
	for _, p := range perms {
		for _, wr := range p.WorkspaceRoles() {
			wsIDSet[wr.ID().String()] = true
		}
	}
	if len(wsIDSet) > 0 {
		wsIDs := make(workspace.IDList, 0, len(wsIDSet))
		for sid := range wsIDSet {
			wid, err := id.WorkspaceIDFrom(sid)
			if err == nil {
				wsIDs = append(wsIDs, wid)
			}
		}
		if wsList, err := httpinternal.Usecases(c).Workspace.Fetch(ctx, wsIDs, nil); err == nil {
			for _, ws := range wsList {
				wsInfo[ws.ID().String()] = httpmodel.WorkspaceInfo{
					Name:  ws.Name(),
					Alias: ws.Alias(),
				}
			}
		}
	}

	httpmodel.ApplyPermittables(userResponses, perms, roleNames, wsInfo)
	return nil
}

// Search godoc
// @Tags User
// @Summary Search users by keyword
// @Security BearerAuth
// @Param keyword query string true "search keyword"
// @Produce json
// @Success 200 {array} httpmodel.UserResponse
// @Router /api/users/search [get]
func (h *UserHandler) Search(c echo.Context) error {
	ctx := c.Request().Context()
	keyword := c.QueryParam("keyword")
	if keyword == "" {
		return httpinternal.NewError(http.StatusBadRequest, "keyword is required", nil)
	}
	res, err := httpinternal.Usecases(c).User.SearchUser(ctx, keyword)
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, httpmodel.NewUserResponses(c.Request().Context(), h.photos, res, httpmodel.ViewerOf(httpinternal.User(c), httpinternal.Operator(c))))
}

// FindByAlias godoc
// @Tags User
// @Summary Find a user by alias
// @Security BearerAuth
// @Param alias query string true "alias"
// @Produce json
// @Success 200 {object} httpmodel.UserResponse
// @Failure 404 {object} internal.ErrorResponse
// @Router /api/users/by-alias [get]
func (h *UserHandler) FindByAlias(c echo.Context) error {
	ctx := c.Request().Context()
	alias := c.QueryParam("alias")
	if alias == "" {
		return httpinternal.NewError(http.StatusBadRequest, "alias is required", nil)
	}
	res, err := httpinternal.Usecases(c).User.FetchByAlias(ctx, alias)
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, httpmodel.NewUserResponse(c.Request().Context(), h.photos, res, httpmodel.ViewerOf(httpinternal.User(c), httpinternal.Operator(c))))
}

// FindBySubs godoc
// @Tags User
// @Summary Find users by login subs
// @Description Returns one entry per requested sub that a user holds, deleted users included. Unknown subs are left out.
// @Security BearerAuth
// @Param subs query string true "comma-separated login subs (at most 100)"
// @Produce json
// @Success 200 {array} httpmodel.UserBySubResponse
// @Failure 400 {object} internal.ErrorResponse
// @Router /api/users/by-sub [get]
func (h *UserHandler) FindBySubs(c echo.Context) error {
	ctx := c.Request().Context()
	subs := lo.Uniq(lo.Compact(lo.Map(strings.Split(c.QueryParam("subs"), ","), func(s string, _ int) string { return strings.TrimSpace(s) })))
	if len(subs) == 0 {
		return httpinternal.NewError(http.StatusBadRequest, "subs is required", nil)
	}
	res, err := httpinternal.Usecases(c).User.FetchBySubs(ctx, subs)
	if err != nil {
		return err
	}
	users := httpmodel.NewUserResponses(ctx, h.photos, res, httpmodel.ViewerOf(httpinternal.User(c), httpinternal.Operator(c)))
	bySub := map[string]*httpmodel.UserResponse{}
	for i, u := range res {
		for _, a := range u.Auths() {
			bySub[a.Sub] = users[i]
		}
	}
	out := make([]httpmodel.UserBySubResponse, 0, len(subs))
	for _, s := range subs {
		if u, ok := bySub[s]; ok {
			out = append(out, httpmodel.UserBySubResponse{Sub: s, User: u})
		}
	}
	return c.JSON(http.StatusOK, out)
}

// FindByNameOrEmail godoc
// @Tags User
// @Summary Find a user by name or email
// @Security BearerAuth
// @Param q query string true "name or email"
// @Produce json
// @Success 200 {object} httpmodel.SimpleUserResponse
// @Failure 404 {object} internal.ErrorResponse
// @Router /api/users/by-name-or-email [get]
func (h *UserHandler) FindByNameOrEmail(c echo.Context) error {
	ctx := c.Request().Context()
	q := c.QueryParam("q")
	if q == "" {
		return httpinternal.NewError(http.StatusBadRequest, "q is required", nil)
	}
	res, err := httpinternal.Usecases(c).User.FetchByNameOrEmail(ctx, q)
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, httpmodel.NewSimpleUserResponse(res, httpmodel.ViewerOf(httpinternal.User(c), httpinternal.Operator(c))))
}

// FindByNameOrAlias godoc
// @Tags User
// @Summary Find users by name or alias
// @Security BearerAuth
// @Param q query string true "name or alias"
// @Produce json
// @Success 200 {array} httpmodel.UserResponse
// @Router /api/users/by-name-or-alias [get]
func (h *UserHandler) FindByNameOrAlias(c echo.Context) error {
	ctx := c.Request().Context()
	q := c.QueryParam("q")
	if q == "" {
		return httpinternal.NewError(http.StatusBadRequest, "q is required", nil)
	}
	res, err := httpinternal.Usecases(c).User.FetchByNameOrAlias(ctx, q)
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, httpmodel.NewUserResponses(c.Request().Context(), h.photos, res, httpmodel.ViewerOf(httpinternal.User(c), httpinternal.Operator(c))))
}

// Signup godoc
// @Tags User
// @Summary Sign up a new user
// @Accept json
// @Produce json
// @Description `policies` lists the policy versions the user accepts. Each must be the current or upcoming version of its type, and a non-empty list needs REEARTH_ACCOUNTS_POLICY_WEBHOOK_SECRET.
// @Param body body httpmodel.SignupRequest true "signup fields"
// @Success 200 {object} httpmodel.UserResponse
// @Failure 400 {object} internal.ErrorResponse "invalid fields, or a policy that cannot be accepted"
// @Failure 409 {object} internal.ErrorResponse
// @Router /api/users/signup [post]
func (h *UserHandler) Signup(c echo.Context) error {
	ctx := c.Request().Context()
	req := &httpmodel.SignupRequest{}
	if err := httpinternal.BindValidate(c, req); err != nil {
		return err
	}
	uid, err := parseUserIDRef(req.ID)
	if err != nil {
		return httpinternal.NewError(http.StatusBadRequest, "invalid id", nil)
	}
	wid, err := parseWorkspaceIDRef(req.WorkspaceID)
	if err != nil {
		return httpinternal.NewError(http.StatusBadRequest, "invalid workspace_id", nil)
	}
	param := interfaces.SignupParam{
		Email:       req.Email,
		Name:        req.Name,
		Password:    req.Password,
		Secret:      req.Secret,
		Lang:        httpmodel.ParseLang(req.Lang),
		Theme:       httpmodel.ParseTheme(req.Theme),
		UserID:      uid,
		WorkspaceID: wid,
		MockAuth:    lo.FromPtr(req.MockAuth),
		Policies:    httpmodel.PolicyRefInputs(req.Policies),
		Client:      adapter.Client(ctx),
	}
	u, err := httpinternal.Usecases(c).User.Signup(ctx, param)
	if err != nil {
		return policyError(err)
	}
	return c.JSON(http.StatusOK, httpmodel.NewUserResponse(c.Request().Context(), h.photos, u, httpmodel.UnrestrictedViewer()))
}

// SignupOIDC godoc
// @Tags User
// @Summary Sign up via OIDC
// @Accept json
// @Produce json
// @Description `policies` lists the policy versions the user accepts. Each must be the current or upcoming version of its type, and a non-empty list needs REEARTH_ACCOUNTS_POLICY_WEBHOOK_SECRET.
// @Param body body httpmodel.SignupOIDCRequest true "OIDC signup fields"
// @Success 200 {object} httpmodel.UserResponse
// @Failure 400 {object} internal.ErrorResponse "invalid fields, or a policy that cannot be accepted"
// @Router /api/users/signup-oidc [post]
func (h *UserHandler) SignupOIDC(c echo.Context) error {
	ctx := c.Request().Context()
	req := &httpmodel.SignupOIDCRequest{}
	if err := httpinternal.BindValidate(c, req); err != nil {
		return err
	}
	ai := adapterAuthInfo(c)
	accessToken, iss := "", ""
	if ai != nil {
		accessToken, iss = ai.Token, ai.Iss
	}
	uid, err := parseUserIDRef(req.ID)
	if err != nil {
		return httpinternal.NewError(http.StatusBadRequest, "invalid id", nil)
	}
	wid, err := parseWorkspaceIDRef(req.WorkspaceID)
	if err != nil {
		return httpinternal.NewError(http.StatusBadRequest, "invalid workspace_id", nil)
	}
	param := interfaces.SignupOIDCParam{
		Sub:         lo.FromPtr(req.Sub),
		AccessToken: accessToken,
		Issuer:      iss,
		Email:       lo.FromPtr(req.Email),
		Name:        lo.FromPtr(req.Name),
		Policies:    httpmodel.PolicyRefInputs(req.Policies),
		Client:      adapter.Client(ctx),
		Secret:      req.Secret,
		User: interfaces.SignupUserParam{
			Lang:        httpmodel.ParseLang(req.Lang),
			UserID:      uid,
			WorkspaceID: wid,
		},
	}
	u, err := httpinternal.Usecases(c).User.SignupOIDC(ctx, param)
	if err != nil {
		return policyError(err)
	}
	return c.JSON(http.StatusOK, httpmodel.NewUserResponse(c.Request().Context(), h.photos, u, httpmodel.UnrestrictedViewer()))
}

// SyncSSOUser godoc
// @Tags User
// @Summary Sync (provision) a SAML SSO user into accounts
// @Description Send either the sync-SSO API key or a user token as Authorization: Bearer.
// @Security BearerAuth
// @Accept json
// @Produce json
// @Param body body httpmodel.SyncSSOUserRequest true "SSO user fields"
// @Success 200 {object} httpmodel.UserResponse
// @Failure 400 {object} internal.ErrorResponse
// @Failure 409 {object} internal.ErrorResponse
// @Router /api/users/sync-sso [post]
func (h *UserHandler) SyncSSOUser(c echo.Context) error {
	ctx := c.Request().Context()
	req := &httpmodel.SyncSSOUserRequest{}
	if err := httpinternal.BindValidate(c, req); err != nil {
		return err
	}
	uid, err := parseUserIDRef(req.ID)
	if err != nil {
		return httpinternal.NewError(http.StatusBadRequest, "invalid id", nil)
	}
	wid, err := parseWorkspaceIDRef(req.WorkspaceID)
	if err != nil {
		return httpinternal.NewError(http.StatusBadRequest, "invalid workspace_id", nil)
	}
	param := interfaces.SyncSSOUserParam{
		Email:       req.Email,
		Lang:        httpmodel.ParseLang(req.Lang),
		Name:        httpmodel.SanitizeUsername(req.Name), // Generates "user-<ULID>" to trigger intake-form; unique per user to avoid workspace alias conflicts.
		Sub:         req.Sub,
		Theme:       httpmodel.ParseTheme(req.Theme),
		UserID:      uid,
		WorkspaceID: wid,
	}
	u, err := httpinternal.Usecases(c).User.SyncSSOUser(ctx, param)
	if err != nil {
		return err
	}
	// A signed-in user also passes this route's gate and may name another
	// user's sub, which returns that existing user.
	viewer := httpmodel.UnrestrictedViewer()
	if caller := httpinternal.User(c); caller != nil {
		viewer = httpmodel.ViewerOf(caller, httpinternal.Operator(c))
	}
	return c.JSON(http.StatusOK, httpmodel.NewUserResponse(c.Request().Context(), h.photos, u, viewer))
}

// CreateVerification godoc
// @Tags User
// @Summary Create an email verification
// @Accept json
// @Produce json
// @Param body body httpmodel.CreateVerificationRequest true "email"
// @Success 200 {object} httpmodel.MessageResponse
// @Router /api/users/verifications [post]
func (h *UserHandler) CreateVerification(c echo.Context) error {
	ctx := c.Request().Context()
	req := &httpmodel.CreateVerificationRequest{}
	if err := httpinternal.BindValidate(c, req); err != nil {
		return err
	}
	if err := httpinternal.Usecases(c).User.CreateVerification(ctx, req.Email); err != nil {
		return err
	}
	return c.JSON(http.StatusOK, httpmodel.MessageResponse{Success: true})
}

// VerifyUser godoc
// @Tags User
// @Summary Verify a user with a code
// @Accept json
// @Produce json
// @Param body body httpmodel.VerifyUserRequest true "code"
// @Success 200 {object} httpmodel.UserResponse
// @Router /api/users/verify [post]
func (h *UserHandler) VerifyUser(c echo.Context) error {
	ctx := c.Request().Context()
	req := &httpmodel.VerifyUserRequest{}
	if err := httpinternal.BindValidate(c, req); err != nil {
		return err
	}
	u, err := httpinternal.Usecases(c).User.VerifyUser(ctx, req.Code)
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, httpmodel.NewUserResponse(c.Request().Context(), h.photos, u, httpmodel.UnrestrictedViewer()))
}

// StartPasswordReset godoc
// @Tags User
// @Summary Start a password reset
// @Accept json
// @Produce json
// @Param body body httpmodel.StartPasswordResetRequest true "email"
// @Success 200 {object} httpmodel.MessageResponse
// @Router /api/users/password-reset/start [post]
func (h *UserHandler) StartPasswordReset(c echo.Context) error {
	ctx := c.Request().Context()
	req := &httpmodel.StartPasswordResetRequest{}
	if err := httpinternal.BindValidate(c, req); err != nil {
		return err
	}
	if err := httpinternal.Usecases(c).User.StartPasswordReset(ctx, req.Email); err != nil {
		return err
	}
	return c.JSON(http.StatusOK, httpmodel.MessageResponse{Success: true})
}

// PasswordReset godoc
// @Tags User
// @Summary Complete a password reset
// @Accept json
// @Produce json
// @Param body body httpmodel.PasswordResetRequest true "password and token"
// @Success 200 {object} httpmodel.MessageResponse
// @Router /api/users/password-reset [post]
func (h *UserHandler) PasswordReset(c echo.Context) error {
	ctx := c.Request().Context()
	req := &httpmodel.PasswordResetRequest{}
	if err := httpinternal.BindValidate(c, req); err != nil {
		return err
	}
	if err := httpinternal.Usecases(c).User.PasswordReset(ctx, req.Password, req.Token); err != nil {
		return err
	}
	return c.JSON(http.StatusOK, httpmodel.MessageResponse{Success: true})
}

// FindOrCreate godoc
// @Tags User
// @Summary Find or create a user (M2M or JWT)
// @Accept json
// @Produce json
// @Param body body httpmodel.FindOrCreateRequest true "sub, iss, token"
// @Success 204 "No Content (stub mirroring the GraphQL findOrCreate resolver)"
// @Failure 400 {object} internal.ErrorResponse
// @Router /api/users/find-or-create [post]
func (h *UserHandler) FindOrCreate(c echo.Context) error {
	// The GraphQL findOrCreate resolver is currently a stub (returns nil), and the
	// User.FindOrCreate interactor — although implemented on the concrete interactor —
	// is NOT exposed on the interfaces.User interface that the container holds, so it
	// cannot be invoked here without modifying that shared interface (out of scope for
	// an additive REST layer). Mirror the GraphQL stub: validate the body then return
	// 204 until the interactor method is promoted to the interface.
	req := &httpmodel.FindOrCreateRequest{}
	if err := httpinternal.BindValidate(c, req); err != nil {
		return err
	}
	return c.NoContent(http.StatusNoContent)
}

// UpdateUserBySub godoc
// @Tags User
// @Summary Update a user's fields by Firebase sub (maintainer role required)
// @Security BearerAuth
// @Accept json
// @Produce json
// @Param sub path string true "Firebase auth sub"
// @Param body body httpmodel.UpdateUserBySubRequest true "fields to update"
// @Success 204 "No Content"
// @Failure 400 {object} internal.ErrorResponse
// @Failure 403 {object} internal.ErrorResponse
// @Failure 404 {object} internal.ErrorResponse
// @Router /api/users/by-sub/{sub} [patch]
func (h *UserHandler) UpdateUserBySub(c echo.Context) error {
	sub := c.Param("sub")
	if sub == "" {
		return badRequest("sub is required")
	}
	req := &httpmodel.UpdateUserBySubRequest{}
	if err := httpinternal.BindValidate(c, req); err != nil {
		return err
	}
	if err := httpinternal.Usecases(c).User.UpdateUserBySub(c.Request().Context(), sub, req.Name, httpinternal.Operator(c)); err != nil {
		return err
	}
	return c.NoContent(http.StatusNoContent)
}

// SetPlatformRolesBySub godoc
// @Tags User
// @Summary Replace a user's global platform roles (maintainer role required)
// @Security BearerAuth
// @Accept json
// @Produce json
// @Param sub path string true "Firebase auth sub"
// @Param body body httpmodel.SetPlatformRolesBySubRequest true "role names"
// @Success 204 "No Content"
// @Failure 400 {object} internal.ErrorResponse
// @Failure 403 {object} internal.ErrorResponse
// @Failure 404 {object} internal.ErrorResponse
// @Router /api/users/by-sub/{sub}/platform-roles [put]
func (h *UserHandler) SetPlatformRolesBySub(c echo.Context) error {
	sub := c.Param("sub")
	if sub == "" {
		return badRequest("sub is required")
	}
	req := &httpmodel.SetPlatformRolesBySubRequest{}
	if err := httpinternal.BindValidate(c, req); err != nil {
		return err
	}
	if err := httpinternal.Usecases(c).User.SetPlatformRolesBySub(c.Request().Context(), sub, req.RoleNames, httpinternal.Operator(c)); err != nil {
		return err
	}
	return c.NoContent(http.StatusNoContent)
}

// parseUserIDRef parses an optional user ID reference: (nil, nil) when omitted/empty,
// (id, nil) when valid, and (nil, err) when a value is provided but malformed so the
// caller can return 400 rather than silently ignoring bad input.
func parseUserIDRef(s *string) (*id.UserID, error) {
	if s == nil || *s == "" {
		return nil, nil
	}
	uid, err := id.UserIDFrom(*s)
	if err != nil {
		return nil, err
	}
	return &uid, nil
}

// parseWorkspaceIDRef parses an optional workspace ID reference; see parseUserIDRef.
func parseWorkspaceIDRef(s *string) (*id.WorkspaceID, error) {
	if s == nil || *s == "" {
		return nil, nil
	}
	wid, err := id.WorkspaceIDFrom(*s)
	if err != nil {
		return nil, err
	}
	return &wid, nil
}

func adapterAuthInfo(c echo.Context) *appx.AuthInfo {
	return adapter.GetAuthInfo(c.Request().Context())
}
