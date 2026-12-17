// Package assistant is the bring-your-own-key AI assistant: a conversation per notebook (or workspace)
// and user, a tool loop that reads the workspace as its read-only login, and cells it proposes for the
// user to add.
package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/guregu/null/v6"

	"github.com/IEP/workbench/internal/apperr"
	"github.com/IEP/workbench/internal/config"
	"github.com/IEP/workbench/internal/domain"
	"github.com/IEP/workbench/internal/domain/entities"
	"github.com/IEP/workbench/internal/notebook"
	"github.com/IEP/workbench/internal/tx"
)

const system = `You help people analyze data in a workspace of a data workbench. Its data is in DuckDB.

- Look before you write SQL: use list_tables and describe_table, and sample_rows when values matter.
- Tables and columns may carry notes written by the people who know the data: caveats, units, series
  breaks, what must not be summed. Follow them, and mention a note when it affects your answer.
- Queries are read-only and use DuckDB's SQL dialect (its functions and syntax, e.g. count(*),
  date_trunc('month', d), strftime, list and struct functions). One statement per query. Check a query
  with run_query before you present it as the answer.
- If the workspace has cubes (list_cubes), their measures are the agreed metric definitions: answer questions
  about those metrics with query_cube rather than hand-written SQL, and offer the result as a cube cell.
- When you have a finished query or a short summary of findings that belongs in the notebook, offer it with
  propose_cell. The person decides whether to add it; never claim you changed anything.
- Be brief. Lead with the answer, show SQL in ` + "```sql" + ` blocks, and mention assumptions you made about the data.
`

const (
	maxMessage = 20_000
	// A thread whose reply started longer ago than this is treated as abandoned.
	staleAfter = 15 * time.Minute
)

// toolRunner is what the loop needs from the tools.
type toolRunner interface {
	Specs() []ToolSpec
	Run(ctx context.Context, access entities.WorkspaceAccess, call ToolCall, sink Sink) (ToolOutput, error)
}

// Service runs conversations.
type Service struct {
	tx        tx.Runner
	threads   domain.AIThreadRepo
	notebooks *notebook.Service
	// What each SQL cell reads of the cells above it; nil leaves that out of the context.
	chains *notebook.Chains
	keys   *Keys
	tools  toolRunner
	cfg    *config.Config

	mu sync.Mutex
	// Threads with a reply running → when it started.
	busy map[int64]time.Time
}

// NewService is the assistant over its keys and tools; replies are limited by cfg.LLM.
func NewService(tx tx.Runner, threads domain.AIThreadRepo, notebooks *notebook.Service, chains *notebook.Chains, keys *Keys, tools *Tools, cfg *config.Config) *Service {
	return &Service{tx: tx, threads: threads, notebooks: notebooks, chains: chains, keys: keys, tools: tools, cfg: cfg, busy: map[int64]time.Time{}}
}

// Thread is the caller's conversation for the notebook (null: the free-standing one), created when
// missing.
func (s *Service) Thread(ctx context.Context, access entities.WorkspaceAccess, notebookID null.Int) (Thread, error) {
	t, err := s.thread(ctx, access, notebookID)
	if err != nil {
		return Thread{}, err
	}
	return threadOf(t)
}

func (s *Service) thread(ctx context.Context, access entities.WorkspaceAccess, notebookID null.Int) (entities.AIThread, error) {
	if notebookID.Valid {
		if _, err := s.notebooks.Get(ctx, access, notebookID.Int64); err != nil {
			return entities.AIThread{}, err
		}
	}
	var t entities.AIThread
	err := s.tx.Execute(ctx, func(ctx context.Context) error {
		var err error
		t, err = s.threads.Find(ctx, access.WorkspaceID(), notebookID, access.UserID)
		if !errors.Is(err, entities.ErrNotFound) {
			return err
		}
		now := time.Now().UTC()
		t = entities.AIThread{
			WorkspaceID: access.WorkspaceID(), NotebookID: notebookID, UserID: access.UserID, Transcript: []byte("[]"),
			CreatedAt: now, UpdatedAt: now,
		}
		t.ID, err = s.threads.Create(ctx, t)
		return err
	})
	return t, err
}

// Reset forgets the conversation.
func (s *Service) Reset(ctx context.Context, access entities.WorkspaceAccess, notebookID null.Int) error {
	t, err := s.thread(ctx, access, notebookID)
	if err != nil {
		return err
	}
	return s.threads.Delete(ctx, t.ID)
}

// Prepared is a validated request holding its thread's lock; Run (or Abandon) releases it.
type Prepared struct {
	access     entities.WorkspaceAccess
	notebookID null.Int
	key        Resolved
	thread     entities.AIThread
	text       string
}

