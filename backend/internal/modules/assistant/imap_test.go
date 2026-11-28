package assistant

import (
	"bufio"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/emersion/go-imap/client"
)

// The transcript checks the provider-independent, read-only IMAP path without account credentials.
func TestFetchUnreadOverIMAP(t *testing.T) {
	local, remote := net.Pipe()
	defer func() { _ = local.Close() }()
	_ = local.SetDeadline(time.Now().Add(3 * time.Second))
	go func() {
		defer func() { _ = remote.Close() }()
		reader := bufio.NewReader(remote)
		_, _ = fmt.Fprint(remote, "* PREAUTH [CAPABILITY IMAP4rev1] ready\r\n")
		for {
			line, err := reader.ReadString('\n')
			if err != nil {
				return
			}
			tag, cmd, _ := strings.Cut(strings.TrimSpace(line), " ")
			switch {
			case strings.HasPrefix(cmd, "EXAMINE "):
				_, _ = fmt.Fprint(remote, "* 3 EXISTS\r\n")
			case strings.HasPrefix(cmd, "UID SEARCH ") && strings.Contains(cmd, "UNSEEN") && strings.Contains(cmd, "invoice"):
				_, _ = fmt.Fprint(remote, "* SEARCH 1 2 3\r\n")
			case strings.HasPrefix(cmd, "UID FETCH 3 ") && strings.Contains(cmd, "ENVELOPE") && !strings.Contains(cmd, "BODY"):
				_, _ = fmt.Fprint(remote, `* 3 FETCH (UID 3 ENVELOPE ("Wed, 11 May 2016 14:31:59 +0000" "Invoice" ((NIL NIL "sender" "example.org")) NIL NIL NIL NIL NIL NIL NIL))`+"\r\n")
			default:
				t.Errorf("unexpected IMAP command: %s", cmd)
				return
			}
			_, _ = fmt.Fprintf(remote, "%s OK done\r\n", tag)
		}
	}()
	c, err := client.New(local)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = c.Select("INBOX", true); err != nil {
		t.Fatal(err)
	}
	mails, err := fetchUnread(c, 1, "invoice")
	if err != nil || len(mails) != 1 || mails[0].From != "sender@example.org" || mails[0].Subject != "Invoice" {
		t.Fatalf("messages=%+v err=%v", mails, err)
	}
}
