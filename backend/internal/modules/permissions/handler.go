package permissions

import (
	"net/http"

	"boilerplate/internal/platform/httpx"
)

type Handler struct{ svc *Service }

func NewHandler(svc *Service) *Handler { return &Handler{svc: svc} }

func (h *Handler) listPermissions(w http.ResponseWriter, r *http.Request) error {
	perms, err := h.svc.ListPermissions(r.Context())
	if err != nil {
		return err
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"items": perms})
	return nil
}

func (h *Handler) listRoles(w http.ResponseWriter, r *http.Request) error {
	roles, err := h.svc.ListRoles(r.Context())
	if err != nil {
		return err
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"items": roles})
	return nil
}

func (h *Handler) createRole(w http.ResponseWriter, r *http.Request) error {
	var req RoleRequest
	if err := httpx.Decode(r, &req); err != nil {
		return err
	}
	role, err := h.svc.CreateRole(r.Context(), req)
	if err != nil {
		return err
	}
	httpx.JSON(w, http.StatusCreated, role)
	return nil
}

func (h *Handler) updateRole(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.UUIDParam(r, "id")
	if err != nil {
		return err
	}
	var req RoleRequest
	if err := httpx.Decode(r, &req); err != nil {
		return err
	}
	role, err := h.svc.UpdateRole(r.Context(), id, req)
	if err != nil {
		return err
	}
	httpx.JSON(w, http.StatusOK, role)
	return nil
}

func (h *Handler) deleteRole(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.UUIDParam(r, "id")
	if err != nil {
		return err
	}
	if err := h.svc.DeleteRole(r.Context(), id); err != nil {
		return err
	}
	httpx.NoContent(w)
	return nil
}

func (h *Handler) setRolePermissions(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.UUIDParam(r, "id")
	if err != nil {
		return err
	}
	var req SetPermissionsRequest
	if err := httpx.Decode(r, &req); err != nil {
		return err
	}
	role, err := h.svc.SetRolePermissions(r.Context(), id, req.Permissions)
	if err != nil {
		return err
	}
	httpx.JSON(w, http.StatusOK, role)
	return nil
}

func (h *Handler) userRoles(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.UUIDParam(r, "id")
	if err != nil {
		return err
	}
	roles, err := h.svc.UserRoles(r.Context(), id)
	if err != nil {
		return err
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"items": roles})
	return nil
}

func (h *Handler) setUserRoles(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.UUIDParam(r, "id")
	if err != nil {
		return err
	}
	var req SetUserRolesRequest
	if err := httpx.Decode(r, &req); err != nil {
		return err
	}
	roles, err := h.svc.SetUserRoles(r.Context(), id, req.RoleIDs)
	if err != nil {
		return err
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"items": roles})
	return nil
}

func (h *Handler) mine(w http.ResponseWriter, r *http.Request) error {
	p, err := httpx.Principal(r)
	if err != nil {
		return err
	}
	resp, err := h.svc.Mine(r.Context(), p.UserID)
	if err != nil {
		return err
	}
	httpx.JSON(w, http.StatusOK, resp)
	return nil
}
