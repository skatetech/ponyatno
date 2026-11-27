package auth

import (
	"net/http"
	"strings"
	"time"

	"boilerplate/internal/platform/httpx"
	"boilerplate/internal/shared/apperr"
)

const (
	RefreshCookie = "refresh_token"
	miniAppCookie = "telegram_refresh_token"
	CookiePath    = "/api/v1/auth"
)

type CookieOptions struct {
	Secure   bool
	SameSite string // lax | strict | none
	Domain   string
	// AllowedOrigins guards cookie-authenticated endpoints against cross-site
	// calls when SameSite=None is used.
	AllowedOrigins []string
}

type Handler struct {
	svc           *Service
	cookie        CookieOptions
	tgBotToken    string
	tgBotUsername string
	tgAdminIDs    []int64
	tgStore       TelegramStore
}

func NewHandler(svc *Service, cookie CookieOptions) *Handler {
	return &Handler{svc: svc, cookie: cookie}
}

// SetTelegramLogin enables the Telegram Login Widget endpoint.
func (h *Handler) SetTelegramLogin(botToken, botUsername string, adminIDs []int64, store TelegramStore) {
	h.tgBotToken, h.tgBotUsername, h.tgAdminIDs, h.tgStore = botToken, botUsername, adminIDs, store
}

func (h *Handler) telegramConfig(w http.ResponseWriter, r *http.Request) error {
	httpx.JSON(w, http.StatusOK, map[string]any{
		"enabled":      h.tgStore != nil && h.tgBotToken != "" && h.tgBotUsername != "",
		"bot_username": h.tgBotUsername,
	})
	return nil
}

func (h *Handler) telegramLogin(w http.ResponseWriter, r *http.Request) error {
	if h.tgStore == nil {
		return apperr.Unavailable("telegram_login_disabled", "Telegram login is not configured")
	}
	var data TelegramLoginData
	if err := httpx.Decode(r, &data); err != nil {
		return err
	}
	s, err := h.svc.TelegramLogin(r.Context(), data, h.tgBotToken, h.tgAdminIDs, h.tgStore)
	if err != nil {
		return err
	}
	h.respond(w, http.StatusOK, s)
	return nil
}

func (h *Handler) telegramMiniAppLogin(w http.ResponseWriter, r *http.Request) error {
	if err := h.checkOrigin(r); err != nil {
		return err
	}
	if h.tgStore == nil {
		return apperr.Unavailable("telegram_login_disabled", "Telegram login is not configured")
	}
	var data struct {
		InitData string `json:"init_data"`
	}
	if err := httpx.Decode(r, &data); err != nil {
		return err
	}
	session, err := h.svc.TelegramMiniAppLogin(r.Context(), data.InitData, h.tgBotToken, h.tgAdminIDs, h.tgStore)
	if err != nil {
		return err
	}
	h.respondMiniApp(w, session)
	return nil
}

func (h *Handler) sameSite() http.SameSite {
	switch h.cookie.SameSite {
	case "strict":
		return http.SameSiteStrictMode
	case "none":
		return http.SameSiteNoneMode
	default:
		return http.SameSiteLaxMode
	}
}

func (h *Handler) setCookie(w http.ResponseWriter, value string, expires time.Time) {
	c := &http.Cookie{Name: RefreshCookie, Value: value, Path: CookiePath, Domain: h.cookie.Domain,
		HttpOnly: true, Secure: h.cookie.Secure, SameSite: h.sameSite()}
	if value == "" {
		c.MaxAge = -1
	} else {
		c.Expires = expires
		c.MaxAge = int(time.Until(expires).Seconds())
	}
	http.SetCookie(w, c)
}

func (h *Handler) setMiniAppCookie(w http.ResponseWriter, value string, expires time.Time) {
	c := &http.Cookie{Name: miniAppCookie, Value: value, Path: CookiePath, HttpOnly: true,
		Secure: h.cookie.Secure, SameSite: http.SameSiteLaxMode}
	if c.Secure {
		c.SameSite = http.SameSiteNoneMode
		c.Partitioned = true
	}
	if value == "" {
		c.MaxAge = -1
	} else {
		c.Expires = expires
		c.MaxAge = int(time.Until(expires).Seconds())
	}
	http.SetCookie(w, c)
}

func (h *Handler) respondMiniApp(w http.ResponseWriter, session *Session) {
	h.setMiniAppCookie(w, session.Refresh, session.RefreshExpires)
	w.Header().Set("Cache-Control", "no-store")
	httpx.JSON(w, http.StatusOK, session.Response)
}

