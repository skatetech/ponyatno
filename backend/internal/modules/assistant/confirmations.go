package assistant

import (
	"context"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"boilerplate/internal/modules/agent"
	"boilerplate/internal/platform/db/sqlcgen"
	"boilerplate/internal/shared/apperr"
	"boilerplate/internal/shared/pagination"
	"boilerplate/internal/shared/reqctx"
	"github.com/google/uuid"
)

type AgentActions interface {
	RequestTool(context.Context, *reqctx.Principal, agent.ChatRequest, string, json.RawMessage) (agent.Execution, error)
	Approval(context.Context, *reqctx.Principal, uuid.UUID) (agent.Approval, error)
	Decide(context.Context, *reqctx.Principal, uuid.UUID, bool, agent.DecisionRequest) (agent.Approval, error)
}

type CalendarConfirmation struct {
	ID       uuid.UUID
	ArgsHash string
	Text     string
}

type calendarAction struct {
	Calendar string `json:"calendar"`
	EventID  string `json:"event_id"`
	Start    string `json:"start,omitempty"`
	End      string `json:"end,omitempty"`
}

func isCalendarConfirmation(name string) bool {
	return name == "calendar_reschedule_event" || name == "calendar_cancel_event"
}

func (s *Service) telegramReply(ctx context.Context, p *reqctx.Principal, resp agent.ChatResponse) (TelegramReply, error) {
	if resp.Execution.Status == agent.StatusWaitingForApproval {
		var reply TelegramReply
		for _, a := range resp.Approvals {
			if !isCalendarConfirmation(a.ToolName) {
				continue
			}
			reply.Confirmations = append(reply.Confirmations, CalendarConfirmation{ID: a.ID, ArgsHash: a.ArgsHash, Text: s.calendarConfirmationText(ctx, p, a)})
		}
		if len(reply.Confirmations) == 0 {
			reply.Text = "Это действие требует подтверждения. Откройте приложение через /app."
		}
		return reply, nil
	}
	if resp.Execution.ErrorCode != "" || resp.Execution.Error != "" || resp.Execution.Status == agent.StatusFailed || resp.Execution.Status == agent.StatusTimeout {
		return TelegramReply{}, telegramExecutionError(resp.Execution)
	}
	if resp.Message != nil && strings.TrimSpace(resp.Message.Content) != "" {
		return TelegramReply{Text: resp.Message.Content}, nil
	}
	if !agent.IsTerminal(resp.Execution.Status) {
		return TelegramReply{Text: "Запрос ещё выполняется."}, nil
	}
	return TelegramReply{Text: "Модель не вернула текстовый ответ. Я не могу подтвердить результат действия."}, nil
}

// Persisted executions retain the error code but not the original typed error.
// Reconstruct safe user messages instead of turning every provider failure into 500.
func telegramExecutionError(ex agent.Execution) error {
	switch ex.ErrorCode {
	case "ai_rate_limited":
		return apperr.Unavailable(ex.ErrorCode, "Сервис ИИ временно ограничил запросы. Попробуйте немного позже.").WithRetryAfter(10)
	case "ai_daily_limit":
		return apperr.New(429, ex.ErrorCode, "Достигнут дневной лимит ИИ в приложении.")
	case "ai_busy", "ai_unavailable":
		return apperr.Unavailable(ex.ErrorCode, "Сервис ИИ временно перегружен. Попробуйте немного позже.").WithRetryAfter(20)
	case "ai_auth_failed", "ai_not_configured":
		return apperr.Unavailable(ex.ErrorCode, "Сервис ИИ недоступен: требуется проверить подключение на сервере.")
	case "ai_provider_error", "ai_bad_request":
		return apperr.Unavailable(ex.ErrorCode, "Сервис ИИ не смог обработать запрос. Попробуйте немного позже.")
	case "ai_timeout", "agent_timeout":
		return apperr.Unavailable(ex.ErrorCode, "Сервис ИИ не успел ответить. Запрос завершён по таймауту.")
	case "agent_budget_exceeded":
		return apperr.Unavailable(ex.ErrorCode, "Запрос остановлен из-за ограничения ресурсов. Уточните или сократите его.")
	case "ai_output_limit":
		return apperr.Unavailable(ex.ErrorCode, "Модель исчерпала лимит ответа и не вернула результат. Действие не подтверждено.")
	case "ai_empty_response":
		return apperr.Unavailable(ex.ErrorCode, "Модель вернула пустой ответ. Я не могу подтвердить результат действия.")
	}
	if ex.Status == agent.StatusTimeout {
		return apperr.Unavailable("agent_timeout", "Запрос завершён по таймауту.")
	}
	return apperr.Internal(fmt.Errorf("agent execution %s: %s", ex.ID, ex.ErrorCode))
}

