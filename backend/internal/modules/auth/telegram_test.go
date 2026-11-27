package auth

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/url"
	"sort"
	"strings"
	"testing"
	"time"
)

func signTelegram(d TelegramLoginData, botToken string) string {
	fields := map[string]string{
		"id":         fmt.Sprintf("%d", d.ID),
		"first_name": d.FirstName,
		"username":   d.Username,
		"photo_url":  d.PhotoURL,
		"auth_date":  fmt.Sprintf("%d", d.AuthDate),
	}
	var keys []string
	for k, v := range fields {
		if v != "" {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	pairs := make([]string, len(keys))
	for i, k := range keys {
		pairs[i] = k + "=" + fields[k]
	}
	secret := sha256.Sum256([]byte(botToken))
	mac := hmac.New(sha256.New, secret[:])
	mac.Write([]byte(strings.Join(pairs, "\n")))
	return hex.EncodeToString(mac.Sum(nil))
}

func TestVerifyTelegramLogin(t *testing.T) {
	token := "123456:ABC-DEF_test-token"
	d := TelegramLoginData{ID: 42, FirstName: "Alice", Username: "alice", AuthDate: time.Now().Unix()}
	d.Hash = signTelegram(d, token)

	if err := VerifyTelegramLogin(d, token); err != nil {
		t.Fatalf("valid signature rejected: %v", err)
	}
	bad := d
	bad.Hash = "deadbeef"
	if err := VerifyTelegramLogin(bad, token); err == nil {
		t.Fatal("tampered hash must fail")
	}
	badName := d
	badName.FirstName = "Mallory"
	if err := VerifyTelegramLogin(badName, token); err == nil {
		t.Fatal("changed data must fail")
	}
	stale := d
	stale.AuthDate = time.Now().Add(-48 * time.Hour).Unix()
	stale.Hash = signTelegram(stale, token)
	if err := VerifyTelegramLogin(stale, token); err == nil {
		t.Fatal("stale auth_date must fail")
	}
	if err := VerifyTelegramLogin(d, ""); err == nil {
		t.Fatal("empty bot token must fail")
	}
}

func TestVerifyTelegramMiniApp(t *testing.T) {
	const token = "123:fake"
	now := time.Unix(1760000000, 0)
	signed := func(when time.Time) string {
		data := url.Values{
			"auth_date": {fmt.Sprint(when.Unix())},
			"query_id":  {"query"},
			"user":      {`{"id":42,"first_name":"Анна"}`},
		}
		key := hmac.New(sha256.New, []byte("WebAppData"))
		key.Write([]byte(token))
		mac := hmac.New(sha256.New, key.Sum(nil))
		_, _ = fmt.Fprintf(mac, "auth_date=%d\nquery_id=query\nuser=%s", when.Unix(), data.Get("user"))
		data.Set("hash", hex.EncodeToString(mac.Sum(nil)))
		return data.Encode()
	}
	valid := signed(now)
	if data, err := VerifyTelegramMiniApp(valid, token, now); err != nil || data.ID != 42 {
		t.Fatalf("valid initData failed: %+v, %v", data, err)
	}
	for _, raw := range []string{signed(now.Add(-time.Hour)), signed(now.Add(time.Hour)), valid + "&query_id=forged", strings.Replace(valid, "42", "43", 1)} {
		if _, err := VerifyTelegramMiniApp(raw, token, now); err == nil {
			t.Fatal("invalid initData accepted")
		}
	}
}
