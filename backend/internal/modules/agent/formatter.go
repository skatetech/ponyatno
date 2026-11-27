package agent

import "boilerplate/internal/modules/ai"

// Response formatter: turns stored messages into what clients see. Only
// observable steps are exposed (tool calls, results, sources, the answer);
// provider-internal reasoning (thinking blocks) never leaves the server.

// toolTraces pairs every tool call with its result.
func toolTraces(msgs []Message) []ToolTrace {
	out := []ToolTrace{}
	index := map[string]int{}
	for _, m := range msgs {
		switch m.Role {
		case RoleAssistant:
			for _, c := range m.ToolCalls {
				index[c.ID] = len(out)
				out = append(out, ToolTrace{ID: c.ID, Name: c.Name, Arguments: c.Arguments})
			}
		case RoleTool:
			if i, ok := index[m.ToolCallID]; ok {
				out[i].Content, out[i].IsError, out[i].Done = m.Content, m.ToolError, true
			}
		}
	}
	return out
}

// finalMessage is the last assistant turn without tool calls, if any.
func finalMessage(msgs []Message) *Message {
	for i := len(msgs) - 1; i >= 0; i-- {
		m := msgs[i]
		if m.Role == RoleAssistant && len(m.ToolCalls) == 0 {
			return &m
		}
		if m.Role == RoleAssistant {
			return nil
		}
	}
	return nil
}

func collectCitations(msgs []Message) []ai.Citation {
	out := []ai.Citation{}
	seen := map[string]bool{}
	for _, m := range msgs {
		for _, c := range m.Citations {
			key := c.ChunkID.String()
			if !seen[key] {
				seen[key] = true
				out = append(out, c)
			}
		}
	}
	return out
}

func pendingApprovals(list []Approval) []Approval {
	out := []Approval{}
	for _, a := range list {
		if a.Status == ApprovalPending {
			out = append(out, a)
		}
	}
	return out
}

func buildChatResponse(ex Execution, msgs []Message, approvals []Approval) ChatResponse {
	return ChatResponse{ConversationID: ex.ConversationID, Execution: ex, Message: finalMessage(msgs),
		ToolCalls: toolTraces(msgs), Citations: collectCitations(msgs), Approvals: pendingApprovals(approvals)}
}
