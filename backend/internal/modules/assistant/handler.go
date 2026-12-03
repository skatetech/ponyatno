package assistant

import (
	"crypto/hmac"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"boilerplate/internal/platform/httpx"
	"boilerplate/internal/shared/apperr"
)

type Handler struct{ svc *Service }

func NewHandler(svc *Service) *Handler { return &Handler{svc: svc} }

func (h *Handler) listItems(w http.ResponseWriter, r *http.Request) error {
	p, err := httpx.Principal(r)
	if err != nil {
		return err
	}
	list := chi.URLParam(r, "list")
	items, err := h.svc.ListItems(r.Context(), p, list, r.URL.Query().Get("include_done") == "true")
	if err != nil {
		return err
	}
	if items == nil {
		items = []ListItem{}
	}
	httpx.JSON(w, http.StatusOK, items)
	return nil
}

func (h *Handler) createItem(w http.ResponseWriter, r *http.Request) error {
	p, err := httpx.Principal(r)
	if err != nil {
		return err
	}
	var req CreateItemRequest
	if err := httpx.Decode(r, &req); err != nil {
		return err
	}
	if errs := req.Validate(); len(errs) > 0 {
		return apperr.Validation(errs)
	}
	it, err := h.svc.CreateItem(r.Context(), p, req)
	if err != nil {
		return err
	}
	httpx.JSON(w, http.StatusCreated, it)
	return nil
}

func (h *Handler) updateItem(w http.ResponseWriter, r *http.Request) error {
	p, err := httpx.Principal(r)
	if err != nil {
		return err
	}
	id, err := httpx.UUIDParam(r, "id")
	if err != nil {
		return err
	}
	var req UpdateItemRequest
	if err := httpx.Decode(r, &req); err != nil {
		return err
	}
	if errs := req.Validate(); len(errs) > 0 {
		return apperr.Validation(errs)
	}
	it, err := h.svc.UpdateItem(r.Context(), p, id, req)
	if err != nil {
		return err
	}
	httpx.JSON(w, http.StatusOK, it)
	return nil
}

func (h *Handler) deleteItem(w http.ResponseWriter, r *http.Request) error {
	p, err := httpx.Principal(r)
	if err != nil {
		return err
	}
	id, err := httpx.UUIDParam(r, "id")
	if err != nil {
		return err
	}
	if err := h.svc.DeleteItem(r.Context(), p, id); err != nil {
		return err
	}
	httpx.NoContent(w)
	return nil
}

func (h *Handler) link(w http.ResponseWriter, r *http.Request) error {
	p, err := httpx.Principal(r)
	if err != nil {
		return err
	}
	var req LinkRequest
	if err := httpx.Decode(r, &req); err != nil {
		return err
	}
	if errs := req.Validate(); len(errs) > 0 {
		return apperr.Validation(errs)
	}
	if _, err := h.svc.LinkByCode(r.Context(), req.Code, p.UserID); err != nil {
		return err
	}
	httpx.JSON(w, http.StatusOK, h.svc.Status(r.Context(), p))
	return nil
}

func (h *Handler) status(w http.ResponseWriter, r *http.Request) error {
	p, err := httpx.Principal(r)
	if err != nil {
		return err
	}
	httpx.JSON(w, http.StatusOK, h.svc.Status(r.Context(), p))
	return nil
}

func (h *Handler) googleAuthURL(w http.ResponseWriter, r *http.Request) error {
	p, err := httpx.Principal(r)
	if err != nil {
		return err
	}
	prefix := ""
	if r.URL.Query().Get("client") == "mini-app" {
		if h.svc.botUsername == "" {
			return apperr.Unavailable("telegram_not_configured", "TELEGRAM_BOT_USERNAME не задан")
		}
		prefix = "mini-"
	}
	url, err := h.svc.googleAuthURL(r.Context(), p, prefix)
	if err != nil {
		return err
	}
	httpx.JSON(w, http.StatusOK, map[string]string{"url": url})
	return nil
}

func (h *Handler) telegramGoogleStart(w http.ResponseWriter, r *http.Request) error {
	p, err := httpx.Principal(r)
	if err != nil {
		return err
	}
	state := r.URL.Query().Get("state")
	cookieName := telegramGoogleCookie(state)
	if cookieName == "" {
		return apperr.BadRequest("Недействительная ссылка подключения Google")
	}
	if h.svc.google == nil || !h.svc.google.Enabled() || h.svc.tokenKey == "" {
		return apperr.Unavailable("google_not_configured", "Интеграция Google не настроена")
	}
	if err := h.svc.repo.PendingOAuthState(r.Context(), state, p.UserID); err != nil {
		return err
	}
	http.SetCookie(w, &http.Cookie{
		Name: cookieName, Value: h.svc.telegramGoogleBrowserKey(state),
		Path: "/api/v1/assistant/google/callback", HttpOnly: true,
		Secure:   strings.HasPrefix(h.svc.google.cfg.RedirectURL, "https://"),
		SameSite: http.SameSiteLaxMode, MaxAge: 600,
	})
	w.Header().Set("Cache-Control", "no-store")
	httpx.JSON(w, http.StatusOK, map[string]string{"url": h.svc.google.AuthURL(state)})
	return nil
}

func telegramGoogleCookie(state string) string {
	id, err := uuid.Parse(strings.TrimPrefix(state, "tg-"))
	if !strings.HasPrefix(state, "tg-") || err != nil {
		return ""
	}
	return "assistant_google_" + id.String()
}

// googleCallback is public (no bearer token): Google redirects here with code+state.
func (h *Handler) googleCallback(w http.ResponseWriter, r *http.Request) error {
	q := r.URL.Query()
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	if strings.HasPrefix(q.Get("state"), "tg-") {
		name := telegramGoogleCookie(q.Get("state"))
		cookie, err := r.Cookie(name)
		if name == "" || err != nil || h.svc.tokenKey == "" ||
			!hmac.Equal([]byte(cookie.Value), []byte(h.svc.telegramGoogleBrowserKey(q.Get("state")))) {
			http.Error(w, "Не удалось подключить Google. Откройте /app в Telegram и повторите подключение.", http.StatusBadRequest)
			return nil
		}
	}
	id, err := h.svc.GoogleCallback(r.Context(), q.Get("code"), q.Get("state"))
	if err != nil {
		http.Error(w, "Не удалось подключить Google. Откройте /app в Telegram и повторите подключение.", http.StatusBadRequest)
		return nil
	}
	if id != uuid.Nil && h.svc.botUsername != "" {
		http.Redirect(w, r, "https://t.me/"+h.svc.botUsername+"?start=google_"+id.String(), http.StatusFound)
		return nil
	}
	http.Redirect(w, r, strings.TrimRight(h.svc.WebURL(), "/")+"/assistant?connected=1", http.StatusFound)
	return nil
}
