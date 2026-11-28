package assistant

import (
	"context"
	"crypto/tls"
	"net"
	"net/http"
	"net/mail"
	"strings"
	"time"

	"boilerplate/internal/modules/audit"
	"boilerplate/internal/platform/db"
	"boilerplate/internal/platform/db/sqlcgen"
	"boilerplate/internal/platform/httpx"
	"boilerplate/internal/shared/apperr"
	"github.com/emersion/go-imap"
	"github.com/emersion/go-imap/client"
)

type imapLogin struct {
	Provider string `json:"provider"`
	Email    string `json:"email"`
	Password string `json:"password"`
}

var mailHosts = map[string]string{"google": "imap.gmail.com", "yandex": "imap.yandex.com"}

func (login imapLogin) validate() error {
	addr, err := mail.ParseAddress(login.Email)
	if err != nil || addr.Address != login.Email || len(login.Email) > 254 || mailHosts[login.Provider] == "" || len(login.Password) == 0 || len(login.Password) > 512 || strings.ContainsAny(login.Password, "\r\n\x00") {
		return apperr.BadRequest("Проверьте провайдера, адрес почты и пароль приложения")
	}
	return nil
}

// The fixed provider list keeps user input out of the network destination.
func (login imapLogin) withInbox(ctx context.Context, use func(*client.Client) error) error {
	if err := login.validate(); err != nil {
		return err
	}
	host := mailHosts[login.Provider]
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	dial := tls.Dialer{Config: &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}}
	conn, err := dial.DialContext(ctx, "tcp", net.JoinHostPort(host, "993"))
	if err != nil {
		return apperr.Unavailable("imap_unavailable", "Почтовый сервер недоступен")
	}
	defer func() { _ = conn.Close() }()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	c, err := client.New(conn)
	if err != nil {
		return apperr.Unavailable("imap_unavailable", "Ошибка подключения к почтовому серверу")
	}
	if err = c.Login(login.Email, login.Password); err != nil {
		return apperr.BadRequest("Не удалось войти. Проверьте пароль приложения и доступ по IMAP.")
	}
	if _, err = c.Select("INBOX", true); err != nil {
		return apperr.Unavailable("imap_inbox", "Не удалось открыть входящие")
	}
	if use != nil {
		if err := use(c); err != nil {
			return apperr.Unavailable("imap_read", "Не удалось прочитать почту")
		}
	}
	return nil
}

func (s *Service) unreadMail(ctx context.Context, user sqlcgen.ImapAccount, limit int, query string) ([]MailMeta, error) {
	password, err := decryptToken(s.tokenKey, user.PasswordEnc)
	if err != nil {
		return nil, err
	}
	var result []MailMeta
	err = (imapLogin{user.Provider, user.Email, password}).withInbox(ctx, func(c *client.Client) error {
		result, err = fetchUnread(c, limit, query)
		return err
	})
	return result, err
}

func fetchUnread(c *client.Client, limit int, query string) ([]MailMeta, error) {
	var result []MailMeta
	criteria := imap.NewSearchCriteria()
	criteria.WithoutFlags = []string{imap.SeenFlag}
	if query != "" {
		criteria.Text = []string{query}
	}
	ids, err := c.UidSearch(criteria)
	if err != nil || len(ids) == 0 {
		return nil, err
	}
	ids = ids[max(0, len(ids)-limit):]
	set := new(imap.SeqSet)
	set.AddNum(ids...)
	messages := make(chan *imap.Message, len(ids))
	if err := c.UidFetch(set, []imap.FetchItem{imap.FetchEnvelope}, messages); err != nil {
		return nil, err
	}
	for msg := range messages {
		env := msg.Envelope
		if env == nil {
			continue
		}
		from := ""
		if len(env.From) > 0 && env.From[0] != nil {
			from = env.From[0].Address()
		}
		result = append(result, MailMeta{From: from, Subject: env.Subject, Date: env.Date.Format("02.01.2006")})
	}
	return result, nil
}
func (h *Handler) imapAccount(w http.ResponseWriter, r *http.Request) error {
	p, err := httpx.Principal(r)
	if err != nil {
		return err
	}
	ctx := r.Context()
	switch r.Method {
	case http.MethodGet:
		account, err := h.svc.repo.GetIMAP(ctx, p.UserID)
		if err != nil && !db.IsNoRows(err) {
			return err
		}
		httpx.JSON(w, http.StatusOK, map[string]string{"provider": account.Provider, "email": account.Email})
		return nil
	case http.MethodPut:
		var login imapLogin
		if err := httpx.Decode(r, &login); err != nil {
			return err
		}
		if err := login.validate(); err != nil {
			return err
		}
		enc, err := encryptToken(h.svc.tokenKey, login.Password)
		if err != nil {
			return err
		}
		if err := login.withInbox(ctx, nil); err != nil {
			return err
		}
		if err := h.svc.repo.SaveIMAP(ctx, sqlcgen.SaveIMAPParams{UserID: p.UserID, Provider: login.Provider, Email: login.Email, PasswordEnc: enc}); err != nil {
			return err
		}
	case http.MethodDelete:
		if err := h.svc.repo.DeleteIMAP(ctx, p.UserID); err != nil {
			return err
		}
	}
	action := "assistant.imap.connect"
	if r.Method == http.MethodDelete {
		action = "assistant.imap.disconnect"
	}
	h.svc.audit.Record(ctx, audit.Event{Action: action, ResourceType: "imap_account", ResourceID: p.UserID.String()})
	httpx.NoContent(w)
	return nil
}