func (h *Handler) refreshMiniApp(w http.ResponseWriter, r *http.Request) error {
	if err := h.checkOrigin(r); err != nil {
		return err
	}
	if h.tgStore == nil {
		return errInvalidRefresh
	}
	var body struct {
		InitData string `json:"init_data"`
	}
	if err := httpx.Decode(r, &body); err != nil {
		return err
	}
	// The refresh cookie supplies freshness. The Telegram signature binds it
	// to the account that opened this instance of the Mini App.
	data, err := verifyTelegramMiniApp(body.InitData, h.tgBotToken, time.Now(), false)
	if err != nil {
		return err
	}
	userID, err := h.tgStore.UserIDByTelegram(r.Context(), data.ID)
	if err != nil {
		return errInvalidRefresh
	}
	c, err := r.Cookie(miniAppCookie)
	if err != nil {
		return errInvalidRefresh
	}
	session, err := h.svc.refreshForUser(r.Context(), c.Value, &userID)
	if err != nil {
		if apperr.From(err).Status == http.StatusUnauthorized {
			h.setMiniAppCookie(w, "", time.Time{})
		}
		return err
	}
	h.respondMiniApp(w, session)
	return nil
}

func (h *Handler) readCookie(r *http.Request) string {
	c, err := r.Cookie(RefreshCookie)
	if err != nil {
		return ""
	}
	return c.Value
}

// checkOrigin rejects cookie-authenticated calls from origins we do not serve.
func (h *Handler) checkOrigin(r *http.Request) error {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return nil // non-browser client
	}
	for _, o := range h.cookie.AllowedOrigins {
		if strings.TrimRight(o, "/") == origin {
			return nil
		}
	}
	return apperr.Forbidden("origin is not allowed")
}

func (h *Handler) respond(w http.ResponseWriter, status int, s *Session) {
	h.setCookie(w, s.Refresh, s.RefreshExpires)
	w.Header().Set("Cache-Control", "no-store")
	httpx.JSON(w, status, s.Response)
}

func (h *Handler) register(w http.ResponseWriter, r *http.Request) error {
	var req RegisterRequest
	if err := httpx.Decode(r, &req); err != nil {
		return err
	}
	s, err := h.svc.Register(r.Context(), req)
	if err != nil {
		return err
	}
	h.respond(w, http.StatusCreated, s)
	return nil
}

func (h *Handler) login(w http.ResponseWriter, r *http.Request) error {
	var req LoginRequest
	if err := httpx.Decode(r, &req); err != nil {
		return err
	}
	s, err := h.svc.Login(r.Context(), req)
	if err != nil {
		return err
	}
	h.respond(w, http.StatusOK, s)
	return nil
}

func (h *Handler) refresh(w http.ResponseWriter, r *http.Request) error {
	if err := h.checkOrigin(r); err != nil {
		return err
	}
	s, err := h.svc.Refresh(r.Context(), h.readCookie(r))
	if err != nil {
		if ae := apperr.From(err); ae.Status == http.StatusUnauthorized {
			h.setCookie(w, "", time.Time{})
		}
		return err
	}
	h.respond(w, http.StatusOK, s)
	return nil
}

func (h *Handler) logout(w http.ResponseWriter, r *http.Request) error {
	if err := h.checkOrigin(r); err != nil {
		return err
	}
	if err := h.svc.Logout(r.Context(), h.readCookie(r)); err != nil {
		return err
	}
	h.setCookie(w, "", time.Time{})
	httpx.NoContent(w)
	return nil
}

func (h *Handler) logoutMiniApp(w http.ResponseWriter, r *http.Request) error {
	if err := h.checkOrigin(r); err != nil {
		return err
	}
	if cookie, err := r.Cookie(miniAppCookie); err == nil {
		if err := h.svc.Logout(r.Context(), cookie.Value); err != nil {
			return err
		}
	}
	h.setMiniAppCookie(w, "", time.Time{})
	httpx.NoContent(w)
	return nil
}

func (h *Handler) logoutAll(w http.ResponseWriter, r *http.Request) error {
	p, err := httpx.Principal(r)
	if err != nil {
		return err
	}
	if err := h.svc.LogoutAll(r.Context(), p.UserID); err != nil {
		return err
	}
	h.setCookie(w, "", time.Time{})
	h.setMiniAppCookie(w, "", time.Time{})
	httpx.NoContent(w)
	return nil
}

func (h *Handler) me(w http.ResponseWriter, r *http.Request) error {
	p, err := httpx.Principal(r)
	if err != nil {
		return err
	}
	me, err := h.svc.Me(r.Context(), p.UserID)
	if err != nil {
		return err
	}
	httpx.JSON(w, http.StatusOK, me)
	return nil
}
