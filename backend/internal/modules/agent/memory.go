package agent

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"

	"boilerplate/internal/modules/audit"
	"boilerplate/internal/shared/apperr"
	"boilerplate/internal/shared/pagination"
	"boilerplate/internal/shared/reqctx"
)

// MemoryManager owns long-term memory: durable facts and preferences of one
// user. Working memory (the current task, intermediate results, loop state)
// is the execution Checkpoint and dies with the execution.
//
// Nothing is saved automatically: the model only proposes an entry by calling
// memory_save or memory_update. Proposals stay pending until the user
// approves them and never reach a prompt before that: the model reads tool
// results and documents, so its "facts" are untrusted data.
type MemoryManager struct {
	repo  Repository
	cfg   MemoryConfig
	audit audit.Recorder
}

func NewMemoryManager(repo Repository, cfg MemoryConfig, rec audit.Recorder) *MemoryManager {
	return &MemoryManager{repo: repo, cfg: cfg, audit: rec}
}

func (m *MemoryManager) Enabled() bool { return m.cfg.Enabled }

const (
	minMemoryChars = 3
	maxMemoryChars = 500
)

// secretRe catches content that looks like credentials. Memory is replayed
// into every future prompt, so secrets must never land there.
var secretRe = regexp.MustCompile(`(?i)(password|passwd|пароль|api[_ -]?key|secret|token|bearer)\s*[:=]|` +
	`\b(sk|pk|ghp|xox[bap])[-_][A-Za-z0-9]{16,}|\b[A-Fa-f0-9]{32,}\b|\b\d{13,19}\b`)

func validateMemory(kind, content string) error {
	n := utf8.RuneCountInString(content)
	if n < minMemoryChars || n > maxMemoryChars {
		return apperr.Validation(map[string]string{"content": fmt.Sprintf("must be %d-%d characters", minMemoryChars, maxMemoryChars)})
	}
	if !memoryKinds[kind] {
		return apperr.Validation(map[string]string{"kind": "must be fact, preference or context"})
	}
	if secretRe.MatchString(content) {
		return apperr.Validation(map[string]string{"content": "looks like a secret (password, key, token or card number); secrets are never stored in memory"})
	}
	return nil
}

// memoryWriteErr maps a repository-level pending-text collision onto a
// conflict the caller can act on. The unique index is a concurrency guard, so
// without this a racing proposal would surface as a 500.
func memoryWriteErr(err error) error {
	if errors.Is(err, ErrPendingDuplicate) {
		return apperr.Conflict("agent_memory_duplicate",
			"another pending memory already has this text: approve, edit or delete it first")
	}
	return err
}

func (m *MemoryManager) expiry(ttlDays int) *time.Time {
	if ttlDays <= 0 {
		ttlDays = m.cfg.DefaultTTLDays
	}
	if ttlDays <= 0 {
		return nil
	}
	t := time.Now().UTC().Add(time.Duration(ttlDays) * 24 * time.Hour)
	return &t
}

// Save stores a memory on behalf of the user (direct writes are active at
// once) or refreshes an identical one. created=false means an existing entry
// was updated.
func (m *MemoryManager) Save(ctx context.Context, p *reqctx.Principal, source *uuid.UUID, kind, content string, ttlDays int) (Memory, bool, error) {
	return m.write(ctx, MemoryOriginUser, MemoryActive, p, source, kind, content, ttlDays)
}

// Propose stages an agent-written memory. It is not injected into prompts
// until the user approves it, so text that the model picked up from a
// document or a tool result cannot silently become a trusted "fact".
func (m *MemoryManager) Propose(ctx context.Context, p *reqctx.Principal, source *uuid.UUID, kind, content string, ttlDays int) (Memory, bool, error) {
	return m.write(ctx, MemoryOriginAgent, MemoryPending, p, source, kind, content, ttlDays)
}