func (s *Service) calendarConfirmationText(ctx context.Context, p *reqctx.Principal, a agent.Approval) string {
	var args calendarAction
	_ = json.Unmarshal(a.Arguments, &args)
	label := args.Calendar
	title := args.EventID
	if access, account, err := s.calendarAccountToken(ctx, p.UserID); err == nil {
		if id, name, err := calendarID(account, args.Calendar); err == nil {
			label = name
			if event, err := s.google.GetEvent(ctx, access, id, args.EventID, s.location(ctx, p.UserID)); err == nil {
				title = strings.Join(strings.Fields(event.Summary), " ")
				if !event.Start.IsZero() {
					title += " · " + event.Start.In(s.location(ctx, p.UserID)).Format("02.01.2006 15:04")
				}
			}
		}
	}
	if len([]rune(title)) > 240 {
		title = string([]rune(title)[:240]) + "…"
	}
	action := "Удалить событие?"
	detail := ""
	if a.ToolName == "calendar_reschedule_event" {
		action = "Перенести событие?"
		loc := s.location(ctx, p.UserID)
		start := args.Start
		parsedStart, startErr := parseEventTime(start, loc)
		if startErr == nil {
			start = parsedStart.In(loc).Format("02.01.2006 15:04")
		}
		detail = "\nНовое время: " + start + " (Якутск)"
		end := args.End
		if end == "" && startErr == nil {
			end = parsedStart.Add(time.Hour).Format(time.RFC3339)
		}
		if end != "" {
			if t, err := parseEventTime(end, loc); err == nil {
				end = t.In(loc).Format("02.01.2006 15:04")
			}
			detail += "\nОкончание: " + end + " (Якутск)"
		}
	}

	return action + "\n" + title + "\nКалендарь: " + label + detail + "\n\nБез нажатия «Подтвердить» событие не изменится.\nПодтверждение действует до " + a.ExpiresAt.In(s.location(ctx, p.UserID)).Format("02.01 15:04") + " (Якутск)."
}

// Calendar commands seed an exact tool call; parsing must not delegate IDs or
// action selection to the model, and legacy '| да' cannot bypass the approval.
func (s *Service) ConfirmCalendarCommand(ctx context.Context, link sqlcgen.TelegramLink, command, input string) (TelegramReply, error) {
	ctx, p, err := s.principalFor(ctx, link)
	if err != nil {
		return TelegramReply{}, err
	}
	if !p.Can(PermWrite) || !p.Can(agent.PermUse) {
		return TelegramReply{}, apperr.Forbidden("Нет права изменять календарь")
	}
	actions, ok := s.agent.(AgentActions)
	if !ok {
		return TelegramReply{}, apperr.Unavailable("assistant_not_configured", "Подтверждения агента не настроены")
	}
	fields := strings.Split(input, "|")
	for i := range fields {
		fields[i] = strings.TrimSpace(fields[i])
	}
	args := calendarAction{}
	if len(fields) < 2 || fields[1] == "" || fields[0] == "" {
		return TelegramReply{}, apperr.BadRequest("Укажите ID или название календаря и код события через |")
	}
	args.Calendar, args.EventID = fields[0], fields[1]
	// Fixed legacy aliases are protected by the settings lock while approval waits.
	// All user-defined names must be pinned to an actual ID before hashing.
	if fields[0] != "work" && fields[0] != "family" {
		_, account, err := s.calendarAccountToken(ctx, p.UserID)
		if err != nil {
			return TelegramReply{}, err
		}
		id, _, err := calendarID(account, fields[0])
		if err != nil {
			return TelegramReply{}, err
		}
		args.Calendar = id
	}

	tool := "calendar_cancel_event"
	switch command {
	case "/cancelevent":
		if len(fields) > 3 || (len(fields) == 3 && !strings.EqualFold(fields[2], "да")) {
			return TelegramReply{}, apperr.BadRequest("Формат: /cancelevent ID календаря | код события")
		}
	case "/moveevent":
		if len(fields) < 3 || len(fields) > 4 {
			return TelegramReply{}, apperr.BadRequest("Формат: /moveevent календарь | код события | новое время | конец (необязательно)")
		}
		if _, err := parseEventTime(fields[2], s.location(ctx, p.UserID)); err != nil {
			return TelegramReply{}, err
		}
		args.Start = fields[2]
		if len(fields) == 4 && fields[3] != "" {
			if _, err := parseEventTime(fields[3], s.location(ctx, p.UserID)); err != nil {
				return TelegramReply{}, err
			}
			args.End = fields[3]
		}
		tool = "calendar_reschedule_event"
	default:
		return TelegramReply{}, apperr.BadRequest("Неизвестная команда")
	}
	raw, _ := json.Marshal(args)
	req := agent.ChatRequest{Message: command + " " + input, ConversationID: link.ConversationID}
	execution, err := actions.RequestTool(ctx, p, req, tool, raw)
	if err != nil {
		return s.pendingCalendarReply(ctx, p, err)
	}
	if link.ConversationID == nil {
		_ = s.repo.SetConversation(ctx, link.TelegramUserID, execution.ConversationID)
	}
	resp, err := s.agent.Wait(ctx, p, execution.ID)
	if err != nil {
		return TelegramReply{}, err
	}
	return s.telegramReply(ctx, p, resp)
}

