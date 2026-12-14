package assistant

// claudeFeatures is which optional request parameters the assistant sends to a Claude model.
//
// A model that doesn't take one of them may reject the request (effort is a 400 on Sonnet 4.5 and
// Haiku 4.5, for one), while leaving them all out is accepted by every model. So a model id not
// listed in claudeFeaturesOf gets none of them: the request still works, only without the tuning,
// and on a model that doesn't think by default, without thinking. That is the safe default for ids
// this table doesn't know: models released after it was written, ids a proxy renames, and so on.
type claudeFeatures struct {
	// effort sends output_config.effort = medium.
	effort bool
	// adaptiveThinking sends thinking = {type: adaptive}. Models that think by default (Claude Opus
	// 5 and later, Fable, Mythos, Sonnet 5 and later, Haiku 5.5) run the same way without it.
	adaptiveThinking bool
	// fallbacks opts into server-side refusal fallbacks ("default" routing, beta
	// server-side-fallback-2026-07-01): when the model declines, the server answers with another one.
	fallbacks bool
}

// claudeFeaturesOf is the per-model rule for claudeFeatures, by exact model id.
//
// When a model is released, check these pages and add its id here:
//   - adaptive thinking: https://platform.claude.com/docs/en/build-with-claude/thinking
//     (the per-model thinking configuration; budget_tokens-only models such as Haiku 4.5 don't qualify)
//   - effort: https://platform.claude.com/docs/en/build-with-claude/effort
//   - refusal fallbacks: the model's section of the migration guide
//     (https://platform.claude.com/docs/en/about-claude/models/migration-guide)
//
// The Models API (GET /v1/models/{id}) reports capabilities too. TestClaudeFeatures lists every id
// with what it gets.
func claudeFeaturesOf(model string) claudeFeatures {
	switch model {
	case "claude-fable-5-2", "claude-fable-5-1", "claude-opus-5-5", "claude-opus-5", "claude-sonnet-5-5":
		return claudeFeatures{effort: true, adaptiveThinking: true, fallbacks: true}
	case "claude-mythos-5-2", "claude-mythos-5-1", "claude-fable-5", "claude-mythos-5",
		"claude-sonnet-5", "claude-haiku-5-5",
		"claude-opus-4-8", "claude-opus-4-7", "claude-opus-4-6", "claude-sonnet-4-6",
		"claude-mythos-preview":
		return claudeFeatures{effort: true, adaptiveThinking: true}
	case "claude-opus-4-5", "claude-opus-4-5-20251101": // the alias and its snapshot
		// Effort, but thinking only with budget_tokens, which the assistant doesn't use.
		return claudeFeatures{effort: true}
	}
	return claudeFeatures{}
}
