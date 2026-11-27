package assistant

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/google/uuid"

	"boilerplate/internal/platform/db/sqlcgen"
	"boilerplate/internal/shared/reqctx"
)

// WidgetQuery is a tap on a widget button, decoupled from the telegram package.
type WidgetQuery struct {
	ID        string
	FromID    int64
	ChatID    int64
	MessageID int64
	Data      string
}

// Widget HTML templates. Self-contained, vanilla JS, inline, buttons only,
// theme via --tg-theme-*, state from TelegramWidget.chatData. Each is well
// under 4096 bytes gzipped. Buttons use event delegation (data-a/data-id) and
// call TelegramWidget.request synchronously in the tap handler.
const listWidgetHTML = `<div id="r"></div><script>var W=window.TelegramWidget,r=document.getElementById('r');function E(s){return String(s).replace(/[&<>"]/g,function(c){return{'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;'}[c]})}function R(){var d=null;try{d=JSON.parse(W.chatData)}catch(x){}var h='<h3>'+E(d&&d.t||'Список')+'</h3>';if(!d||!d.i||!d.i.length){h+='<p>Пусто</p>'}else{for(var k=0;k<d.i.length;k++){var it=d.i[k];h+='<div style="display:flex;gap:6px;align-items:center;margin:2px 0"><span style="flex:1;'+(it.d?'text-decoration:line-through;opacity:.6':'')+'">'+E(it.t)+'</span><button data-a="'+(it.d?'undo':'done')+'" data-id="'+it.id+'">'+(it.d?'↩':'✓')+'</button><button data-a="del" data-id="'+it.id+'">✕</button></div>'}if(d.more)h+='<p style="opacity:.6">+ ещё '+d.more+'</p>'}r.innerHTML=h}r.addEventListener('click',function(e){var b=e.target;if(b.tagName!=='BUTTON')return;W.request(b.getAttribute('data-a')+':'+b.getAttribute('data-id')).then(function(){},function(){})});W.onEvent('chatDataChanged',R);R();W.ready();</script>`

const eventsWidgetHTML = `<div id="r"></div><script>var W=window.TelegramWidget,r=document.getElementById('r');function E(s){return String(s).replace(/[&<>"]/g,function(c){return{'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;'}[c]})}function R(){var d=null;try{d=JSON.parse(W.chatData)}catch(x){}var h='<h3>Сегодня</h3>';if(!d||!d.e||!d.e.length){h+='<p>Нет событий</p>'}else{for(var k=0;k<d.e.length;k++){var v=d.e[k];h+='<div style="margin:2px 0"><b>'+E(v.tm)+'</b> ['+E(v.c)+'] '+E(v.t)+'</div>'}}h+='<button data-a="refresh" data-id="events">Обновить</button>';r.innerHTML=h}r.addEventListener('click',function(e){var b=e.target;if(b.tagName!=='BUTTON')return;W.request(b.getAttribute('data-a')+':'+b.getAttribute('data-id')).then(function(){},function(){})});W.onEvent('chatDataChanged',R);R();W.ready();</script>`

const alarmsWidgetHTML = `<div id="r"></div><script>var W=window.TelegramWidget,r=document.getElementById('r');function E(s){return String(s).replace(/[&<>"]/g,function(c){return{'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;'}[c]})}function R(){var d=null;try{d=JSON.parse(W.chatData)}catch(x){}var h='<h3>Будильники</h3>';if(!d||!d.a||!d.a.length){h+='<p>Нет будильников</p>'}else{for(var k=0;k<d.a.length;k++){var v=d.a[k];h+='<div style="display:flex;gap:6px;align-items:center;margin:2px 0"><span style="flex:1"><b>'+E(v.tm)+'</b> '+E(v.t)+'</span><button data-a="cancel" data-id="'+v.id+'">✕</button></div>'}}h+='<button data-a="refresh" data-id="alarms">Обновить</button>';r.innerHTML=h}r.addEventListener('click',function(e){var b=e.target;if(b.tagName!=='BUTTON')return;W.request(b.getAttribute('data-a')+':'+b.getAttribute('data-id')).then(function(){},function(){})});W.onEvent('chatDataChanged',R);R();W.ready();</script>`