func (m *MemoryManager) write(ctx context.Context, origin, status string,
	p *reqctx.Principal, source *uuid.UUID, kind, content string, ttlDays int) (Memory, bool, error) {
	if !m.cfg.Enabled {
		return Memory{}, false, apperr.Unavailable("agent_memory_disabled", "long-term memory is disabled in the agent configuration")
	}
	content = strings.TrimSpace(content)
	if kind == "" {
		kind = "fact"
	}
	if err := validateMemory(kind, content); err != nil {
		return Memory{}, false, err
	}
	if status == MemoryActive {
		if existing, ok, err := m.repo.FindMemoryByContent(ctx, p.UserID, content); err != nil {
			return Memory{}, false, err
		} else if ok {
			existing.Kind, existing.ExpiresAt = kind, m.expiry(ttlDays)
			out, err := m.repo.UpdateMemory(ctx, existing)
			return out, false, err
		}
	} else {
		// A proposal identical to a trusted entry adds nothing: the fact is
		// already active, and approving it would duplicate memory rows.
		if existing, ok, err := m.repo.FindMemoryByContent(ctx, p.UserID, content); err != nil {
			return Memory{}, false, err
		} else if ok {
			return existing, false, nil
		}
		// A looping or recovered execution must not flood the review queue
		// with the same proposal.
		if existing, ok, err := m.repo.FindPendingMemoryByContent(ctx, p.UserID, content); err != nil {
			return Memory{}, false, err
		} else if ok {
			return existing, false, nil
		}
	}
	n, err := m.repo.CountMemories(ctx, p.UserID)
	if err != nil {
		return Memory{}, false, err
	}
	if n >= int64(m.cfg.MaxItems) {
		return Memory{}, false, apperr.Conflict("agent_memory_full", fmt.Sprintf(
			"memory is full (%d entries): update an existing entry with memory_update or remove one with memory_forget", m.cfg.MaxItems))
	}
	if status == MemoryPending {
		pending, err := m.repo.CountPendingMemories(ctx, p.UserID)
		if err != nil {
			return Memory{}, false, err
		}
		if pending >= int64(m.cfg.MaxItems) {
			return Memory{}, false, apperr.Conflict("agent_memory_review_full",
				"too many memories are awaiting review: approve or delete some of them first")
		}
	}
	mem, err := m.repo.CreateMemory(ctx, Memory{UserID: p.UserID, Kind: kind, Content: content, SourceExecutionID: source,
		ExpiresAt: m.expiry(ttlDays), Origin: origin, Status: status})
	if err != nil {
		return Memory{}, false, memoryWriteErr(err)
	}
	action := "agent.memory.create"
	if status == MemoryPending {
		action = "agent.memory.propose"
	}
	m.audit.Record(ctx, audit.Event{Action: action, ResourceType: "agent_memory", ResourceID: mem.ID.String(),
		Metadata: map[string]any{"kind": kind, "chars": utf8.RuneCountInString(content), "origin": origin}})
	return mem, true, nil
}

func (m *MemoryManager) load(ctx context.Context, p *reqctx.Principal, id uuid.UUID) (Memory, error) {
	mem, err := m.repo.GetMemory(ctx, id)
	if err != nil {
		return Memory{}, err
	}
	if mem.UserID != p.UserID {
		return Memory{}, apperr.NotFound("memory")
	}
	return mem, nil
}

// Update proposes a rewrite of an existing memory (the model merges or
// corrects facts this way). The change is visible only after the user
// approves it; until then the original entry stays active.
func (m *MemoryManager) Update(ctx context.Context, p *reqctx.Principal, id uuid.UUID, kind, content string) (Memory, error) {
	mem, err := m.load(ctx, p, id)
	if err != nil {
		return Memory{}, err
	}
	if kind == "" {
		kind = mem.Kind
	}
	if mem.Status != MemoryActive {
		return Memory{}, apperr.Conflict("agent_memory_not_active", "only an active memory can be updated")
	}
	if !m.cfg.Enabled {
		return Memory{}, apperr.Unavailable("agent_memory_disabled", "long-term memory is disabled in the agent configuration")
	}
	content = strings.TrimSpace(content)
	if err := validateMemory(kind, content); err != nil {
		return Memory{}, err
	}
	// A repeated update folds into the pending proposal for the same entry;
	// the latest text wins, so a correction is not silently dropped. The
	// status guard means a concurrent approval cannot turn this edit into an
	// unreviewed change of an active entry.
	if existing, ok, err := m.repo.FindPendingMemoryByTarget(ctx, p.UserID, mem.ID); err != nil {
		return Memory{}, err
	} else if ok {
		existing.Kind, existing.Content, existing.ExpiresAt = kind, content, mem.ExpiresAt
		out, updated, err := m.repo.UpdatePendingMemory(ctx, existing)
		if err != nil {
			return Memory{}, memoryWriteErr(err)
		}
		if !updated {
			return Memory{}, apperr.Conflict("agent_memory_not_pending", "the memory was reviewed while it was being updated; try again")
		}
		m.audit.Record(ctx, audit.Event{Action: "agent.memory.update", ResourceType: "agent_memory", ResourceID: id.String(),
			Metadata: map[string]any{"kind": kind, "chars": utf8.RuneCountInString(content), "proposal_id": out.ID.String()}})
		return out, nil
	}
	pending, err := m.repo.CountPendingMemories(ctx, p.UserID)
	if err != nil {
		return Memory{}, err
	}
	if pending >= int64(m.cfg.MaxItems) {
		return Memory{}, apperr.Conflict("agent_memory_review_full",
			"too many memories are awaiting review: approve or delete some of them first")
	}
	proposal, err := m.repo.CreateMemory(ctx, Memory{UserID: p.UserID, Kind: kind, Content: content,
		SourceExecutionID: mem.SourceExecutionID, ExpiresAt: mem.ExpiresAt, Origin: MemoryOriginAgent,
		Status: MemoryPending, ReplacesID: &mem.ID})
	if err != nil {
		return Memory{}, memoryWriteErr(err)
	}
	m.audit.Record(ctx, audit.Event{Action: "agent.memory.update", ResourceType: "agent_memory", ResourceID: id.String(),
		Metadata: map[string]any{"kind": kind, "chars": utf8.RuneCountInString(content), "proposal_id": proposal.ID.String()}})
	return proposal, nil
}