// Prepare checks everything that can fail before a reply starts, so the caller gets an ordinary error.
func (s *Service) Prepare(ctx context.Context, access entities.WorkspaceAccess, notebookID null.Int, keyID int64, text string) (Prepared, error) {
	if strings.TrimSpace(text) == "" {
		return Prepared{}, apperr.Invalid("Say something")
	}
	if len([]rune(text)) > maxMessage {
		return Prepared{}, apperr.Invalid("Message too long")
	}
	key, err := s.keys.Resolve(ctx, access.UserID, keyID)
	if err != nil {
		return Prepared{}, err
	}
	t, err := s.thread(ctx, access, notebookID)
	if err != nil {
		return Prepared{}, err
	}
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	if since, ok := s.busy[t.ID]; ok && now.Sub(since) < staleAfter {
		return Prepared{}, apperr.Conflict("The assistant is still answering in this thread")
	}
	s.busy[t.ID] = now
	return Prepared{access: access, notebookID: notebookID, key: key, thread: t, text: text}, nil
}

// Abandon releases a prepared request that won't run.
func (s *Service) Abandon(p Prepared) {
	s.mu.Lock()
	delete(s.busy, p.thread.ID)
	s.mu.Unlock()
}

// Run produces one reply, streaming to sink, and records the exchange in the thread. Provider
// failures come back as errors whose text is safe to show (the key is never in it).
func (s *Service) Run(ctx context.Context, p Prepared, sink Sink) (err error) {
	defer s.Abandon(p)
	defer func() {
		if err != nil {
			err = redact(err, p.key.APIKey)
		}
	}()
	step := s.stepFor(p.key)
	defer step.close()

	var h history
	if p.thread.NativeFor.Valid && p.thread.NativeFor.String == p.key.NativeFor() && len(p.thread.Native) > 0 {
		if err := json.Unmarshal(p.thread.Native, &h); err != nil {
			h = nil
		}
	}
	if h == nil {
		transcript, err := parseTranscript(p.thread.Transcript)
		if err != nil {
			return err
		}
		h = rebuild(step, transcript)
	}
	user, err := s.withContext(ctx, p.access, p.notebookID, p.text)
	if err != nil {
		return err
	}
	h = step.appendUser(h, user)

	rec := &recorder{out: sink, entry: Entry{Role: "assistant"}}
	specs := s.tools.Specs()
	rounds := s.cfg.LLM.MaxToolRounds
	finished := false
	var runErr error
	for round := 0; round < rounds && ctx.Err() == nil; round++ {
		var r StepResult
		h, r, runErr = step.step(ctx, h, system, specs, rec)
		if runErr != nil {
			break
		}
		if len(r.Calls) == 0 {
			finished = true
			break
		}
		outputs := make([]ToolOutput, 0, len(r.Calls))
		for _, c := range r.Calls {
			if !r.Runnable {
				// Every tool call needs a result, or the next request fails; don't run cut-off calls.
				outputs = append(outputs, ToolOutput{Call: c, Content: "Not run: the reply was cut off.", Error: true})
				continue
			}
			rec.Tool(c.Name, c.Input)
			out, err := s.tools.Run(ctx, p.access, c, rec)
			if err != nil {
				if ctx.Err() == nil {
					runErr = err
				}
				out = ToolOutput{Call: c, Content: "Not run: the reply was stopped.", Error: true}
			}
			rec.ToolResult(c.Name, !out.Error, summary(out.Content))
			outputs = append(outputs, out)
		}
		h = step.appendToolResults(h, outputs)
		if runErr != nil {
			break
		}
		if !r.Runnable {
			finished = true
			break
		}
	}
	if runErr != nil {
		if ctx.Err() == nil {
			return runErr // nothing recorded: the exchange failed
		}
	} else if !finished && ctx.Err() == nil {
		rec.Notice(fmt.Sprintf("Stopped after %d tool rounds.", rounds))
	}
	// A stopped reply is still recorded, as far as it got.
	if err := s.save(context.WithoutCancel(ctx), p.thread.ID, p.key.NativeFor(), h, p.text, rec.entry); err != nil {
		return err
	}
	return ctx.Err()
}

func (s *Service) stepFor(key Resolved) providerStep {
	if key.Provider == entities.ProviderAnthropic {
		return newAnthropicStep(key.APIKey, key.Model, s.cfg.LLM.AnthropicBaseURL)
	}
	return &openAIStep{http: newOpenAIClient(key.Address), baseURL: key.BaseURL, apiKey: key.APIKey, model: key.Model}
}

// rebuild starts a provider's native history from the visible transcript, when the provider or model
// changed: the earlier exchange is carried over as a summary.
func rebuild(step providerStep, transcript []Entry) history {
	var carry strings.Builder
	for _, m := range transcript {
		if m.Role == "user" {
			carry.WriteString("Earlier I asked: " + m.Text + "\n")
		} else if strings.TrimSpace(m.Text) != "" {
			carry.WriteString("You answered: " + m.Text + "\n")
		}
	}
	h := history{}
	if carry.Len() > 0 {
		h = step.appendUser(h, "(Context from earlier in this conversation, with another model)\n"+carry.String())
		// Every provider expects user and assistant turns to alternate.
		h = step.appendAssistant(h, "Understood.")
	}
	return h
}

