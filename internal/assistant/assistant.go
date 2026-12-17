// Package assistant is the bring-your-own-key AI assistant: a conversation per notebook (or workspace),
// user and mode, a tool loop that reads the workspace as its read-only login, and cells it proposes for
// the user to add. In cube-only mode (always, for viewers) it may only read cubes and the entity registry.
package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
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

- Reuse before you write SQL. Look for what the workspace already agreed on: search_workspace for the topic,
  describe_cube for a cube's measures, lineage for what a table feeds and what reads it. Prefer a certified
  analysis or a cube measure over computing the same numbers again, and say which one you used.
- Don't build on a deprecated analysis: if the only source is one, say it is deprecated (and why, from
  describe_table) before using it. Mention failing data checks or broken reads lineage shows on what you use.
- Then look before you write SQL: use list_tables and describe_table, and sample_rows when values matter.
- Tables and columns may carry notes written by the people who know the data: caveats, units, series
  breaks, what must not be summed. Follow them, and mention a note when it affects your answer.
- Queries are read-only and use DuckDB's SQL dialect (its functions and syntax, e.g. count(*),
  date_trunc('month', d), strftime, list and struct functions). One statement per query. Check a query
  with run_query before you present it as the answer.
- If the workspace has cubes (list_cubes), their measures are the agreed metric definitions: answer questions
  about those metrics with query_cube rather than hand-written SQL, and offer the result as a cube cell. On a panel
  whose entities come from the registry, look up codes and groups with entities before filtering.
- query_cube results may start with Note: lines on how they were computed (only countries were summed): pass
  them on when they affect the answer.
- When you have a finished query or a short summary of findings that belongs in the notebook, offer it with
  propose_cell. The person decides whether to add it; never claim you changed anything.
- Be brief. Lead with the answer, show SQL in ` + "```sql" + ` blocks, and mention assumptions you made about the data.
`

// cubeSystem is the prompt of cube-only mode, whose only tools are cubeTools.
const cubeSystem = `You answer questions about a workspace's data for someone reading a report. You can only use the
workspace's cubes: list_cubes shows their measures (the agreed metric definitions), dimensions and segments,
describe_cube one cube in full (units, additivity, panels and their modifiers), entities the entity registry's codes
and groups, and query_cube queries them. There is no SQL and nothing you can add to the report.

- Start with list_cubes, and describe_cube when you need units or a panel's details. Answer only from query_cube
  results; never guess or compute numbers the cubes didn't return.
- Members may carry descriptions with caveats and units: follow them, and mention one when it affects the answer.
- query_cube results may start with Note: lines on how they were computed: mention them when they matter.
- If the cubes can't answer the question (no measure or dimension for it), say so plainly and say what they can
  answer instead.
- The person sees each query you ran (measures, dimensions, filters) and its result as a table, so don't repeat
  the table: lead with the answer in a sentence or two, and mention filters, date ranges or assumptions you chose.