const mailWidgetHTML = `<div id="r"></div><script>var W=window.TelegramWidget,r=document.getElementById('r');function E(s){return String(s).replace(/[&<>"]/g,function(c){return{'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;'}[c]})}function R(){var d=null;try{d=JSON.parse(W.chatData)}catch(x){}var h='<h3>Непрочитанные</h3>';if(!d||!d.m||!d.m.length){h+='<p>Писем нет</p>'}else{for(var k=0;k<d.m.length;k++){var v=d.m[k];h+='<div style="margin:3px 0"><b>'+E(v.f)+'</b><br>'+E(v.s)+'</div>'}}h+='<button data-a="refresh" data-id="mail">Обновить</button>';r.innerHTML=h}r.addEventListener('click',function(e){var b=e.target;if(b.tagName!=='BUTTON')return;W.request(b.getAttribute('data-a')+':'+b.getAttribute('data-id')).then(function(){},function(){})});W.onEvent('chatDataChanged',R);R();W.ready();</script>`

const widgetItemLimit = 8

// ---- chat_data builders (each ≤1024 bytes) ----

type wItem struct {
	ID string `json:"id"`
	T  string `json:"t"`
	D  bool   `json:"d"`
}

func listData(title string, items []ListItem) string {
	more := 0
	if len(items) > widgetItemLimit {
		more = len(items) - widgetItemLimit
		items = items[:widgetItemLimit]
	}
	wi := make([]wItem, len(items))
	for i, it := range items {
		wi[i] = wItem{ID: it.ID.String(), T: it.Title, D: it.Done}
	}
	b, _ := json.Marshal(struct {
		T    string  `json:"t"`
		I    []wItem `json:"i"`
		More int     `json:"more,omitempty"`
	}{T: title, I: wi, More: more})
	return string(b)
}

func eventsData(loc *time.Location, events []labeledEvent) string {
	if len(events) > widgetItemLimit {
		events = events[:widgetItemLimit]
	}
	type ev struct {
		TM string `json:"tm"`
		C  string `json:"c"`
		T  string `json:"t"`
	}
	out := make([]ev, len(events))
	for i, e := range events {
		tm := e.Start.In(loc).Format("15:04")
		if e.AllDay {
			tm = "весь день"
		}
		out[i] = ev{TM: tm, C: e.label, T: e.Summary}
	}
	b, _ := json.Marshal(struct {
		E []ev `json:"e"`
	}{E: out})
	return string(b)
}

func alarmsData(loc *time.Location, alarms []sqlcgen.Alarm) string {
	type al struct {
		ID string `json:"id"`
		TM string `json:"tm"`
		T  string `json:"t"`
	}
	out := make([]al, len(alarms))
	for i, a := range alarms {
		out[i] = al{ID: a.ID.String(), TM: a.FireAt.In(loc).Format("02.01 15:04"), T: a.Message}
	}
	b, _ := json.Marshal(struct {
		A []al `json:"a"`
	}{A: out})
	return string(b)
}

func mailData(mails []MailMeta) string {
	if len(mails) > widgetItemLimit {
		mails = mails[:widgetItemLimit]
	}
	type ml struct {
		F string `json:"f"`
		S string `json:"s"`
	}
	out := make([]ml, len(mails))
	for i, m := range mails {
		out[i] = ml{F: m.From, S: m.Subject}
	}
	b, _ := json.Marshal(struct {
		M []ml `json:"m"`
	}{M: out})
	return string(b)
}

// ---- sending widgets ----

func (s *Service) SendListWidget(ctx context.Context, link sqlcgen.TelegramLink, list string) error {
	items, err := s.repo.ListItems(ctx, link.UserID, list, true)
	if err != nil {
		return err
	}
	_, err = s.sender.SendWidget(ctx, link.ChatID, listWidgetHTML, ListTitle(list), listData(ListTitle(list), items), true)
	return err
}

