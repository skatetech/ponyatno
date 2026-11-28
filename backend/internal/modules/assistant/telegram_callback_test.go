package assistant

import (
	"boilerplate/internal/modules/audit"
	"github.com/google/uuid"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestTelegramGoogleCallbackRejectsOtherBrowser(t *testing.T) {
	svc := NewService(newFakeRepo(), audit.NewMemory())
	svc.SetWeb("https://example.test", "mybot", "UTC")
	svc.tokenKey = "synthetic-test-key"
	handler := NewHandler(svc)
	state := "tg-" + uuid.NewString()
	for _, cookieValue := range []string{"", svc.telegramGoogleBrowserKey("tg-" + uuid.NewString())} {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/assistant/google/callback?code=test&state="+state, nil)
		if cookieValue != "" {
			req.AddCookie(&http.Cookie{Name: telegramGoogleCookie(state), Value: cookieValue})
		}
		w := httptest.NewRecorder()
		if err := handler.googleCallback(w, req); err != nil {
			t.Fatal(err)
		}
		if w.Code != http.StatusBadRequest {
			t.Fatalf("callback accepted another browser: status=%d, location=%q", w.Code, w.Header().Get("Location"))
		}
	}
}