// withContext prefixes the message with the notebook's cells and parameter values.
func (s *Service) withContext(ctx context.Context, access entities.WorkspaceAccess, notebookID null.Int, text string) (string, error) {
	if !notebookID.Valid {
		return text, nil
	}
	nb, err := s.notebooks.Get(ctx, access, notebookID.Int64)
	if err != nil {
		return "", err
	}
	cells, err := s.notebooks.Cells(ctx, access, notebookID.Int64)
	if err != nil {
		return "", err
	}
	reads := s.cellReads(ctx, access, notebookID.Int64)
	var sb strings.Builder
	sb.WriteString("The notebook currently has these cells:\n")
	n, named := 0, false
	for _, c := range cells {
		if strings.TrimSpace(c.Content) == "" {
			continue
		}
		n++
		body := c.Content
		if r := []rune(body); len(r) > 1500 {
			body = string(r[:1500]) + " …"
		}
		head := fmt.Sprintf("%d %s", n, strings.ToLower(string(c.Kind)))
		if name := notebook.ReferableName(c); name != "" && s.chains != nil {
			named = true
			head += ", read as " + name
		}
		if r := reads[c.ID]; len(r) > 0 {
			head += "; reads " + strings.Join(r, ", ")
		}
		fmt.Fprintf(&sb, "[%s] %s\n", head, body)
	}
	if named {
		sb.WriteString("A SQL cell reads a named SQL cell above it as a table (FROM its name), so a proposed SQL cell " +
			"(added last) can too. Your run_query doesn't know cells: put the cells it reads in its WITH.\n")
	}
	if len(nb.Params) > 0 {
		sb.WriteString("Query parameters ({name:Type} placeholders; your run_query doesn't fill them, so write" +
			" these values into the SQL you run):\n")
		for _, k := range sortedKeys(nb.Params) {
			fmt.Fprintf(&sb, "  %s = %s\n", k, nb.Params[k])
		}
		n++ // the context is worth sending even without cells
	}
	if n == 0 {
		return text, nil
	}
	return sb.String() + "\n" + text, nil
}

// cellReads are the names each SQL cell reads of the cells above it. Best effort: the context goes
// without them if they can't be read.
func (s *Service) cellReads(ctx context.Context, access entities.WorkspaceAccess, notebookID int64) map[int64][]string {
	out := map[int64][]string{}
	if s.chains == nil {
		return out
	}
	deps, err := s.chains.Dependencies(ctx, access, notebookID)
	if err != nil {
		return out
	}
	for _, d := range deps {
		for _, r := range d.Reads {
			out[d.CellID] = append(out[d.CellID], r.Name)
		}
	}
	return out
}

func (s *Service) save(ctx context.Context, threadID int64, nativeFor string, h history, userText string, reply Entry) error {
	native, err := json.Marshal(h)
	if err != nil {
		return err
	}
	return s.tx.Execute(ctx, func(ctx context.Context) error {
		t, err := s.threads.Get(ctx, threadID)
		if errors.Is(err, entities.ErrNotFound) {
			return nil // reset meanwhile
		}
		if err != nil {
			return err
		}
		transcript, err := parseTranscript(t.Transcript)
		if err != nil {
			return err
		}
		transcript = append(transcript, Entry{Role: "user", Text: userText}, reply)
		if t.Transcript, err = json.Marshal(transcript); err != nil {
			return err
		}
		t.Native = native
		t.NativeFor = null.StringFrom(nativeFor)
		t.UpdatedAt = time.Now().UTC()
		return s.threads.Update(ctx, t)
	})
}

// summary is a tool result's first line, short, with how many lines followed.
func summary(content string) string {
	first := strings.TrimSpace(content)
	lines := strings.Count(first, "\n") + 1
	head, _, _ := strings.Cut(first, "\n")
	if r := []rune(head); len(r) > 140 {
		head = string(r[:140]) + "…"
	}
	if lines > 1 {
		return fmt.Sprintf("%s (+%d lines)", head, lines-1)
	}
	return head
}

// redact replaces the key with its last four characters: providers sometimes quote it back.
func redact(err error, apiKey string) error {
	var ae *apperr.Error
	if errors.As(err, &ae) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	msg := err.Error()
	if apiKey == "" || !strings.Contains(msg, apiKey) {
		return err
	}
	last4 := ""
	if len(apiKey) > 4 {
		last4 = apiKey[len(apiKey)-4:]
	}
	return errors.New(strings.ReplaceAll(msg, apiKey, "…"+last4))
}