func (s *Service) SendEventsWidget(ctx context.Context, link sqlcgen.TelegramLink) error {
	ctx, p, err := s.principalFor(ctx, link)
	if err != nil {
		return err
	}
	events, err := s.listEvents(ctx, p, "today", "both")
	if err != nil {
		return err
	}
	_, err = s.sender.SendWidget(ctx, link.ChatID, eventsWidgetHTML, "Планы на сегодня", eventsData(s.location(ctx, link.UserID), events), true)
	return err
}

func (s *Service) SendAlarmsWidget(ctx context.Context, link sqlcgen.TelegramLink) error {
	alarms, err := s.repo.ListAlarmsByOwner(ctx, link.UserID)
	if err != nil {
		return err
	}
	_, err = s.sender.SendWidget(ctx, link.ChatID, alarmsWidgetHTML, "Будильники", alarmsData(s.location(ctx, link.UserID), alarms), true)
	return err
}

func (s *Service) SendMailWidget(ctx context.Context, link sqlcgen.TelegramLink) error {
	ctx, p, err := s.principalFor(ctx, link)
	if err != nil {
		return err
	}
	mails, err := s.google.Unread(ctx, mustToken(ctx, s, p), 5, "")
	if err != nil {
		return err
	}
	_, err = s.sender.SendWidget(ctx, link.ChatID, mailWidgetHTML, "Непрочитанные письма", mailData(mails), true)
	return err
}

func mustToken(ctx context.Context, s *Service, p *reqctx.Principal) string {
	access, _, err := s.accountToken(ctx, p.UserID)
	if err != nil {
		return ""
	}
	return access
}

// ---- handling widget button requests ----

// HandleWidgetQuery performs the button action, updates the widget state and
// answers the query. The authoritative state lives in the database.
func (s *Service) HandleWidgetQuery(ctx context.Context, q WidgetQuery) {
	answer := func(data string) { _ = s.sender.AnswerWidgetQuery(ctx, q.ID, data) }
	link, err := s.repo.GetLink(ctx, q.FromID)
	if err != nil {
		answer("привяжите аккаунт: /start")
		return
	}
	parts := strings.SplitN(q.Data, ":", 2)
	if len(parts) != 2 {
		answer("")
		return
	}
	action, arg := parts[0], parts[1]
	loc := s.location(ctx, link.UserID)

	var newData string
	switch action {
	case "done", "undo", "del":
		id, err := uuid.Parse(arg)
		if err != nil {
			answer("")
			return
		}
		it, err := s.repo.GetItem(ctx, id)
		if err != nil || it.OwnerID != link.UserID {
			answer("")
			return
		}
		if action == "del" {
			_ = s.repo.DeleteItem(ctx, id)
		} else {
			done := action == "done"
			_, _ = s.repo.UpdateItem(ctx, ListItem{ID: id, Title: it.Title, Done: done})
		}
		items, _ := s.repo.ListItems(ctx, link.UserID, it.List, true)
		newData = listData(ListTitle(it.List), items)
	case "cancel":
		id, err := uuid.Parse(arg)
		if err == nil {
			_, _ = s.repo.CancelAlarm(ctx, id, link.UserID)
		}
		alarms, _ := s.repo.ListAlarmsByOwner(ctx, link.UserID)
		newData = alarmsData(loc, alarms)
	case "refresh":
		switch arg {
		case "events":
			if ctx2, p, err := s.principalFor(ctx, link); err == nil {
				if ev, err := s.listEvents(ctx2, p, "today", "both"); err == nil {
					newData = eventsData(loc, ev)
				}
			}
		case "alarms":
			alarms, _ := s.repo.ListAlarmsByOwner(ctx, link.UserID)
			newData = alarmsData(loc, alarms)
		case "mail":
			if ctx2, p, err := s.principalFor(ctx, link); err == nil {
				if mails, err := s.google.Unread(ctx2, mustToken(ctx2, s, p), 5, ""); err == nil {
					newData = mailData(mails)
				}
			}
		case "shopping", "todo":
			items, _ := s.repo.ListItems(ctx, link.UserID, arg, true)
			newData = listData(ListTitle(arg), items)
		}
	}
	if newData != "" {
		_ = s.sender.EditMessageWidgetData(ctx, q.ChatID, q.MessageID, newData)
	}
	answer("")
}