func (s *Service) DecideCalendar(ctx context.Context, tgID int64, id uuid.UUID, hashPrefix []byte, approve bool) (TelegramReply, error) {
	link, err := s.repo.GetLink(ctx, tgID)
	if err != nil {
		return TelegramReply{}, err
	}
	ctx, p, err := s.principalFor(ctx, link)
	if err != nil {
		return TelegramReply{}, err
	}
	if !p.Can(PermWrite) || !p.Can(agent.PermUse) {
		return TelegramReply{}, apperr.Forbidden("Нет права изменять календарь")
	}
	actions, ok := s.agent.(AgentActions)
	if !ok {
		return TelegramReply{}, apperr.Unavailable("assistant_not_configured", "Подтверждения агента не настроены")
	}
	a, err := actions.Approval(ctx, p, id)
	if err != nil {
		return TelegramReply{}, err
	}
	if !isCalendarConfirmation(a.ToolName) {
		return TelegramReply{}, apperr.BadRequest("Неподдерживаемое подтверждение")
	}
	hash, err := hex.DecodeString(a.ArgsHash)
	if err != nil || len(hash) < 16 || len(hashPrefix) != 16 || subtle.ConstantTimeCompare(hash[:16], hashPrefix) != 1 {
		return TelegramReply{}, apperr.Conflict("agent_arguments_changed", "Действие изменилось. Повторите команду.")
	}
	if a.Status != agent.ApprovalPending {
		return TelegramReply{}, apperr.Conflict("agent_approval_decided", "Это действие уже обработано.")
	}
	if time.Now().After(a.ExpiresAt) {
		return TelegramReply{}, apperr.Conflict("agent_approval_expired", "Срок подтверждения истёк. Повторите команду.")
	}
	_, err = actions.Decide(ctx, p, id, approve, agent.DecisionRequest{ArgsHash: a.ArgsHash})
	if err != nil {
		return TelegramReply{}, err
	}
	resp, err := s.agent.Wait(ctx, p, a.ExecutionID)
	if err != nil {
		return TelegramReply{}, err
	}
	reply, replyErr := s.telegramReply(ctx, p, resp)
	if !approve {
		reply.Text = "Действие отменено. Событие не изменено."
		return reply, nil
	}
	for _, tool := range resp.ToolCalls {
		if tool.ID == a.ToolCallID && tool.Done {
			reply.Text = tool.Content
			return reply, nil
		}
	}
	return reply, replyErr
}

// Redisplay persisted buttons when a user types instead of clicking or when a
// previous Telegram send failed. Text cannot itself approve the parked action.
func (s *Service) pendingCalendarReply(ctx context.Context, p *reqctx.Principal, original error) (TelegramReply, error) {
	if !apperr.Is(original, "agent_execution_in_progress") || !p.Can(PermWrite) {
		return TelegramReply{}, original
	}
	lister, ok := s.agent.(interface {
		ListApprovals(context.Context, *reqctx.Principal, string, pagination.Params) ([]agent.Approval, int64, error)
	})
	if !ok {
		return TelegramReply{}, original
	}
	approvals, _, err := lister.ListApprovals(ctx, p, agent.ApprovalPending, pagination.Params{Page: 1, PerPage: 100})
	if err != nil {
		return TelegramReply{}, err
	}
	var pending []agent.Approval
	for _, a := range approvals {
		if isCalendarConfirmation(a.ToolName) && time.Now().Before(a.ExpiresAt) {
			pending = append(pending, a)
		}
	}
	if len(pending) == 0 {
		return TelegramReply{}, original
	}
	return s.telegramReply(ctx, p, agent.ChatResponse{Execution: agent.Execution{Status: agent.StatusWaitingForApproval}, Approvals: pending})
}