// Approve activates a pending proposal; a proposal that replaces an entry
// drops the old one.
func (m *MemoryManager) Approve(ctx context.Context, p *reqctx.Principal, id uuid.UUID) (Memory, error) {
	mem, err := m.load(ctx, p, id)
	if err != nil {
		return Memory{}, err
	}
	// Proposals do not count against the active quota while they wait, so a
	// full store must not silently exceed it when one is approved. A rewrite
	// swaps an entry and does not grow the store.
	if mem.Status == MemoryPending && mem.ReplacesID == nil {
		n, err := m.repo.CountMemories(ctx, p.UserID)
		if err != nil {
			return Memory{}, err
		}
		if n >= int64(m.cfg.MaxItems) {
			return Memory{}, apperr.Conflict("agent_memory_full", fmt.Sprintf(
				"memory is full (%d entries): delete an entry before approving this one", m.cfg.MaxItems))
		}
	}
	out, ok, err := m.repo.ApproveMemory(ctx, p.UserID, mem.ID)
	if err != nil {
		return Memory{}, err
	}
	if !ok {
		return Memory{}, apperr.Conflict("agent_memory_not_pending", "the memory is not awaiting review")
	}
	m.audit.Record(ctx, audit.Event{Action: "agent.memory.approve", ResourceType: "agent_memory", ResourceID: id.String(),
		Metadata: map[string]any{"kind": out.Kind}})
	return out, nil
}

// Reject marks a pending proposal as rejected; it is kept for the audit trail
// but never injected.
func (m *MemoryManager) Reject(ctx context.Context, p *reqctx.Principal, id uuid.UUID) (Memory, error) {
	mem, err := m.load(ctx, p, id)
	if err != nil {
		return Memory{}, err
	}
	out, ok, err := m.repo.RejectMemory(ctx, p.UserID, mem.ID)
	if err != nil {
		return Memory{}, err
	}
	if !ok {
		return Memory{}, apperr.Conflict("agent_memory_not_pending", "the memory is not awaiting review")
	}
	m.audit.Record(ctx, audit.Event{Action: "agent.memory.reject", ResourceType: "agent_memory", ResourceID: id.String(),
		Metadata: map[string]any{"kind": out.Kind}})
	return out, nil
}

// Delete removes a memory of the caller; foreign ids look like 404. A pending
// rewrite of the same entry is dropped with it, so an approval cannot bring
// the forgotten text back.
func (m *MemoryManager) Delete(ctx context.Context, p *reqctx.Principal, id uuid.UUID) (Memory, error) {
	mem, err := m.load(ctx, p, id)
	if err != nil {
		return Memory{}, err
	}
	if err := m.repo.DeleteMemory(ctx, p.UserID, id); err != nil {
		return Memory{}, err
	}
	m.audit.Record(ctx, audit.Event{Action: "agent.memory.delete", ResourceType: "agent_memory", ResourceID: id.String(),
		Metadata: map[string]any{"kind": mem.Kind}})
	return mem, nil
}

func (m *MemoryManager) List(ctx context.Context, p *reqctx.Principal, q string, pg pagination.Params) ([]Memory, int64, error) {
	return m.repo.ListMemories(ctx, p.UserID, strings.TrimSpace(q), pg)
}

// Relevant returns up to k active memories that share words with the query,
// best first; with no matching words, the most recent ones.
func (m *MemoryManager) Relevant(ctx context.Context, userID uuid.UUID, query string, k int) ([]Memory, error) {
	if !m.cfg.Enabled || k <= 0 {
		return nil, nil
	}
	out, err := m.repo.SearchMemories(ctx, userID, tsQuery(query), k)
	if err != nil {
		return nil, err
	}
	if len(out) == 0 {
		// Nothing matched by words: preferences still apply to any task.
		return m.repo.SearchMemories(ctx, userID, "", k)
	}
	return out, nil
}

// Cleanup removes expired memories (periodic).
func (m *MemoryManager) Cleanup(ctx context.Context) (int64, error) {
	return m.repo.DeleteExpiredMemories(ctx)
}

// tsQuery builds an OR prefix query from the words of text. Only letters and
// digits survive, so the result is always valid to_tsquery syntax.
func tsQuery(text string) string {
	seen := map[string]bool{}
	var words []string
	for _, w := range strings.FieldsFunc(strings.ToLower(text), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
		if utf8.RuneCountInString(w) < 3 || seen[w] {
			continue
		}
		seen[w] = true
		if r := []rune(w); len(r) > 8 {
			w = string(r[:8]) // crude stemming via prefix match
		}
		words = append(words, w+":*")
		if len(words) == 12 {
			break
		}
	}
	return strings.Join(words, " | ")
}