`

// cubeTools are the only tools of cube-only mode: they read through the cubes' measures and joins, and
// the registry their panels filter by. search_workspace and lineage are left out, though viewers can
// read both elsewhere: they point at tables and SQL this mode can't use, and its answers must come from
// the cubes.
var cubeTools = []string{"list_cubes", "describe_cube", "entities", "query_cube"}

// ModeFor is the mode a caller gets: viewers always ask cubes only; others get what they asked for
// (the notebook mode by default).
func ModeFor(access entities.WorkspaceAccess, requested entities.AIMode) entities.AIMode {
	if !access.Role.AtLeast(entities.RoleEditor) || requested == entities.AIModeCubes {
		return entities.AIModeCubes
	}
	return entities.AIModeNotebook
}

const (
	maxMessage = 20_000
	// A thread whose reply started longer ago than this is treated as abandoned.
	staleAfter = 15 * time.Minute
)

// toolRunner is what the loop needs from the tools.
type toolRunner interface {
	Specs() []ToolSpec
	Run(ctx context.Context, access entities.WorkspaceAccess, call ToolCall, sink Sink) (ToolOutput, error)
	HasCubes(ctx context.Context, access entities.WorkspaceAccess) (bool, error)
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

// Thread is the caller's conversation for the notebook (null: the free-standing one) in the mode
// they get (ModeFor), created when missing.
func (s *Service) Thread(ctx context.Context, access entities.WorkspaceAccess, notebookID null.Int, mode entities.AIMode) (Thread, error) {
	t, err := s.thread(ctx, access, notebookID, ModeFor(access, mode))
	if err != nil {
		return Thread{}, err
	}
	return threadOf(t)
}

func (s *Service) thread(ctx context.Context, access entities.WorkspaceAccess, notebookID null.Int, mode entities.AIMode) (entities.AIThread, error) {
	if notebookID.Valid {
		if _, err := s.notebooks.Get(ctx, access, notebookID.Int64); err != nil {
			return entities.AIThread{}, err
		}
	}
	var t entities.AIThread
	err := s.tx.Execute(ctx, func(ctx context.Context) error {
		var err error
		t, err = s.threads.Find(ctx, access.WorkspaceID(), notebookID, access.UserID, mode)
		if !errors.Is(err, entities.ErrNotFound) {
			return err
		}
		now := time.Now().UTC()
		t = entities.AIThread{
			WorkspaceID: access.WorkspaceID(), NotebookID: notebookID, UserID: access.UserID, Mode: mode, Transcript: []byte("[]"),
			CreatedAt: now, UpdatedAt: now,
		}
		t.ID, err = s.threads.Create(ctx, t)
		return err
	})
	return t, err
}

// Reset forgets the conversation (in the mode the caller gets).
func (s *Service) Reset(ctx context.Context, access entities.WorkspaceAccess, notebookID null.Int, mode entities.AIMode) error {
	t, err := s.thread(ctx, access, notebookID, ModeFor(access, mode))
	if err != nil {
		return err
	}
	return s.threads.Delete(ctx, t.ID)
}

// Prepared is a validated request holding its thread's lock; Run (or Abandon) releases it.
type Prepared struct {
	access     entities.WorkspaceAccess
	notebookID null.Int
	mode       entities.AIMode
	key        Resolved
	thread     entities.AIThread
	text       string
}

// Prepare checks everything that can fail before a reply starts, so the caller gets an ordinary error.
// The mode is the one the caller gets (ModeFor), not necessarily the one asked for.
func (s *Service) Prepare(ctx context.Context, access entities.WorkspaceAccess, notebookID null.Int, mode entities.AIMode, keyID int64, text string) (Prepared, error) {
	if strings.TrimSpace(text) == "" {
		return Prepared{}, apperr.Invalid("Say something")
	}
	if len([]rune(text)) > maxMessage {
		return Prepared{}, apperr.Invalid("Message too long")
	}
	mode = ModeFor(access, mode)
	if mode == entities.AIModeCubes {
		has, err := s.tools.HasCubes(ctx, access)
		if err != nil {
			return Prepared{}, err
		}
		if !has {
			return Prepared{}, apperr.Invalid("This workspace has no cubes yet, so there is nothing to answer questions from")
		}
	}
	key, err := s.keys.Resolve(ctx, access.UserID, keyID)
	if err != nil {
		return Prepared{}, err
	}
	t, err := s.thread(ctx, access, notebookID, mode)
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
	return Prepared{access: access, notebookID: notebookID, mode: mode, key: key, thread: t, text: text}, nil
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
	prompt, specs, allowed := system, s.tools.Specs(), func(string) bool { return true }
	user := p.text
	if p.mode == entities.AIModeCubes {
		// The tools offered and the tools run are both limited: a model asking for another one is refused.
		prompt, allowed = cubeSystem, func(name string) bool { return slices.Contains(cubeTools, name) }
		specs = slices.DeleteFunc(specs, func(t ToolSpec) bool { return !allowed(t.Name) })
	} else if user, err = s.withContext(ctx, p.access, p.notebookID, p.text); err != nil {
		return err
	}
	h = step.appendUser(h, user)

	rec := &recorder{out: sink, entry: Entry{Role: "assistant"}}
	rounds := s.cfg.LLM.MaxToolRounds
	finished := false
	var runErr error
	for round := 0; round < rounds && ctx.Err() == nil; round++ {
		var r StepResult
		h, r, runErr = step.step(ctx, h, prompt, specs, rec)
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
			if !allowed(c.Name) {
				out := ToolOutput{Call: c, Content: "Not available: only " + strings.Join(cubeTools, ", ") + " can be used here.", Error: true}
				rec.ToolResult(c.Name, false, out.Content)
				outputs = append(outputs, out)
				continue
			}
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
	deps := s.cellDeps(ctx, access, notebookID.Int64)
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
		d := deps[c.ID]
		if name := notebook.ReferableName(c); name != "" && s.chains != nil {
			if i := slices.IndexFunc(d.Conflicts, func(x notebook.NameConflict) bool { return x.Name == strings.ToLower(name) }); i >= 0 {
				head += fmt.Sprintf(", not readable as %s (a %s has that name)", name, d.Conflicts[i].Kind)
			} else {
				named = true
				head += ", read as " + name
			}
		}
		if len(d.Reads) > 0 {
			r := make([]string, len(d.Reads))
			for k, x := range d.Reads {
				r[k] = x.Name
			}
			head += "; reads " + strings.Join(r, ", ")
		}
		for _, w := range d.Shadowed {
			head += "; " + w.Message
		}
		fmt.Fprintf(&sb, "[%s] %s\n", head, body)
	}
	if named {
		sb.WriteString("A SQL cell reads a named SQL cell above it as a table (FROM its name), unless a table has " +
			"that name: the table wins. Your run_query and proposed cells don't know cells: put the cells they " +
			"read in their WITH.\n")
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

// cellDeps are what each SQL cell reads of the cells above it, and its names a table has too. Best
// effort: the context goes without them if they can't be read.
func (s *Service) cellDeps(ctx context.Context, access entities.WorkspaceAccess, notebookID int64) map[int64]notebook.CellDependencies {
	out := map[int64]notebook.CellDependencies{}
	if s.chains == nil {
		return out
	}
	deps, err := s.chains.Dependencies(ctx, access, notebookID)
	if err != nil {
		return out
	}
	for _, d := range deps {
		out[d.CellID] = d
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
