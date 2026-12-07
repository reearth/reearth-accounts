package handlers

import (
	"net/http"

	"github.com/labstack/echo/v4"
	"github.com/reearth/reearth-accounts/server/internal/adapter"
	"github.com/reearth/reearth-accounts/server/internal/adapter/http/httpmodel"
	httpinternal "github.com/reearth/reearth-accounts/server/internal/adapter/http/internal"
	"github.com/reearth/reearth-accounts/server/internal/usecase/interfaces"
	"github.com/samber/lo"
)

type PermissionHandler struct{}

func NewPermissionHandler() *PermissionHandler { return &PermissionHandler{} }

// Check godoc
// @Tags Permission
// @Summary Check a permission for the current user, or for the user a client acts for
// @Security BearerAuth
// @Accept json
// @Produce json
// @Param X-Reearth-Act-As header string false "user:<id>, from a registered client acting for that user; leave out with a user token"
// @Param body body httpmodel.CheckPermissionRequest true "service/resource/action"
// @Success 200 {object} httpmodel.CheckPermissionResponse
// @Failure 401 {object} internal.ErrorResponse
// @Failure 403 {object} internal.ErrorResponse
// @Router /api/permissions/check [post]
func (h *PermissionHandler) Check(c echo.Context) error {
	ctx := c.Request().Context()
	if !adapter.ClientAdmitted(ctx, adapter.UserClients) {
		return httpinternal.ErrClientRouteClosed
	}
	req := &httpmodel.CheckPermissionRequest{}
	if err := httpinternal.BindValidate(c, req); err != nil {
		return err
	}
	u, err := httpinternal.RequireUser(c)
	if err != nil {
		return err
	}
	res, err := httpinternal.Usecases(c).Cerbos.CheckPermission(ctx, u.ID(), interfaces.CheckPermissionParam{
		Service:        req.Service,
		Resource:       req.Resource,
		Action:         req.Action,
		WorkspaceAlias: lo.FromPtr(req.WorkspaceAlias),
	})
	if err != nil {
		return err
	}
	// A nil result means no Cerbos gateway is wired, so there is no decision to report.
	if res == nil {
		return interfaces.ErrOperationDenied
	}
	return c.JSON(http.StatusOK, httpmodel.CheckPermissionResponse{Allowed: res.Allowed})
}
